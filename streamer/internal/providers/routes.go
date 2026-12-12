// Package providers читает настройки провайдеров котировок с технического
// уровня дашборда: маршруты бирж, адреса каналов и служебные подключения.
package providers

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/trading_helper/streamer/internal/vault"
)

// Connection — служебное подключение провайдера (user_id IS NULL): настройки
// из дашборда и расшифрованные секреты.
type Connection struct {
	ID       uuid.UUID
	Label    string
	Settings map[string]string
	Secrets  map[string]string
}

// QuoteRoute — маршрут биржи к поставщику котировок: первый по priority
// провайдер с активным каналом quotes.
type QuoteRoute struct {
	Exchange   string
	Provider   string
	Priority   int16
	Protocol   string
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
			exchange, provider, protocol, url string
			priority                          int16
			historyURL                        *string
			connectionID                      *uuid.UUID
			label                             *string
			settingsRaw                       []byte
			fieldKey                          *string
			keyVersion                        *int16
			nonce, ciphertext                 []byte
		)
		if err := rows.Scan(&exchange, &provider, &priority, &protocol, &url, &historyURL,
			&connectionID, &label, &settingsRaw, &fieldKey, &keyVersion, &nonce, &ciphertext); err != nil {
			return nil, fmt.Errorf("providers: маршруты котировок: %w", err)
		}

		index, ok := byExchange[exchange]
		if !ok {
			route := QuoteRoute{
				Exchange: exchange,
				Provider: provider,
				Priority: priority,
				Protocol: protocol,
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
				ID:       *connectionID,
				Settings: map[string]string{},
				Secrets:  map[string]string{},
			}
			if label != nil {
				connection.Label = *label
			}
			if len(settingsRaw) > 0 {
				if err := json.Unmarshal(settingsRaw, &connection.Settings); err != nil {
					return nil, fmt.Errorf("providers: настройки подключения %s: %w", *connectionID, err)
				}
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

const quotesQuery = `
WITH quotes AS (
    SELECT DISTINCT ON (pe.exchange_code)
           pe.exchange_code,
           pe.provider_code,
           pe.priority,
           e.protocol,
           e.url,
           h.url AS history_url,
           pc.id AS connection_id,
           pc.label,
           pc.settings
    FROM provider_exchanges pe
    JOIN provider_endpoints e
      ON e.provider_code = pe.provider_code AND e.channel = pe.channel AND e.is_active
    LEFT JOIN provider_endpoints h
      ON h.provider_code = pe.provider_code AND h.channel = 'history' AND h.is_active
    LEFT JOIN provider_connections pc
      ON pc.provider_code = pe.provider_code AND pc.user_id IS NULL AND pc.is_active
    WHERE pe.channel = 'quotes'
    ORDER BY pe.exchange_code, pe.priority
)
SELECT q.exchange_code, q.provider_code, q.priority, q.protocol, q.url, q.history_url,
       q.connection_id, q.label, q.settings,
       s.field_key, s.key_version, s.nonce, s.ciphertext
FROM quotes q
LEFT JOIN provider_connection_secrets s ON s.connection_id = q.connection_id
ORDER BY q.exchange_code, s.field_key
`
