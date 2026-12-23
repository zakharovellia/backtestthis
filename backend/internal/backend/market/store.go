package market

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/timeframe"
)

// ErrNotFound says the symbol is not in the catalog.
var ErrNotFound = errors.New("symbol not found")

// ErrAmbiguous says the symbol exists on several exchanges and the caller
// named no exchange. Exchanges lists them sorted.
type ErrAmbiguous struct{ Exchanges []string }

// Error renders the user-facing ambiguity message.
func (e ErrAmbiguous) Error() string {
	return "Символ есть на нескольких биржах: " + strings.Join(e.Exchanges, ", ")
}

// Store reads the market catalog, the trading calendar, and stored
// history.
type Store interface {
	ListSymbols(ctx context.Context, includeInactive bool) ([]Symbol, error)
	SymbolsByName(ctx context.Context, symbol string) ([]Symbol, error)
	// Turnover7d sums the traded value of every instrument over its newest
	// seven daily candles, keyed "EXCHANGE:SYMBOL".
	Turnover7d(ctx context.Context) (map[string]float64, error)
	ExchangeCalendar(ctx context.Context, exchange string) (ExchangeCalendar, bool, error)
	OneMinute(ctx context.Context, symbolID uuid.UUID, from, to time.Time) ([]Bar, error)
	Daily(ctx context.Context, symbolID uuid.UUID, from, to time.Time) ([]Bar, error)
	LastBar(ctx context.Context, symbolID uuid.UUID, interval string) (Bar, bool, error)
}

// SymbolResolver resolves a catalog symbol to one row. Later modules
// reuse it for the same ambiguity rule.
type SymbolResolver struct {
	Store Store
}

// Resolve matches the symbol exactly on the catalog. Without an exchange,
// a symbol carried by several exchanges is ambiguous and lists them.
func (r SymbolResolver) Resolve(ctx context.Context, symbol, exchange string) (Symbol, error) {
	rows, err := r.Store.SymbolsByName(ctx, symbol)
	if err != nil {
		return Symbol{}, err
	}
	if exchange != "" {
		for _, row := range rows {
			if row.Exchange == exchange {
				return row, nil
			}
		}
		return Symbol{}, ErrNotFound
	}
	seen := map[string]struct{}{}
	exchanges := []string{}
	for _, row := range rows {
		if _, dup := seen[row.Exchange]; !dup {
			seen[row.Exchange] = struct{}{}
			exchanges = append(exchanges, row.Exchange)
		}
	}
	sort.Strings(exchanges)
	switch len(exchanges) {
	case 0:
		return Symbol{}, ErrNotFound
	case 1:
		return rows[0], nil
	default:
		return Symbol{}, ErrAmbiguous{Exchanges: exchanges}
	}
}

// oneMinuteChunk is the page size of the keyset read over minute bars.
const oneMinuteChunk = 5000

// PgStore is the PostgreSQL Store.
type PgStore struct {
	pool  *pgxpool.Pool
	chunk int
}

// NewPgStore wraps a pgxpool as a Store.
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool, chunk: oneMinuteChunk}
}

const symbolColumns = `id, exchange_code, symbol, type, country, tick_size, point_value, lot_size, is_active`

const barColumns = `datetime, open, high, low, close, volume`

// completeBars keeps rows with any NULL OHLCV out of the store.
const completeBars = `open IS NOT NULL AND high IS NOT NULL AND low IS NOT NULL AND close IS NOT NULL AND volume IS NOT NULL`

// ListSymbols reads the catalog sorted by (exchange, symbol), inactive
// rows only when asked for.
func (s *PgStore) ListSymbols(ctx context.Context, includeInactive bool) ([]Symbol, error) {
	query := `SELECT ` + symbolColumns + ` FROM symbols`
	if !includeInactive {
		query += ` WHERE is_active`
	}
	rows, err := s.pool.Query(ctx, query+` ORDER BY exchange_code, symbol`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	symbols := []Symbol{}
	for rows.Next() {
		symbol, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		symbols = append(symbols, symbol)
	}
	return symbols, rows.Err()
}

// SymbolsByName reads every catalog row carrying the symbol, ordered by
// exchange for a stable ambiguity list.
func (s *PgStore) SymbolsByName(ctx context.Context, symbol string) ([]Symbol, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+symbolColumns+` FROM symbols WHERE symbol = $1 ORDER BY exchange_code`, symbol)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	symbols := []Symbol{}
	for rows.Next() {
		row, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		symbols = append(symbols, row)
	}
	return symbols, rows.Err()
}

func scanSymbol(row pgx.Row) (Symbol, error) {
	var symbol Symbol
	err := row.Scan(
		&symbol.ID, &symbol.Exchange, &symbol.Symbol, &symbol.Type, &symbol.Country,
		&symbol.TickSize, &symbol.PointValue, &symbol.LotSize, &symbol.IsActive,
	)
	return symbol, err
}

// Turnover7d sums the traded value of every instrument over its newest seven
// daily candles. The quotes table keeps a bar's volume and close but not its
// turnover, so the traded value of one day is volume * close. The query walks
// the catalog and reads each instrument's daily rows through the existing
// (symbol_id, interval, datetime) index: a flat aggregate over the whole table
// would scan every stored minute bar as well, which is orders of magnitude more
// rows. Instruments with no priced daily candle stay out of the map and keep no
// turnover downstream.
func (s *PgStore) Turnover7d(ctx context.Context) (map[string]float64, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT s.exchange_code, s.symbol, d.turnover
		FROM symbols s
		JOIN LATERAL (
			SELECT sum(recent.volume * recent.close) AS turnover
			FROM (
				SELECT volume, close FROM quotes
				WHERE symbol_id = s.id AND "interval" = '1D'
					AND volume IS NOT NULL AND close IS NOT NULL
				ORDER BY datetime DESC
				LIMIT 7
			) recent
		) d ON d.turnover > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	turnover := map[string]float64{}
	for rows.Next() {
		var (
			exchange string
			symbol   string
			value    float64
		)
		if err := rows.Scan(&exchange, &symbol, &value); err != nil {
			return nil, err
		}
		turnover[exchange+":"+symbol] = value
	}
	return turnover, rows.Err()
}

// ExchangeCalendar loads one exchange's schedule. A unknown exchange
// reports ok=false; a broken timezone is an error, matching the streamer.
func (s *PgStore) ExchangeCalendar(ctx context.Context, exchange string) (ExchangeCalendar, bool, error) {
	var code, timezone string
	var is24x7 bool
	err := s.pool.QueryRow(ctx,
		`SELECT code, timezone, is_24_7 FROM exchanges WHERE code = $1`, exchange).
		Scan(&code, &timezone, &is24x7)
	if errors.Is(err, pgx.ErrNoRows) {
		return ExchangeCalendar{}, false, nil
	}
	if err != nil {
		return ExchangeCalendar{}, false, err
	}
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return ExchangeCalendar{}, false, fmt.Errorf("exchange %s timezone %q: %w", exchange, timezone, err)
	}
	calendar := ExchangeCalendar{
		Code:     code,
		Location: location,
		Is24x7:   is24x7,
		Grid:     map[int][]SessionWindow{},
		Specials: map[string]SpecialDay{},
		Holidays: map[string]Holiday{},
	}
	if err := s.loadGrid(ctx, exchange, &calendar); err != nil {
		return ExchangeCalendar{}, false, err
	}
	if err := s.loadSpecials(ctx, exchange, &calendar); err != nil {
		return ExchangeCalendar{}, false, err
	}
	if err := s.loadHolidays(ctx, exchange, &calendar); err != nil {
		return ExchangeCalendar{}, false, err
	}
	return calendar, true, nil
}

func (s *PgStore) loadGrid(ctx context.Context, exchange string, calendar *ExchangeCalendar) error {
	rows, err := s.pool.Query(ctx,
		`SELECT weekday, start_time, end_time FROM trading_sessions
		WHERE exchange_code = $1 AND start_time IS NOT NULL AND end_time IS NOT NULL
		ORDER BY weekday, start_time`, exchange)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var weekday int16
		var start, end pgtype.Time
		if err := rows.Scan(&weekday, &start, &end); err != nil {
			return err
		}
		code := int(weekday)
		calendar.Grid[code] = append(calendar.Grid[code],
			SessionWindow{Start: timeOfDay(start), End: timeOfDay(end)})
	}
	return rows.Err()
}

func (s *PgStore) loadSpecials(ctx context.Context, exchange string, calendar *ExchangeCalendar) error {
	rows, err := s.pool.Query(ctx,
		`SELECT session_date, start_time, end_time, is_closed FROM special_sessions
		WHERE exchange_code = $1 ORDER BY session_date, start_time`, exchange)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var date time.Time
		var start, end pgtype.Time
		var closed bool
		if err := rows.Scan(&date, &start, &end, &closed); err != nil {
			return err
		}
		key := date.Format(dateLayout)
		day := calendar.Specials[key]
		day.Closed = day.Closed || closed
		if start.Valid && end.Valid {
			day.Windows = append(day.Windows, SessionWindow{Start: timeOfDay(start), End: timeOfDay(end)})
		}
		calendar.Specials[key] = day
	}
	return rows.Err()
}

func (s *PgStore) loadHolidays(ctx context.Context, exchange string, calendar *ExchangeCalendar) error {
	rows, err := s.pool.Query(ctx,
		`SELECT holiday_date, holiday_name FROM market_holidays WHERE exchange_code = $1`, exchange)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var date time.Time
		var name *string
		if err := rows.Scan(&date, &name); err != nil {
			return err
		}
		calendar.Holidays[date.Format(dateLayout)] = Holiday{Name: name}
	}
	return rows.Err()
}

// timeOfDay converts a PostgreSQL time into a duration since midnight.
func timeOfDay(value pgtype.Time) time.Duration {
	return time.Duration(value.Microseconds) * time.Microsecond
}

// OneMinute reads minute bars between the inclusive bounds. The read walks
// the index in chunks, never in one unbounded query.
func (s *PgStore) OneMinute(ctx context.Context, symbolID uuid.UUID, from, to time.Time) ([]Bar, error) {
	return s.readBars(ctx, symbolID, string(timeframe.Minute), from, to)
}

// Daily reads stored daily bars between the inclusive bounds.
func (s *PgStore) Daily(ctx context.Context, symbolID uuid.UUID, from, to time.Time) ([]Bar, error) {
	return s.readBars(ctx, symbolID, string(timeframe.Daily), from, to)
}

func (s *PgStore) readBars(ctx context.Context, symbolID uuid.UUID, interval string, from, to time.Time) ([]Bar, error) {
	bars := []Bar{}
	// One microsecond before the lower bound turns the first page's
	// exclusive cursor into the inclusive `from`.
	cursor := from.Add(-time.Microsecond)
	for {
		rows, err := s.pool.Query(ctx,
			`SELECT `+barColumns+` FROM quotes
			WHERE symbol_id = $1 AND "interval" = $2 AND datetime >= $3 AND datetime <= $4 AND datetime > $5
				AND `+completeBars+`
			ORDER BY datetime
			LIMIT $6`, symbolID, interval, from, to, cursor, s.chunk)
		if err != nil {
			return nil, err
		}
		page := []Bar{}
		for rows.Next() {
			bar, err := scanBar(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			page = append(page, bar)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		bars = append(bars, page...)
		if len(page) < s.chunk {
			return bars, nil
		}
		cursor = page[len(page)-1].Datetime
	}
}

func scanBar(row pgx.Row) (Bar, error) {
	var bar Bar
	err := row.Scan(&bar.Datetime, &bar.Open, &bar.High, &bar.Low, &bar.Close, &bar.Volume)
	return bar, err
}

// LastBar reads the newest complete stored bar of an interval.
func (s *PgStore) LastBar(ctx context.Context, symbolID uuid.UUID, interval string) (Bar, bool, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+barColumns+` FROM quotes
		WHERE symbol_id = $1 AND "interval" = $2 AND `+completeBars+`
		ORDER BY datetime DESC
		LIMIT 1`, symbolID, interval)
	bar, err := scanBar(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Bar{}, false, nil
	}
	if err != nil {
		return Bar{}, false, err
	}
	return bar, true, nil
}
