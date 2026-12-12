package providers

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Subscription — инструмент каталога, который стример ведёт через провайдера.
type Subscription struct {
	Symbol         string // тикер каталога, он же ключ Redis-снапшотов
	Exchange       string
	Provider       string
	ExternalSymbol string // имя инструмента у провайдера
	ExternalMarket string // площадка провайдера, если он её различает
	Route          QuoteRoute
}

// Resolve сопоставляет тикеры каталога с маршрутами: активный символ и его
// активный маппинг на провайдера, который кормит биржу котировками. Тикеры без
// маршрута, маппинга или с маппингом на другого провайдера пропускаются.
func Resolve(ctx context.Context, pool *pgxpool.Pool, routes []QuoteRoute, symbols []string) ([]Subscription, error) {
	if len(symbols) == 0 {
		return nil, nil
	}
	rows, err := pool.Query(ctx, resolveQuery, symbols)
	if err != nil {
		return nil, fmt.Errorf("providers: разбор инструментов: %w", err)
	}
	defer rows.Close()

	byExchange := make(map[string]QuoteRoute, len(routes))
	for _, route := range routes {
		byExchange[route.Exchange] = route
	}

	var subscriptions []Subscription
	for rows.Next() {
		var symbol, exchange, provider, externalSymbol string
		var externalMarket *string
		if err := rows.Scan(&symbol, &exchange, &provider, &externalSymbol, &externalMarket); err != nil {
			return nil, fmt.Errorf("providers: разбор инструментов: %w", err)
		}
		route, ok := byExchange[exchange]
		if !ok || route.Provider != provider {
			continue
		}
		subscription := Subscription{
			Symbol:         symbol,
			Exchange:       exchange,
			Provider:       provider,
			ExternalSymbol: externalSymbol,
			Route:          route,
		}
		if externalMarket != nil {
			subscription.ExternalMarket = *externalMarket
		}
		subscriptions = append(subscriptions, subscription)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("providers: разбор инструментов: %w", err)
	}
	return subscriptions, nil
}

const resolveQuery = `
SELECT s.symbol, s.exchange_code, m.provider_code, m.external_symbol, m.external_market
FROM symbols s
JOIN symbol_provider_mappings m
  ON m.symbol_id = s.id
 AND m.is_active
 AND m.valid_to IS NULL
 AND (m.valid_from IS NULL OR m.valid_from <= CURRENT_DATE)
WHERE s.is_active
  AND s.symbol = ANY($1)
ORDER BY s.symbol
`
