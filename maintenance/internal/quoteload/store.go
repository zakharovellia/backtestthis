package quoteload

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PgStore is the PostgreSQL Store of the quote loaders. It reads the provider
// endpoint and connection rows, keeps the symbol catalog in sync, and writes
// the candles with one multi-row upsert per page.
type PgStore struct {
	pool  *pgxpool.Pool
	vault SecretOpener
}

// NewPgStore wraps a pool as a Store.
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool}
}

// Endpoint reads the active endpoint URL of a provider channel.
func (s *PgStore) Endpoint(ctx context.Context, provider, channel string) (string, bool, error) {
	var url string
	err := s.pool.QueryRow(ctx,
		`SELECT url FROM provider_endpoints
		WHERE provider_code = $1 AND channel = $2 AND is_active`, provider, channel).Scan(&url)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return url, true, nil
}

// ServiceSecret reads the sealed secret field of the provider's platform
// connection. No connection row is not an error: the caller reports it as a
// missing configuration.
func (s *PgStore) ServiceSecret(ctx context.Context, provider, field string) (string, bool, error) {
	var (
		connectionID uuid.UUID
		keyVersion   int16
		nonce        []byte
		ciphertext   []byte
	)
	err := s.pool.QueryRow(ctx,
		`SELECT c.id, s.key_version, s.nonce, s.ciphertext
		FROM provider_connections c
		JOIN provider_connection_secrets s ON s.connection_id = c.id AND s.field_key = $2
		WHERE c.provider_code = $1 AND c.user_id IS NULL AND c.is_active
		ORDER BY c.created_at, c.id LIMIT 1`, provider, field).
		Scan(&connectionID, &keyVersion, &nonce, &ciphertext)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if s.vault == nil {
		return "", false, fmt.Errorf("%w: PROVIDER_SECRETS_KEY не задан, секрет %s/%s не расшифрован",
			ErrNotConfigured, provider, field)
	}
	plaintext, err := s.vault.Open(connectionID, field, keyVersion, nonce, ciphertext)
	if err != nil {
		return "", false, fmt.Errorf("%w: секрет %s/%s: %v", ErrNotConfigured, provider, field, err)
	}
	return plaintext, true, nil
}

// SecretOpener decrypts one sealed provider secret. It is the backend vault,
// which already seals and opens the same rows for the providers module.
type SecretOpener interface {
	Open(connectionID uuid.UUID, fieldKey string, keyVersion int16, nonce, ciphertext []byte) (string, error)
}

// WithSecrets wires the vault the store decrypts the provider secrets with.
func (s *PgStore) WithSecrets(vault SecretOpener) *PgStore {
	s.vault = vault
	return s
}

// Instrument reads the catalog row and provider mapping of a symbol. The
// mapping column external_symbol is authoritative; a symbol the provider maps
// under a different ticker is found by the catalog name.
func (s *PgStore) Instrument(ctx context.Context, provider, symbol string) (Instrument, bool, error) {
	var (
		instrument Instrument
		kind       *string
		market     *string
	)
	err := s.pool.QueryRow(ctx,
		`SELECT s.id, s.exchange_code, s.symbol, s.type, m.external_symbol, m.external_market
		FROM symbols s
		JOIN symbol_provider_mappings m ON m.symbol_id = s.id
		WHERE m.provider_code = $1 AND m.is_active
			AND (
				(m.external_market IS NOT NULL AND upper(m.external_symbol || '@' || m.external_market) = upper($2))
				OR s.symbol = $2
				OR m.external_symbol = $2
			)
		ORDER BY
			(m.external_market IS NOT NULL AND upper(m.external_symbol || '@' || m.external_market) = upper($2)) DESC,
			(m.external_symbol = $2) DESC,
			(s.symbol = $2) DESC,
			m.valid_from DESC,
			m.id DESC
		LIMIT 1`, provider, symbol).
		Scan(&instrument.ID, &instrument.Exchange, &instrument.Symbol, &kind,
			&instrument.ExternalSymbol, &market)
	if errors.Is(err, pgx.ErrNoRows) {
		return Instrument{}, false, nil
	}
	if err != nil {
		return Instrument{}, false, err
	}
	instrument.Kind = kind
	// external_market is nullable: a provider without a market qualifier (Bybit,
	// Hyperliquid) leaves it empty rather than carrying a NULL.
	if market != nil {
		instrument.ExternalMarket = *market
	}
	return instrument, true, nil
}

// EnsureInstruments creates or refreshes the catalog rows and mappings of the
// instruments of one provider, and returns them with their ids.
func (s *PgStore) EnsureInstruments(ctx context.Context, provider string, instruments []Instrument) ([]Instrument, error) {
	if len(instruments) == 0 {
		return nil, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	ensured := make([]Instrument, 0, len(instruments))
	for _, instrument := range instruments {
		if instrument.Symbol == "" {
			instrument.Symbol = strings.ToUpper(instrument.ExternalSymbol)
		}
		symbolID, err := upsertSymbolRow(ctx, tx, instrument)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO symbol_provider_mappings
				(symbol_id, provider_code, external_symbol, external_market, is_active, valid_from)
			VALUES ($1, $2, $3, $4, true, CURRENT_DATE)
			ON CONFLICT (symbol_id, provider_code, external_symbol) DO UPDATE SET
				external_market = EXCLUDED.external_market, is_active = true, valid_to = NULL`,
			symbolID, provider, instrument.ExternalSymbol, nullable(instrument.ExternalMarket)); err != nil {
			return nil, fmt.Errorf("маппинг %s/%s: %w", provider, instrument.ExternalSymbol, err)
		}
		instrument.ID = symbolID
		ensured = append(ensured, instrument)
	}
	return ensured, tx.Commit(ctx)
}

// upsertSymbolRow creates or refreshes the symbol row in a single statement, so
// two concurrent ensures cannot race between a read and a write. The exchange
// row must exist: the catalog exchanges are seeded by the migrations, so a
// missing one is a configuration error and not something to invent.
func upsertSymbolRow(ctx context.Context, tx pgx.Tx, instrument Instrument) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx,
		`INSERT INTO symbols (exchange_code, symbol, type, is_active)
		VALUES ($1, $2, $3, true)
		ON CONFLICT (exchange_code, symbol) DO UPDATE SET
			type = coalesce(EXCLUDED.type, symbols.type),
			is_active = true,
			updated_at = now()
		RETURNING id`,
		instrument.Exchange, instrument.Symbol, instrument.Kind).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("символ %s/%s: %w", instrument.Exchange, instrument.Symbol, err)
	}
	return id, nil
}

// Bounds reads the stored range of one instrument and timeframe. An instrument
// with no stored rows is not an error: it reports Exists false, which the loader
// reads as "the whole target range is missing".
func (s *PgStore) Bounds(ctx context.Context, symbolID uuid.UUID, tf Timeframe) (Bounds, error) {
	var (
		oldest *time.Time
		newest *time.Time
	)
	err := s.pool.QueryRow(ctx,
		`SELECT min(datetime), max(datetime) FROM quotes
		WHERE symbol_id = $1 AND "interval" = $2`,
		symbolID, string(tf)).Scan(&oldest, &newest)
	if err != nil {
		return Bounds{}, err
	}
	if oldest == nil || newest == nil {
		return Bounds{}, nil
	}
	return Bounds{Oldest: oldest.UTC(), Newest: newest.UTC(), Exists: true}, nil
}

// candlesPerStatement keeps one upsert below the PostgreSQL parameter limit:
// eight parameters per row, so 3000 rows fit comfortably.
const candlesPerStatement = 3000

// UpsertCandles writes the candles idempotently, collapsing repeated instants
// first. A re-read page refreshes the OHLCV of the rows it already stored, so a
// corrected exchange answer lands and a rerun never duplicates a row: the
// primary key is (symbol_id, interval, datetime).
func (s *PgStore) UpsertCandles(ctx context.Context, symbolID uuid.UUID, tf Timeframe, candles []Candle) (int, error) {
	candles = dedupeCandles(candles)
	if len(candles) == 0 {
		return 0, nil
	}
	stored := 0
	for start := 0; start < len(candles); start += candlesPerStatement {
		end := start + candlesPerStatement
		if end > len(candles) {
			end = len(candles)
		}
		if err := s.upsertPage(ctx, symbolID, tf, candles[start:end]); err != nil {
			return stored, err
		}
		stored += end - start
	}
	return stored, nil
}

// dedupeCandles keeps one candle per instant, the last answer winning, and
// sorts them by time. An exchange can repeat a boundary bar, and two sub-minute
// answers truncate to the same minute; PostgreSQL rejects both with SQLSTATE
// 21000 unless the slice is collapsed first.
func dedupeCandles(candles []Candle) []Candle {
	byInstant := make(map[int64]Candle, len(candles))
	for _, candle := range candles {
		byInstant[candle.Time.UTC().UnixNano()] = candle
	}
	deduped := make([]Candle, 0, len(byInstant))
	for _, candle := range byInstant {
		deduped = append(deduped, candle)
	}
	slices.SortFunc(deduped, func(a, b Candle) int { return a.Time.Compare(b.Time) })
	return deduped
}

// upsertPage writes one slice of candles in a single statement.
func (s *PgStore) upsertPage(ctx context.Context, symbolID uuid.UUID, tf Timeframe, candles []Candle) error {
	var values strings.Builder
	args := make([]any, 0, len(candles)*8)
	values.WriteString(`INSERT INTO quotes (symbol_id, "interval", datetime, open, high, low, close, volume) VALUES `)
	for i, candle := range candles {
		if i > 0 {
			values.WriteString(", ")
		}
		base := i * 8
		fmt.Fprintf(&values, "($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)",
			base+1, base+2, base+3, base+4, base+5, base+6, base+7, base+8)
		args = append(args, symbolID, string(tf), candle.Time.UTC(),
			candle.Open, candle.High, candle.Low, candle.Close, candle.Volume)
	}
	values.WriteString(` ON CONFLICT (symbol_id, "interval", datetime) DO UPDATE SET
		open = EXCLUDED.open, high = EXCLUDED.high, low = EXCLUDED.low,
		close = EXCLUDED.close, volume = EXCLUDED.volume`)
	if _, err := s.pool.Exec(ctx, values.String(), args...); err != nil {
		return fmt.Errorf("запись свечей %s/%s: %w", symbolID, tf, err)
	}
	return nil
}

// nullable turns an empty string into a NULL column value.
func nullable(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
