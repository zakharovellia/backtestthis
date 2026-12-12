package providers

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// LastQuoteMinute — время последней минутной свечи символа в quotes. quotes
// адресуется symbol_id, тикер каталога приходит текстом (как в backend).
func LastQuoteMinute(ctx context.Context, pool *pgxpool.Pool, symbol string) (time.Time, bool, error) {
	var last *time.Time
	if err := pool.QueryRow(ctx, lastQuoteQuery, symbol).Scan(&last); err != nil {
		return time.Time{}, false, fmt.Errorf("providers: последняя минута %s: %w", symbol, err)
	}
	if last == nil {
		return time.Time{}, false, nil
	}
	return last.UTC(), true, nil
}

const lastQuoteQuery = `
SELECT max(q.datetime)
FROM quotes q
JOIN symbols s ON s.id = q.symbol_id
WHERE s.symbol = $1 AND q."interval" = '1min'
`
