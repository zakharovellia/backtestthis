package providers

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store errors separate the outcomes callers branch on from
// infrastructure failures.
var (
	ErrNotFound = errors.New("provider object not found")
	ErrConflict = errors.New("provider object conflicts with existing state")
)

// SealedSecret is one encrypted secret field ready for storage.
type SealedSecret struct {
	FieldKey   string
	KeyVersion int16
	Nonce      []byte
	Ciphertext []byte
	UpdatedAt  time.Time
}

// Viewer describes what a caller may see: own rows, plus platform rows
// for admins.
type Viewer struct {
	UserID         uuid.UUID
	IncludeService bool
}

// FetchedInstrument is one instrument a provider reports for sync.
// Symbol is the canonical catalog name (upper-cased); ExternalSymbol is
// the provider's own name for the instrument and rides into the mapping,
// so a coin the exchange spells kPEPE keeps that casing at the exchange
// while the catalog keeps one KPEPE row.
type FetchedInstrument struct {
	Symbol         string
	ExternalSymbol string
	Exchange       string
	Type           *string
	Country        *string
	Market         *string
	TickSize       *float64
	PointValue     *float64
	LotSize        *float64
}

// providerName is the name the exchange knows the instrument by: the
// explicit external symbol when the fetch reported one, the catalog symbol
// otherwise.
func (i FetchedInstrument) providerName() string {
	if i.ExternalSymbol != "" {
		return i.ExternalSymbol
	}
	return i.Symbol
}

// LimitsUpdate carries the full new risk-limit state of one account.
// The service computes the tri-state merge before the call.
type LimitsUpdate struct {
	RiskPct         float64
	MaxDailyLossPct *float64
	MaxPositions    *int
}

// Store reads and writes provider connections, secrets, accounts, and
// the instrument sync.
type Store interface {
	InstrumentCounts(ctx context.Context) (map[string]int, error)
	ListConnections(ctx context.Context, viewer Viewer) ([]Connection, error)
	HasActiveServiceConnection(ctx context.Context, providerCode string) (bool, error)
	ServiceConnection(ctx context.Context, providerCode string) (Connection, []SealedSecret, error)
	GetConnection(ctx context.Context, id uuid.UUID) (Connection, []SealedSecret, error)
	SecretStatesFor(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]SealedSecret, error)
	InsertConnection(ctx context.Context, c Connection, secrets []SealedSecret) (Connection, error)
	UpdateConnection(ctx context.Context, c Connection, setSecrets []SealedSecret, clearKeys []string) (Connection, error)
	DeleteConnection(ctx context.Context, id uuid.UUID) error
	ConnectionAccountsCount(ctx context.Context, id uuid.UUID) (int, error)
	ListAccounts(ctx context.Context, viewer Viewer) ([]Account, error)
	GetAccount(ctx context.Context, id uuid.UUID) (Account, error)
	FindAccountByExternal(ctx context.Context, providerCode, externalAccountID string) (Account, bool, error)
	InsertAccount(ctx context.Context, a Account) (Account, error)
	UpdateAccountLimits(ctx context.Context, id uuid.UUID, limits LimitsUpdate) (Account, error)
	DeleteAccount(ctx context.Context, id uuid.UUID) error
	AccountHasExecutionSettings(ctx context.Context, id uuid.UUID) (bool, error)
	ActiveEndpoint(ctx context.Context, providerCode, channel string) (string, bool, error)
	SyncInstruments(ctx context.Context, providerCode string, instruments []FetchedInstrument) (SyncCounters, error)
}

// PgStore is the PostgreSQL Store.
type PgStore struct {
	pool *pgxpool.Pool
}

// NewPgStore wraps a pgxpool as a Store.
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool}
}

// connectionColumns reads every connection field; the owner login rides
// along for the API views.
const connectionColumns = `c.id, c.provider_code, c.user_id, u.login, c.label,
	c.settings, c.is_active, c.created_at, c.updated_at`

const connectionFrom = `FROM backtestthis.provider_connections c
	LEFT JOIN backtestthis.users u ON u.id = c.user_id`

// scanConnection scans one connection row.
func scanConnection(row pgx.Row) (Connection, error) {
	var (
		c        Connection
		userID   *uuid.UUID
		settings []byte
		owner    *string
	)
	if err := row.Scan(&c.ID, &c.ProviderCode, &userID, &owner, &c.Label,
		&settings, &c.IsActive, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return Connection{}, err
	}
	c.UserID = userID
	if owner != nil {
		c.OwnerLogin = *owner
	}
	c.Settings = decodeSettings(settings)
	return c, nil
}

// decodeSettings coerces a settings jsonb value into a string map,
// keeping scalar values the way the dashboard's plainSettings does.
func decodeSettings(raw []byte) map[string]string {
	result := map[string]string{}
	if len(raw) == 0 {
		return result
	}
	var values map[string]any
	if err := json.Unmarshal(raw, &values); err != nil {
		return result
	}
	for key, value := range values {
		switch v := value.(type) {
		case string:
			result[key] = v
		case float64:
			result[key] = strconv.FormatFloat(v, 'f', -1, 64)
		case bool:
			if v {
				result[key] = "true"
			} else {
				result[key] = "false"
			}
		}
	}
	return result
}

// InstrumentCounts reads the active mapping count per provider.
func (s *PgStore) InstrumentCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT provider_code, count(*) FROM backtestthis.symbol_provider_mappings
		WHERE is_active GROUP BY provider_code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var code string
		var count int
		if err := rows.Scan(&code, &count); err != nil {
			return nil, err
		}
		counts[code] = count
	}
	return counts, rows.Err()
}

// collectConnections drains a connection row set.
func collectConnections(rows pgx.Rows) ([]Connection, error) {
	connections := []Connection{}
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		connections = append(connections, c)
	}
	return connections, rows.Err()
}

// ListConnections reads the connections one viewer may see.
func (s *PgStore) ListConnections(ctx context.Context, viewer Viewer) ([]Connection, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+connectionColumns+` `+connectionFrom+`
		WHERE c.user_id = $1 OR ($2 AND c.user_id IS NULL)
		ORDER BY c.created_at, c.id`,
		viewer.UserID, viewer.IncludeService)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectConnections(rows)
}

// HasActiveServiceConnection reports whether an active platform
// connection already exists for the provider.
func (s *PgStore) HasActiveServiceConnection(ctx context.Context, providerCode string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM backtestthis.provider_connections
		WHERE provider_code = $1 AND user_id IS NULL AND is_active)`, providerCode).Scan(&exists)
	return exists, err
}

// ServiceConnection reads the one active platform connection of a
// provider, oldest first.
func (s *PgStore) ServiceConnection(ctx context.Context, providerCode string) (Connection, []SealedSecret, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+connectionColumns+` `+connectionFrom+`
		WHERE c.provider_code = $1 AND c.user_id IS NULL AND c.is_active
		ORDER BY c.created_at, c.id LIMIT 1`, providerCode)
	c, err := scanConnection(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connection{}, nil, ErrNotFound
	}
	if err != nil {
		return Connection{}, nil, err
	}
	secrets, err := s.connectionSecrets(ctx, c.ID)
	if err != nil {
		return Connection{}, nil, err
	}
	return c, secrets, nil
}

// SecretStatesFor reads the sealed secret rows of many connections in
// one query, grouped by connection.
func (s *PgStore) SecretStatesFor(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]SealedSecret, error) {
	if len(ids) == 0 {
		return map[uuid.UUID][]SealedSecret{}, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT connection_id, field_key, key_version, nonce, ciphertext, updated_at
		FROM backtestthis.provider_connection_secrets
		WHERE connection_id = ANY($1) ORDER BY connection_id, field_key`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[uuid.UUID][]SealedSecret{}
	for rows.Next() {
		var id uuid.UUID
		var secret SealedSecret
		if err := rows.Scan(&id, &secret.FieldKey, &secret.KeyVersion, &secret.Nonce, &secret.Ciphertext, &secret.UpdatedAt); err != nil {
			return nil, err
		}
		result[id] = append(result[id], secret)
	}
	return result, rows.Err()
}

// GetConnection reads one connection with its secret rows.
func (s *PgStore) GetConnection(ctx context.Context, id uuid.UUID) (Connection, []SealedSecret, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+connectionColumns+` `+connectionFrom+` WHERE c.id = $1`, id)
	c, err := scanConnection(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connection{}, nil, ErrNotFound
	}
	if err != nil {
		return Connection{}, nil, err
	}
	secrets, err := s.connectionSecrets(ctx, id)
	if err != nil {
		return Connection{}, nil, err
	}
	return c, secrets, nil
}

// connectionSecrets reads the sealed secret rows of one connection,
// ordered by field key the way the streamer reads them.
func (s *PgStore) connectionSecrets(ctx context.Context, id uuid.UUID) ([]SealedSecret, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT field_key, key_version, nonce, ciphertext, updated_at
		FROM backtestthis.provider_connection_secrets WHERE connection_id = $1 ORDER BY field_key`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	secrets := []SealedSecret{}
	for rows.Next() {
		var secret SealedSecret
		if err := rows.Scan(&secret.FieldKey, &secret.KeyVersion, &secret.Nonce, &secret.Ciphertext, &secret.UpdatedAt); err != nil {
			return nil, err
		}
		secrets = append(secrets, secret)
	}
	return secrets, rows.Err()
}

// InsertConnection writes a connection and its sealed secrets in one
// transaction, generating the id when the caller left it empty.
func (s *PgStore) InsertConnection(ctx context.Context, c Connection, secrets []SealedSecret) (Connection, error) {
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Connection{}, err
	}
	defer tx.Rollback(ctx)

	settings, err := marshalSettings(c.Settings)
	if err != nil {
		return Connection{}, err
	}
	err = tx.QueryRow(ctx,
		`INSERT INTO backtestthis.provider_connections
			(id, provider_code, user_id, label, settings, is_active)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at, updated_at`,
		c.ID, c.ProviderCode, c.UserID, c.Label, settings, c.IsActive).
		Scan(&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return Connection{}, conflictOr(err)
	}
	if err := writeSecrets(ctx, tx, c.ID, secrets, nil); err != nil {
		return Connection{}, err
	}
	return c, tx.Commit(ctx)
}

// UpdateConnection rewrites label and settings, upserts the given
// secrets, and deletes the cleared keys, in one transaction.
func (s *PgStore) UpdateConnection(ctx context.Context, c Connection, setSecrets []SealedSecret, clearKeys []string) (Connection, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Connection{}, err
	}
	defer tx.Rollback(ctx)

	settings, err := marshalSettings(c.Settings)
	if err != nil {
		return Connection{}, err
	}
	err = tx.QueryRow(ctx,
		`UPDATE backtestthis.provider_connections
		SET label = $2, settings = $3, updated_at = now()
		WHERE id = $1
		RETURNING created_at, updated_at`,
		c.ID, c.Label, settings).
		Scan(&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return Connection{}, conflictOr(err)
	}
	if err := writeSecrets(ctx, tx, c.ID, setSecrets, clearKeys); err != nil {
		return Connection{}, err
	}
	return c, tx.Commit(ctx)
}

// writeSecrets upserts sealed secrets and clears the named keys.
func writeSecrets(ctx context.Context, tx pgx.Tx, id uuid.UUID, set []SealedSecret, clear []string) error {
	for _, secret := range set {
		if _, err := tx.Exec(ctx,
			`INSERT INTO backtestthis.provider_connection_secrets
				(connection_id, field_key, key_version, nonce, ciphertext, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (connection_id, field_key) DO UPDATE SET
				key_version = EXCLUDED.key_version, nonce = EXCLUDED.nonce,
				ciphertext = EXCLUDED.ciphertext, updated_at = EXCLUDED.updated_at`,
			id, secret.FieldKey, secret.KeyVersion, secret.Nonce, secret.Ciphertext, secret.UpdatedAt); err != nil {
			return err
		}
	}
	for _, key := range clear {
		if _, err := tx.Exec(ctx,
			`DELETE FROM backtestthis.provider_connection_secrets WHERE connection_id = $1 AND field_key = $2`,
			id, key); err != nil {
			return err
		}
	}
	return nil
}

// DeleteConnection removes a connection; secrets and accounts cascade.
func (s *PgStore) DeleteConnection(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM backtestthis.provider_connections WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ConnectionAccountsCount counts the accounts bound to a connection.
func (s *PgStore) ConnectionAccountsCount(ctx context.Context, id uuid.UUID) (int, error) {
	var count int
	err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM backtestthis.provider_accounts WHERE connection_id = $1`, id).Scan(&count)
	return count, err
}

// accountColumns reads every account field; the owner identity of the
// connection rides along for the API views.
const accountColumns = `a.id, a.connection_id, a.provider_code, a.external_account_id,
	c.user_id, u.login, a.label, a.currency, a.is_active, a.risk_pct, a.max_daily_loss_pct,
	a.max_positions, a.created_at, a.updated_at`

const accountFrom = `FROM backtestthis.provider_accounts a
	JOIN backtestthis.provider_connections c ON c.id = a.connection_id
	LEFT JOIN backtestthis.users u ON u.id = c.user_id`

// scanAccount scans one account row.
func scanAccount(row pgx.Row) (Account, error) {
	var (
		a            Account
		ownerID      *uuid.UUID
		owner        *string
		maxDailyLoss *float64
		maxPositions *int32
	)
	if err := row.Scan(&a.ID, &a.ConnectionID, &a.ProviderCode, &a.ExternalAccountID,
		&ownerID, &owner, &a.Label, &a.Currency, &a.IsActive, &a.RiskPct, &maxDailyLoss, &maxPositions,
		&a.CreatedAt, &a.UpdatedAt); err != nil {
		return Account{}, err
	}
	a.OwnerID = ownerID
	if owner != nil {
		a.OwnerLogin = *owner
	}
	a.MaxDailyLossPct = maxDailyLoss
	if maxPositions != nil {
		positions := int(*maxPositions)
		a.MaxPositions = &positions
	}
	return a, nil
}

// ListAccounts reads the accounts one viewer may see: accounts of the
// viewer's connections, plus platform connections for admins.
func (s *PgStore) ListAccounts(ctx context.Context, viewer Viewer) ([]Account, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+accountColumns+` `+accountFrom+`
		WHERE c.user_id = $1 OR ($2 AND c.user_id IS NULL)
		ORDER BY a.created_at, a.id`,
		viewer.UserID, viewer.IncludeService)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	accounts := []Account{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, a)
	}
	return accounts, rows.Err()
}

// GetAccount reads one account by id.
func (s *PgStore) GetAccount(ctx context.Context, id uuid.UUID) (Account, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+accountColumns+` `+accountFrom+` WHERE a.id = $1`, id)
	a, err := scanAccount(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	return a, err
}

// FindAccountByExternal looks one account up by its provider-side id.
func (s *PgStore) FindAccountByExternal(ctx context.Context, providerCode, externalAccountID string) (Account, bool, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+accountColumns+` `+accountFrom+`
		WHERE a.provider_code = $1 AND a.external_account_id = $2`, providerCode, externalAccountID)
	a, err := scanAccount(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, err
	}
	return a, true, nil
}

// InsertAccount writes a new account row.
func (s *PgStore) InsertAccount(ctx context.Context, a Account) (Account, error) {
	err := s.pool.QueryRow(ctx,
		`INSERT INTO backtestthis.provider_accounts
			(connection_id, provider_code, external_account_id, label, currency, is_active, risk_pct, max_daily_loss_pct, max_positions)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, created_at, updated_at`,
		a.ConnectionID, a.ProviderCode, a.ExternalAccountID, a.Label, a.Currency,
		a.IsActive, a.RiskPct, a.MaxDailyLossPct, a.MaxPositions).
		Scan(&a.ID, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return Account{}, conflictOr(err)
	}
	return a, nil
}

// UpdateAccountLimits rewrites the full risk-limit state of an account
// and returns the fresh row.
func (s *PgStore) UpdateAccountLimits(ctx context.Context, id uuid.UUID, limits LimitsUpdate) (Account, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE backtestthis.provider_accounts
		SET risk_pct = $2, max_daily_loss_pct = $3, max_positions = $4, updated_at = now()
		WHERE id = $1`,
		id, limits.RiskPct, limits.MaxDailyLossPct, limits.MaxPositions)
	if err != nil {
		return Account{}, err
	}
	if tag.RowsAffected() == 0 {
		return Account{}, ErrNotFound
	}
	return s.GetAccount(ctx, id)
}

// DeleteAccount removes an account row.
func (s *PgStore) DeleteAccount(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM backtestthis.provider_accounts WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AccountHasExecutionSettings reports whether an active execution
// settings row references the account.
func (s *PgStore) AccountHasExecutionSettings(ctx context.Context, id uuid.UUID) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM backtestthis.execution_settings WHERE account_id = $1 AND is_active)`, id).
		Scan(&exists)
	return exists, err
}

// ActiveEndpoint reads the URL of the one active endpoint row of a
// provider channel.
func (s *PgStore) ActiveEndpoint(ctx context.Context, providerCode, channel string) (string, bool, error) {
	var url string
	err := s.pool.QueryRow(ctx,
		`SELECT url FROM backtestthis.provider_endpoints
		WHERE provider_code = $1 AND channel = $2 AND is_active`, providerCode, channel).Scan(&url)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return url, true, nil
}

// SyncInstruments applies one provider instrument list to the symbol
// catalog and the provider mappings in one transaction: create missing
// symbols, update changed ones, soft-deactivate the disappeared, and
// refresh the mappings.
func (s *PgStore) SyncInstruments(ctx context.Context, providerCode string, instruments []FetchedInstrument) (SyncCounters, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SyncCounters{}, err
	}
	defer tx.Rollback(ctx)

	counters := SyncCounters{Total: len(instruments)}
	fetched := map[string]uuid.UUID{}
	for _, instrument := range instruments {
		upsert, err := upsertSymbol(ctx, tx, instrument)
		if err != nil {
			return SyncCounters{}, err
		}
		switch {
		case upsert.Created:
			counters.Created++
		case upsert.Changed:
			counters.Updated++
		}
		fetched[instrument.Exchange+"\x00"+instrument.Symbol] = upsert.ID
		if err := upsertMapping(ctx, tx, upsert.ID, providerCode, instrument); err != nil {
			return SyncCounters{}, err
		}
	}

	deactivated, err := deactivateMissing(ctx, tx, providerCode, fetched)
	if err != nil {
		return SyncCounters{}, err
	}
	counters.Deactivated = deactivated
	return counters, tx.Commit(ctx)
}

// symbolUpsert is the outcome of upsertSymbol for one instrument.
type symbolUpsert struct {
	ID      uuid.UUID
	Created bool
	Changed bool
}

// upsertSymbol creates the symbol row when missing and updates type,
// country, specs, or activity when they changed. Incoming nil spec fields
// preserve already stored values so manual overrides or partial provider
// feeds are never wiped out.
func upsertSymbol(ctx context.Context, tx pgx.Tx, instrument FetchedInstrument) (symbolUpsert, error) {
	var (
		id         uuid.UUID
		sType      *string
		country    *string
		tickSize   *float64
		pointValue *float64
		lotSize    *float64
		active     bool
	)
	err := tx.QueryRow(ctx,
		`SELECT id, type, country, tick_size, point_value, lot_size, is_active FROM backtestthis.symbols
		WHERE exchange_code = $1 AND symbol = $2`,
		instrument.Exchange, instrument.Symbol).Scan(
		&id, &sType, &country, &tickSize, &pointValue, &lotSize, &active,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		newID := uuid.New()
		_, err := tx.Exec(ctx,
			`INSERT INTO backtestthis.symbols
				(id, exchange_code, symbol, type, country, tick_size, point_value, lot_size, is_active)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, true)`,
			newID, instrument.Exchange, instrument.Symbol, instrument.Type, instrument.Country,
			instrument.TickSize, instrument.PointValue, instrument.LotSize)
		if err != nil {
			return symbolUpsert{}, err
		}
		return symbolUpsert{ID: newID, Created: true}, nil
	}
	if err != nil {
		return symbolUpsert{}, err
	}
	nextTick := mergeFloatPtr(tickSize, instrument.TickSize)
	nextPoint := mergeFloatPtr(pointValue, instrument.PointValue)
	nextLot := mergeFloatPtr(lotSize, instrument.LotSize)
	if samePtr(sType, instrument.Type) && samePtr(country, instrument.Country) &&
		sameFloatPtr(tickSize, nextTick) && sameFloatPtr(pointValue, nextPoint) &&
		sameFloatPtr(lotSize, nextLot) && active {
		return symbolUpsert{ID: id}, nil
	}
	if _, err := tx.Exec(ctx,
		`UPDATE backtestthis.symbols
		SET type = $3, country = $4, tick_size = $5, point_value = $6, lot_size = $7,
		    is_active = true, updated_at = now()
		WHERE id = $1 AND exchange_code = $2`,
		id, instrument.Exchange, instrument.Type, instrument.Country,
		nextTick, nextPoint, nextLot); err != nil {
		return symbolUpsert{}, err
	}
	return symbolUpsert{ID: id, Changed: true}, nil
}

// samePtr reports whether two nullable strings hold the same value.
func samePtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func mergeFloatPtr(existing, incoming *float64) *float64 {
	if incoming != nil {
		return incoming
	}
	return existing
}

func sameFloatPtr(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// upsertMapping activates the mapping of one instrument, updating its
// external market and reopening the validity window. The mapping holds
// the provider's own instrument name, so a coin the exchange spells kPEPE
// keeps that casing at the exchange while the catalog keeps one KPEPE row.
func upsertMapping(ctx context.Context, tx pgx.Tx, symbolID uuid.UUID, providerCode string, instrument FetchedInstrument) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO backtestthis.symbol_provider_mappings
			(symbol_id, provider_code, external_symbol, external_market, is_active, valid_from)
		VALUES ($1, $2, $3, $4, true, CURRENT_DATE)
		ON CONFLICT (symbol_id, provider_code, external_symbol) DO UPDATE SET
			external_market = EXCLUDED.external_market, is_active = true, valid_to = NULL`,
		symbolID, providerCode, instrument.providerName(), instrument.Market)
	return err
}

// deactivateMissing soft-deactivates the provider's active mappings
// whose symbol left the fetched list, and the symbol rows themselves
// when no other provider still maps them.
func deactivateMissing(ctx context.Context, tx pgx.Tx, providerCode string, fetched map[string]uuid.UUID) (int, error) {
	rows, err := tx.Query(ctx,
		`SELECT m.id, m.symbol_id, s.exchange_code, s.symbol
		FROM backtestthis.symbol_provider_mappings m
		JOIN backtestthis.symbols s ON s.id = m.symbol_id
		WHERE m.provider_code = $1 AND m.is_active`, providerCode)
	if err != nil {
		return 0, err
	}
	type stale struct {
		mappingID uuid.UUID
		symbolID  uuid.UUID
	}
	var staleRows []stale
	for rows.Next() {
		var row stale
		var exchange, symbol string
		if err := rows.Scan(&row.mappingID, &row.symbolID, &exchange, &symbol); err != nil {
			rows.Close()
			return 0, err
		}
		if _, ok := fetched[exchange+"\x00"+symbol]; !ok {
			staleRows = append(staleRows, row)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	deactivated := 0
	for _, row := range staleRows {
		if _, err := tx.Exec(ctx,
			`UPDATE backtestthis.symbol_provider_mappings
			SET is_active = false, valid_to = CURRENT_DATE WHERE id = $1`, row.mappingID); err != nil {
			return 0, err
		}
		var others int
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM backtestthis.symbol_provider_mappings
			WHERE symbol_id = $1 AND is_active`, row.symbolID).Scan(&others); err != nil {
			return 0, err
		}
		if others == 0 {
			if _, err := tx.Exec(ctx,
				`UPDATE backtestthis.symbols SET is_active = false, updated_at = now() WHERE id = $1`, row.symbolID); err != nil {
				return 0, err
			}
			deactivated++
		}
	}
	return deactivated, nil
}

// UpdateMOEXSpecs refreshes tick_size, point_value, and lot_size for active
// MOEX equities and futures using public MOEX ISS specifications.
func (s *PgStore) UpdateMOEXSpecs(ctx context.Context, equities, futures map[string]moexInstrumentSpec) (int, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, symbol, type, tick_size, point_value, lot_size
		FROM backtestthis.symbols
		WHERE exchange_code = 'MOEX' AND is_active`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	type symRow struct {
		id         uuid.UUID
		symbol     string
		sType      *string
		tickSize   *float64
		pointValue *float64
		lotSize    *float64
	}
	list := []symRow{}
	for rows.Next() {
		var r symRow
		if err := rows.Scan(&r.id, &r.symbol, &r.sType, &r.tickSize, &r.pointValue, &r.lotSize); err != nil {
			return 0, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rows.Close()

	updated := 0
	for _, r := range list {
		if r.sType == nil {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(r.symbol))
		var inTick, inPoint, inLot *float64
		switch *r.sType {
		case "EQUITIES":
			spec, ok := equities[key]
			if !ok {
				continue
			}
			inTick = spec.TickSize
			inLot = spec.LotSize
		case "FUTURES":
			if spec, ok := futures[key]; ok {
				inTick = spec.TickSize
				inPoint = spec.PointValue
				inLot = spec.LotSize
			}
			if inLot == nil && r.lotSize == nil {
				one := 1.0
				inLot = &one
			}
		default:
			continue
		}
		nextTick := mergeFloatPtr(r.tickSize, inTick)
		nextPoint := mergeFloatPtr(r.pointValue, inPoint)
		nextLot := mergeFloatPtr(r.lotSize, inLot)
		if sameFloatPtr(r.tickSize, nextTick) &&
			sameFloatPtr(r.pointValue, nextPoint) &&
			sameFloatPtr(r.lotSize, nextLot) {
			continue
		}
		if _, err := s.pool.Exec(ctx,
			`UPDATE backtestthis.symbols
			SET tick_size = $2, point_value = $3, lot_size = $4, updated_at = now()
			WHERE id = $1`,
			r.id, nextTick, nextPoint, nextLot); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}

// marshalSettings serializes the settings map for the jsonb column.
func marshalSettings(settings map[string]string) ([]byte, error) {
	return json.Marshal(settings)
}

// conflictOr maps a unique violation to ErrConflict.
func conflictOr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrConflict
	}
	return err
}
