package providers

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Subscription — инструмент каталога, который стример ведёт через провайдера.
type Subscription struct {
	SymbolID       uuid.UUID
	Symbol         string // тикер каталога, он же ключ Redis-снапшотов
	Exchange       string
	Provider       string
	ExternalSymbol string // имя инструмента у провайдера
	ExternalMarket string // площадка провайдера, если он её различает
	Route          QuoteRoute
}

// Resolve сопоставляет тикеры каталога с маршрутами: активный символ и его
// активный маппинг на провайдера, который кормит биржу котировками. Для одного
// symbol_id берётся первый маппинг в детерминированном порядке запроса
// (самый свежий valid_from), а одноимённые тикеры разных бирж возвращаются оба,
// чтобы неподдерживаемый маршрут одной биржи не заслонил рабочую биржу.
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
	seen := make(map[uuid.UUID]bool)
	for rows.Next() {
		var symbolID uuid.UUID
		var symbol, exchange, provider, externalSymbol string
		var externalMarket *string
		if err := rows.Scan(&symbolID, &symbol, &exchange, &provider, &externalSymbol, &externalMarket); err != nil {
			return nil, fmt.Errorf("providers: разбор инструментов: %w", err)
		}
		route, ok := byExchange[exchange]
		if !ok || route.Provider != provider {
			continue
		}
		if seen[symbolID] {
			continue
		}
		seen[symbolID] = true
		subscription := Subscription{
			SymbolID:       symbolID,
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
SELECT s.id, s.symbol, s.exchange_code, m.provider_code, m.external_symbol, m.external_market
FROM symbols s
JOIN symbol_provider_mappings m
  ON m.symbol_id = s.id
 AND m.is_active
 AND m.valid_to IS NULL
 AND (m.valid_from IS NULL OR m.valid_from <= CURRENT_DATE)
JOIN providers p
  ON p.code = m.provider_code AND p.quote_load
WHERE s.is_active
  AND s.symbol = ANY($1)
ORDER BY s.symbol, s.exchange_code, m.provider_code, m.valid_from DESC NULLS LAST, m.id
`
