package quoteload

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/quotefs"
)

// ParquetStore keeps the catalog and provider configuration in PostgreSQL and
// the candles as Parquet partitions under one directory. It implements Store:
// the PgStore is embedded for the catalog surface, while Bounds and
// UpsertCandles read and write the partitions and keep the quote_bounds index
// row in sync.
type ParquetStore struct {
	*PgStore
	pool *pgxpool.Pool
	fs   *quotefs.Store

	mu     sync.RWMutex
	series map[uuid.UUID]seriesRef
}

// seriesRef is the partition path part of one symbol: its exchange and ticker.
type seriesRef struct {
	exchange string
	symbol   string
}

// NewParquetStore builds a Store over an existing PgStore and the partitions
// rooted at root.
func NewParquetStore(pg *PgStore, root string) (*ParquetStore, error) {
	fs, err := quotefs.New(root)
	if err != nil {
		return nil, err
	}
	return &ParquetStore{
		PgStore: pg,
		pool:    pg.pool,
		fs:      fs,
		series:  map[uuid.UUID]seriesRef{},
	}, nil
}

// seriesOf resolves the exchange and ticker of a symbol id, cached for the
// process lifetime: the catalog rows of a symbol never change identity.
func (s *ParquetStore) seriesOf(ctx context.Context, symbolID uuid.UUID) (seriesRef, error) {
	s.mu.RLock()
	ref, ok := s.series[symbolID]
	s.mu.RUnlock()
	if ok {
		return ref, nil
	}
	if err := s.pool.QueryRow(ctx,
		`SELECT exchange_code, symbol FROM symbols WHERE id = $1`, symbolID).
		Scan(&ref.exchange, &ref.symbol); err != nil {
		return seriesRef{}, fmt.Errorf("символ %s: %w", symbolID, err)
	}
	s.mu.Lock()
	s.series[symbolID] = ref
	s.mu.Unlock()
	return ref, nil
}

// Bounds reads the stored range of one instrument and timeframe from the
// quote_bounds index; a symbol that was never loaded reports Exists false.
func (s *ParquetStore) Bounds(ctx context.Context, symbolID uuid.UUID, tf Timeframe) (Bounds, error) {
	var oldest, newest time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT oldest, newest FROM quote_bounds WHERE symbol_id = $1 AND "interval" = $2`,
		symbolID, string(tf)).Scan(&oldest, &newest)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Bounds{}, nil
		}
		return Bounds{}, err
	}
	return Bounds{Oldest: oldest.UTC(), Newest: newest.UTC(), Exists: true}, nil
}

// UpsertCandles writes the candles into their month partitions, deduplicating
// by instant with the last candle winning, and widens the quote_bounds row.
func (s *ParquetStore) UpsertCandles(ctx context.Context, symbolID uuid.UUID, tf Timeframe, candles []Candle) (int, error) {
	candles = dedupeCandles(candles)
	if len(candles) == 0 {
		return 0, nil
	}
	ref, err := s.seriesOf(ctx, symbolID)
	if err != nil {
		return 0, err
	}
	bars := make([]quotefs.Bar, len(candles))
	oldest, newest := candles[0].Time.UTC(), candles[0].Time.UTC()
	for i, candle := range candles {
		bars[i] = quotefs.Bar{
			Datetime: candle.Time.UTC(),
			Open:     candle.Open,
			High:     candle.High,
			Low:      candle.Low,
			Close:    candle.Close,
			Volume:   candle.Volume,
		}
		if candle.Time.Before(oldest) {
			oldest = candle.Time.UTC()
		}
		if candle.Time.After(newest) {
			newest = candle.Time.UTC()
		}
	}
	stored, err := s.fs.Write(ref.exchange, string(tf), ref.symbol, bars)
	if err != nil {
		return 0, fmt.Errorf("запись свечей %s/%s: %w", ref.exchange, ref.symbol, err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO quote_bounds (symbol_id, "interval", oldest, newest)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (symbol_id, "interval") DO UPDATE SET
			oldest = LEAST(quote_bounds.oldest, EXCLUDED.oldest),
			newest = GREATEST(quote_bounds.newest, EXCLUDED.newest)`,
		symbolID, string(tf), oldest, newest)
	if err != nil {
		return stored, fmt.Errorf("границы котировок %s/%s: %w", ref.exchange, ref.symbol, err)
	}
	return stored, nil
}
