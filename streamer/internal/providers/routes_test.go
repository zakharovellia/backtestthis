package providers

import (
	"context"
	"testing"
)

func TestLoadQuotes(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	routes, err := LoadQuotes(ctx, env.pool, env.vault)
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 4 {
		t.Fatalf("маршрутов: %d, %+v", len(routes), routes)
	}
	byExchange := map[string]QuoteRoute{}
	for _, route := range routes {
		byExchange[route.Exchange] = route
	}

	bybit, ok := byExchange["BYBIT"]
	if !ok {
		t.Fatal("нет маршрута BYBIT")
	}
	if bybit.Provider != "bybit" {
		t.Fatalf("BYBIT: выбран %q, ожидался bybit с активным каналом", bybit.Provider)
	}
	if bybit.Endpoint != "wss://stream.bybit.com/v5/public/linear" || bybit.Protocol != "ws" {
		t.Fatalf("BYBIT endpoint: %+v", bybit)
	}
	if bybit.Connection != nil {
		t.Fatalf("BYBIT: лишнее подключение %+v", bybit.Connection)
	}

	hyperliquid := byExchange["HYPERLIQUID"]
	if hyperliquid.Provider != "hyperliquid" || hyperliquid.Connection != nil {
		t.Fatalf("HYPERLIQUID: %+v", hyperliquid)
	}

	moex, ok := byExchange["MOEX"]
	if !ok {
		t.Fatal("нет маршрута MOEX")
	}
	if moex.Provider != "finam" || moex.Endpoint != "wss://api.finam.ru/ws" || moex.HistoryURL != "https://api.finam.ru" {
		t.Fatalf("MOEX: %+v", moex)
	}
	if moex.Connection == nil {
		t.Fatal("MOEX: нет служебного подключения")
	}
	if moex.Connection.Label != "Finam служебное" || moex.Connection.Settings["profile"] != "prod" {
		t.Fatalf("MOEX подключение: %+v", moex.Connection)
	}
	if moex.Connection.Secrets["token"] != "tok-123" || moex.Connection.Secrets["account"] != "acc-1" {
		t.Fatalf("MOEX секреты: %+v", moex.Connection.Secrets)
	}

	nyse, ok := byExchange["NYSE"]
	if !ok {
		t.Fatal("нет маршрута NYSE")
	}
	if nyse.Connection == nil || nyse.Connection.ID != moex.Connection.ID {
		t.Fatalf("NYSE: ожидалось то же служебное подключение finam, %+v", nyse.Connection)
	}
}
