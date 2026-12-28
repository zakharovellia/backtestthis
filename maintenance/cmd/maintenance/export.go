package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/maintenanceconfig"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// exportBatch is how many quotes rows one keyset page reads.
const exportBatch = 5000

// exportQuotes copies every row of the old quotes table into the Parquet
// partitions. It is the one-off migration run as
// `maintenance export-quotes`; the table is left untouched so the copy can be
// verified and re-run before anything is dropped.
func exportQuotes(ctx context.Context, cfg maintenanceconfig.Config, pool *pgxpool.Pool) error {
	store, err := quoteload.NewParquetStore(quoteload.NewPgStore(pool), cfg.QuotesDir)
	if err != nil {
		return err
	}

	type series struct {
		id       uuid.UUID
		interval string
	}
	list := []series{}
	rows, err := pool.Query(ctx,
		`SELECT DISTINCT symbol_id, "interval" FROM quotes ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var s series
		if err := rows.Scan(&s.id, &s.interval); err != nil {
			rows.Close()
			return err
		}
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	slog.Info("export-quotes: серии", "count", len(list))

	exported, done := 0, 0
	for _, s := range list {
		if err := ctx.Err(); err != nil {
			return err
		}
		var tf quoteload.Timeframe
		switch s.interval {
		case string(quoteload.Minute):
			tf = quoteload.Minute
		case string(quoteload.Daily):
			tf = quoteload.Daily
		default:
			slog.Warn("export-quotes: неизвестный интервал, пропуск", "symbol_id", s.id, "interval", s.interval)
			continue
		}
		var oldest, newest *time.Time
		if err := pool.QueryRow(ctx,
			`SELECT min(datetime), max(datetime) FROM quotes WHERE symbol_id = $1 AND "interval" = $2`,
			s.id, s.interval).Scan(&oldest, &newest); err != nil {
			return fmt.Errorf("export-quotes: границы %s %s: %w", s.id, s.interval, err)
		}
		if oldest == nil || newest == nil {
			continue
		}
		cursor := oldest.Add(-time.Second)
		count := 0
		for {
			page, err := pool.Query(ctx,
				`SELECT datetime,
				        open::double precision, high::double precision, low::double precision,
				        close::double precision, COALESCE(volume, 0)::double precision
				 FROM quotes
				 WHERE symbol_id = $1 AND "interval" = $2 AND datetime > $3
				 ORDER BY datetime
				 LIMIT $4`,
				s.id, s.interval, cursor, exportBatch)
			if err != nil {
				return fmt.Errorf("export-quotes: чтение %s %s: %w", s.id, s.interval, err)
			}
			candles := make([]quoteload.Candle, 0, exportBatch)
			fetched := 0
			var lastTime time.Time
			for page.Next() {
				var c quoteload.Candle
				var open, high, low, close *float64
				if err := page.Scan(&c.Time, &open, &high, &low, &close, &c.Volume); err != nil {
					page.Close()
					return fmt.Errorf("export-quotes: строка %s %s: %w", s.id, s.interval, err)
				}
				fetched++
				lastTime = c.Time
				if open == nil || high == nil || low == nil || close == nil {
					continue
				}
				c.Open, c.High, c.Low, c.Close = *open, *high, *low, *close
				candles = append(candles, c)
			}
			if err := page.Err(); err != nil {
				page.Close()
				return err
			}
			page.Close()
			if fetched == 0 {
				break
			}
			cursor = lastTime
			if len(candles) > 0 {
				if _, err := store.UpsertCandles(ctx, s.id, tf, candles); err != nil {
					return fmt.Errorf("export-quotes: запись %s %s: %w", s.id, s.interval, err)
				}
				count += len(candles)
				exported += len(candles)
			}
			if fetched < exportBatch {
				break
			}
		}
		done++
		slog.Info("export-quotes: серия", "symbol_id", s.id, "interval", s.interval,
			"bars", count, "oldest", oldest.UTC(), "newest", newest.UTC())
	}
	slog.Info("export-quotes: готово", "series", done, "bars", exported)
	return nil
}
