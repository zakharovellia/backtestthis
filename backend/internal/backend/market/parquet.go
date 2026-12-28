package market

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/quotefs"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/timeframe"
)

// ParquetStore reads stored bars from quotefs partitions while the catalog and
// the trading calendar stay on the embedded PgStore. The partition path of a
// symbol is <exchange>/<interval>/<symbol>, resolved once per process from the
// symbols table.
type ParquetStore struct {
	*PgStore
	fs *quotefs.Store

	mu   sync.RWMutex
	keys map[uuid.UUID]seriesKey

	turnoverMu       sync.Mutex
	turnover         map[string]float64
	turnoverAt       time.Time
	turnoverTTL      time.Duration
	turnoverInflight *turnoverCall
}

type turnoverCall struct {
	done chan struct{}
	res  map[string]float64
	err  error
}

type turnoverCandidate struct {
	exchange string
	symbol   string
	newest   time.Time
}

// seriesKey is the partition path part of one symbol.
type seriesKey struct {
	exchange string
	symbol   string
}

// NewParquetStore builds a Store over a pgxpool and the partition directory.
func NewParquetStore(pool *pgxpool.Pool, root string) (*ParquetStore, error) {
	fs, err := quotefs.New(root)
	if err != nil {
		return nil, err
	}
	return &ParquetStore{
		PgStore:     NewPgStore(pool),
		fs:          fs,
		keys:        map[uuid.UUID]seriesKey{},
		turnoverTTL: 10 * time.Minute,
	}, nil
}

// keyOf resolves the exchange and ticker of a symbol id, cached for the
// process lifetime.
func (s *ParquetStore) keyOf(ctx context.Context, symbolID uuid.UUID) (seriesKey, error) {
	s.mu.RLock()
	key, ok := s.keys[symbolID]
	s.mu.RUnlock()
	if ok {
		return key, nil
	}
	if err := s.pool.QueryRow(ctx,
		`SELECT exchange_code, symbol FROM symbols WHERE id = $1`, symbolID).
		Scan(&key.exchange, &key.symbol); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return seriesKey{}, ErrNotFound
		}
		return seriesKey{}, err
	}
	s.mu.Lock()
	s.keys[symbolID] = key
	s.mu.Unlock()
	return key, nil
}

// OneMinute reads stored minute bars between the inclusive bounds.
func (s *ParquetStore) OneMinute(ctx context.Context, symbolID uuid.UUID, from, to time.Time) ([]Bar, error) {
	return s.readBars(ctx, symbolID, string(timeframe.Minute), from, to)
}

// Daily reads stored daily bars between the inclusive bounds.
func (s *ParquetStore) Daily(ctx context.Context, symbolID uuid.UUID, from, to time.Time) ([]Bar, error) {
	return s.readBars(ctx, symbolID, string(timeframe.Daily), from, to)
}

func (s *ParquetStore) readBars(ctx context.Context, symbolID uuid.UUID, interval string, from, to time.Time) ([]Bar, error) {
	key, err := s.keyOf(ctx, symbolID)
	if err != nil {
		return nil, err
	}
	stored, err := s.fs.Read(key.exchange, interval, key.symbol, from, to)
	if err != nil {
		return nil, fmt.Errorf("котировки %s/%s %s: %w", key.exchange, key.symbol, interval, err)
	}
	bars := make([]Bar, 0, len(stored))
	for _, bar := range stored {
		bars = append(bars, Bar{
			Datetime: bar.Datetime,
			Open:     bar.Open,
			High:     bar.High,
			Low:      bar.Low,
			Close:    bar.Close,
			Volume:   bar.Volume,
		})
	}
	return bars, nil
}

// LastBar reads the newest stored bar of an interval.
func (s *ParquetStore) LastBar(ctx context.Context, symbolID uuid.UUID, interval string) (Bar, bool, error) {
	key, err := s.keyOf(ctx, symbolID)
	if err != nil {
		return Bar{}, false, err
	}
	bar, ok, err := s.fs.Last(key.exchange, interval, key.symbol)
	if err != nil || !ok {
		return Bar{}, false, err
	}
	return Bar{
		Datetime: bar.Datetime,
		Open:     bar.Open,
		High:     bar.High,
		Low:      bar.Low,
		Close:    bar.Close,
		Volume:   bar.Volume,
	}, true, nil
}

// Turnover7d sums volume * close over the newest seven daily bars of every
// symbol that has daily partitions, keyed "EXCHANGE:SYMBOL". The answer is
// cached briefly and concurrent cold misses coalesce into a single scan so the
// picker does not stampede the filesystem after startup or cache expiry.
func (s *ParquetStore) Turnover7d(ctx context.Context) (map[string]float64, error) {
	return s.turnover7dWithLoader(ctx, s.loadTurnover7d)
}

func (s *ParquetStore) turnover7dWithLoader(
	ctx context.Context,
	loader func(context.Context) (map[string]float64, error),
) (map[string]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.turnoverMu.Lock()
	if s.turnover != nil && time.Since(s.turnoverAt) < s.turnoverTTL {
		cached := s.turnover
		s.turnoverMu.Unlock()
		return cached, nil
	}
	if call := s.turnoverInflight; call != nil {
		s.turnoverMu.Unlock()
		select {
		case <-call.done:
			return call.res, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &turnoverCall{done: make(chan struct{})}
	s.turnoverInflight = call
	s.turnoverMu.Unlock()

	turnover, err := loader(ctx)

	s.turnoverMu.Lock()
	if err == nil {
		s.turnover = turnover
		s.turnoverAt = time.Now()
	}
	call.res = turnover
	call.err = err
	s.turnoverInflight = nil
	close(call.done)
	s.turnoverMu.Unlock()
	return turnover, err
}

func (s *ParquetStore) loadTurnover7d(ctx context.Context) (map[string]float64, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT s.exchange_code, s.symbol, b.newest
		FROM symbols s
		JOIN quote_bounds b ON b.symbol_id = s.id AND b."interval" = '1D'`)
	if err != nil {
		return nil, err
	}
	candidates := []turnoverCandidate{}
	for rows.Next() {
		var c turnoverCandidate
		if err := rows.Scan(&c.exchange, &c.symbol, &c.newest); err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	return s.scanTurnover7d(ctx, candidates)
}

func (s *ParquetStore) scanTurnover7d(ctx context.Context, candidates []turnoverCandidate) (map[string]float64, error) {
	turnover := make(map[string]float64, len(candidates))
	for _, c := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		from := c.newest.Add(-30 * 24 * time.Hour)
		bars, err := s.fs.Read(c.exchange, string(timeframe.Daily), c.symbol, from, c.newest)
		if err != nil {
			slog.Warn("market: пропуск символа при расчёте turnover_7d",
				"exchange", c.exchange, "symbol", c.symbol, "err", err)
			continue
		}
		if len(bars) > 7 {
			bars = bars[len(bars)-7:]
		}
		var sum float64
		for _, bar := range bars {
			sum += bar.Volume * bar.Close
		}
		if sum > 0 {
			turnover[c.exchange+":"+c.symbol] = sum
		}
	}
	return turnover, nil
}
