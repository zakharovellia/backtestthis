package providers

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// LastQuoteMinute — время последней минутной свечи символа в quotes. Символ
// адресуется symbol_id, потому что по нему лежит первичный ключ quotes.
func LastQuoteMinute(ctx context.Context, pool *pgxpool.Pool, symbolID uuid.UUID) (time.Time, bool, error) {
	var last *time.Time
	if err := pool.QueryRow(ctx, lastQuoteQuery, symbolID).Scan(&last); err != nil {
		return time.Time{}, false, fmt.Errorf("providers: последняя минута %s: %w", symbolID, err)
	}
	if last == nil {
		return time.Time{}, false, nil
	}
	return last.UTC(), true, nil
}

const lastQuoteQuery = `
SELECT max(datetime)
FROM quotes
WHERE symbol_id = $1 AND "interval" = '1min'
`
