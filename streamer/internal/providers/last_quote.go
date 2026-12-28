package providers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// LastQuoteMinute — время последней минутной свечи символа по индексу
// quote_bounds: сами бары лежат в Parquet-партициях, а эта маленькая таблица
// хранит их границы.
func LastQuoteMinute(ctx context.Context, pool *pgxpool.Pool, symbolID uuid.UUID) (time.Time, bool, error) {
	var last time.Time
	err := pool.QueryRow(ctx, lastQuoteQuery, symbolID).Scan(&last)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("providers: последняя минута %s: %w", symbolID, err)
	}
	return last.UTC(), true, nil
}

const lastQuoteQuery = `
SELECT newest
FROM quote_bounds
WHERE symbol_id = $1 AND "interval" = '1min'
`
