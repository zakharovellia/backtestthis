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
	if len(routes) != 9 {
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
	if bybit.Provider != "bybit" || bybit.Endpoint != "wss://stream.bybit.com/v5/public/linear" {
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
	if moex.Connection == nil || moex.Connection.ID != testFinamConnectionID {
		t.Fatalf("MOEX: нет служебного подключения finam, %+v", moex.Connection)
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
	// tradingview отдаёт history только по ws, поэтому history-адрес NYSE
	// должен прийти от finam, а не от tradingview.
	if nyse.HistoryURL != "https://api.finam.ru" {
		t.Fatalf("NYSE history: %q", nyse.HistoryURL)
	}

	if _, ok := byExchange["QUOTEOFF"]; ok {
		t.Fatal("провайдер с quote_load=false не должен маршрутизироваться")
	}
	if _, ok := byExchange["HTTPURL"]; ok {
		t.Fatal("http-адрес не должен попадать в ws-канал quotes")
	}

	if dormant, ok := byExchange["DORMANT"]; !ok || dormant.Provider != "dormant_b" {
		t.Fatalf("DORMANT: неактивный маршрут не должен выигрывать: %+v", dormant)
	}

	priority, ok := byExchange["PRIORITY"]
	if !ok {
		t.Fatal("нет маршрута PRIORITY")
	}
	if priority.Provider != "lowprio" || priority.Endpoint != "wss://lowprio.example/ws" {
		t.Fatalf("PRIORITY: приоритет 40000 должен грузиться и обгонять 50000: %+v", priority)
	}

	if nullproto, ok := byExchange["PROTOCOLNULL"]; !ok || nullproto.Provider != "nullproto" {
		t.Fatalf("PROTOCOLNULL: NULL-протокол должен читаться как ws: %+v", nullproto)
	}

	if tie, ok := byExchange["TIE"]; !ok || tie.Provider != "tiea" {
		t.Fatalf("TIE: при равном приоритете выигрывает младший provider_code: %+v", tie)
	}
}

func TestLoadQuotesNeverBindsForeignHistoryHost(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO providers (code, name, quote_load) VALUES ('foreignhist', 'ForeignHist', true);
		INSERT INTO provider_endpoints (provider_code, channel, protocol, url, is_active) VALUES
		    ('foreignhist', 'history', 'rest', 'https://foreign.example', true);
		INSERT INTO provider_exchanges (exchange_code, channel, provider_code, priority, is_active) VALUES
		    ('MOEX', 'history', 'foreignhist', 1, true);
	`); err != nil {
		t.Fatal(err)
	}

	routes, err := LoadQuotes(ctx, env.pool, env.vault)
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range routes {
		if route.Exchange == "MOEX" {
			if route.Provider != "finam" || route.HistoryURL != "https://api.finam.ru" {
				t.Fatalf("MOEX получил чужой адрес истории: %+v", route)
			}
			return
		}
	}
	t.Fatal("маршрут MOEX не найден")
}

func TestLoadQuotesDeterministic(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	first, err := LoadQuotes(ctx, env.pool, env.vault)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		next, err := LoadQuotes(ctx, env.pool, env.vault)
		if err != nil {
			t.Fatal(err)
		}
		if len(next) != len(first) {
			t.Fatalf("вызов %d: маршрутов %d, ожидалось %d", i, len(next), len(first))
		}
		for j := range first {
			if next[j].Exchange != first[j].Exchange || next[j].Provider != first[j].Provider {
				t.Fatalf("вызов %d: маршрут %d плавает: %+v против %+v", i, j, next[j], first[j])
			}
		}
	}
}
