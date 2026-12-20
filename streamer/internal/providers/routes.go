// Package providers читает настройки провайдеров котировок с технического
// уровня дашборда: маршруты бирж, адреса каналов и служебные подключения.
package providers

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/streamer/internal/vault"
)

// Connection — служебное подключение провайдера (user_id IS NULL) с
// расшифрованными секретами.
type Connection struct {
	ID      uuid.UUID
	Secrets map[string]string
}

// QuoteRoute — маршрут биржи к поставщику котировок: приоритетный провайдер с
// активным ws-каналом quotes и его REST-адресом истории.
type QuoteRoute struct {
	Exchange   string
	Provider   string
	Endpoint   string
	HistoryURL string      // REST-адрес истории: Finam открывает по нему JWT-сессию
	Connection *Connection // nil — канал без служебного подключения
}

// LoadQuotes читает маршруты котировок и расшифровывает секреты служебных
// подключений. Таблицы берутся из search_path пула.
func LoadQuotes(ctx context.Context, pool *pgxpool.Pool, secrets *vault.Vault) ([]QuoteRoute, error) {
	rows, err := pool.Query(ctx, quotesQuery)
	if err != nil {
		return nil, fmt.Errorf("providers: маршруты котировок: %w", err)
	}
	defer rows.Close()

	var routes []QuoteRoute
	byExchange := map[string]int{}
	connections := map[uuid.UUID]*Connection{}

	for rows.Next() {
		var (
			exchange, provider, url string
			historyURL              *string
			connectionID            *uuid.UUID
			fieldKey                *string
			keyVersion              *int16
			nonce, ciphertext       []byte
		)
		if err := rows.Scan(&exchange, &provider, &url, &historyURL,
			&connectionID, &fieldKey, &keyVersion, &nonce, &ciphertext); err != nil {
			return nil, fmt.Errorf("providers: маршруты котировок: %w", err)
		}

		index, ok := byExchange[exchange]
		if !ok {
			route := QuoteRoute{
				Exchange: exchange,
				Provider: provider,
				Endpoint: url,
			}
			if historyURL != nil {
				route.HistoryURL = *historyURL
			}
			routes = append(routes, route)
			index = len(routes) - 1
			byExchange[exchange] = index
		}

		if connectionID == nil {
			continue
		}
		connection, exists := connections[*connectionID]
		if !exists {
			connection = &Connection{
				ID:      *connectionID,
				Secrets: map[string]string{},
			}
			connections[*connectionID] = connection
		}
		routes[index].Connection = connection

		if fieldKey == nil {
			continue
		}
		if keyVersion == nil {
			return nil, fmt.Errorf("providers: секрет %s: нет версии ключа", *fieldKey)
		}
		value, err := secrets.Open(*connectionID, *fieldKey, *keyVersion, nonce, ciphertext)
		if err != nil {
			return nil, fmt.Errorf("providers: секрет %s подключения %s: %w", *fieldKey, *connectionID, err)
		}
		connection.Secrets[*fieldKey] = value
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("providers: маршруты котировок: %w", err)
	}
	return routes, nil
}

// quotesQuery выбирает по одному провайдеру на биржу. Провайдер обязан кормить
// котировки (quote_load) и иметь активный ws-эндпоинт quotes; history-адрес
// берётся только у того же провайдера и только по REST, иначе секреты одного
// провайдера ушли бы на чужой хост. Служебное подключение — активное, без
// пользователя. Порядок одинаков при каждом вызове, поэтому выбор не плавает.
const quotesQuery = `
WITH quotes AS (
    SELECT DISTINCT ON (pe.exchange_code)
           pe.exchange_code,
           pe.provider_code,
           e.url,
           h.url AS history_url,
           pc.id AS connection_id
    FROM provider_exchanges pe
    JOIN providers p
      ON p.code = pe.provider_code AND p.quote_load
    JOIN provider_endpoints e
      ON e.provider_code = pe.provider_code
     AND e.channel = 'quotes'
     AND e.is_active
     AND COALESCE(e.protocol, 'ws') = 'ws'
     AND (left(e.url, 5) = 'ws://' OR left(e.url, 6) = 'wss://')
    LEFT JOIN provider_endpoints h
      ON h.provider_code = pe.provider_code
     AND h.channel = 'history'
     AND h.is_active
     AND COALESCE(h.protocol, 'rest') = 'rest'
    LEFT JOIN provider_connections pc
      ON pc.provider_code = pe.provider_code AND pc.user_id IS NULL AND pc.is_active
    WHERE pe.channel = 'quotes' AND pe.is_active
    ORDER BY pe.exchange_code, pe.priority, pe.provider_code, pc.created_at, pc.id
)
SELECT q.exchange_code, q.provider_code, q.url, q.history_url,
       q.connection_id,
       s.field_key, s.key_version, s.nonce, s.ciphertext
FROM quotes q
LEFT JOIN provider_connection_secrets s ON s.connection_id = q.connection_id
ORDER BY q.exchange_code, s.field_key
`
