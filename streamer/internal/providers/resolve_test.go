package providers

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestResolve(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	routes, err := LoadQuotes(ctx, env.pool, env.vault)
	if err != nil {
		t.Fatal(err)
	}
	symbols := []string{"SBER", "BTCUSDT", "VTBR", "TIEUSDT", "DUAL", "UNKNOWN"}

	subscriptions, err := Resolve(ctx, env.pool, routes, symbols)
	if err != nil {
		t.Fatal(err)
	}
	if len(subscriptions) != 4 {
		t.Fatalf("подписок: %d, %+v", len(subscriptions), subscriptions)
	}
	bySymbol := map[string]Subscription{}
	for _, subscription := range subscriptions {
		bySymbol[subscription.Symbol] = subscription
	}

	sber, ok := bySymbol["SBER"]
	if !ok {
		t.Fatal("нет подписки SBER")
	}
	if sber.SymbolID != uuid.MustParse(sberSymbolID) {
		t.Fatalf("SBER SymbolID: %s", sber.SymbolID)
	}
	if sber.Exchange != "MOEX" || sber.Provider != "finam" ||
		sber.ExternalSymbol != "SBER" || sber.ExternalMarket != "MOEX" {
		t.Fatalf("SBER: %+v", sber)
	}
	if sber.Route.Endpoint != "wss://api.finam.ru/ws" || sber.Route.Connection == nil {
		t.Fatalf("SBER маршрут: %+v", sber.Route)
	}

	btc, ok := bySymbol["BTCUSDT"]
	if !ok {
		t.Fatal("нет подписки BTCUSDT")
	}
	if btc.SymbolID != uuid.MustParse(btcSymbolID) {
		t.Fatalf("BTCUSDT SymbolID: %s", btc.SymbolID)
	}
	if btc.Exchange != "HYPERLIQUID" || btc.Provider != "hyperliquid" ||
		btc.ExternalSymbol != "BTC" || btc.ExternalMarket != "perp" {
		t.Fatalf("BTCUSDT: %+v", btc)
	}
	if btc.Route.Endpoint != "wss://api.hyperliquid.xyz/ws" || btc.Route.Connection != nil {
		t.Fatalf("BTCUSDT маршрут: %+v", btc.Route)
	}

	tie, ok := bySymbol["TIEUSDT"]
	if !ok {
		t.Fatal("нет подписки TIEUSDT")
	}
	if tie.Provider != "tiea" || tie.ExternalSymbol != "TIE" {
		t.Fatalf("TIEUSDT: %+v", tie)
	}

	dual, ok := bySymbol["DUAL"]
	if !ok {
		t.Fatal("нет подписки DUAL")
	}
	if dual.ExternalSymbol != "DUAL_NEW" {
		t.Fatalf("DUAL: ожидался свежий маппинг DUAL_NEW, %+v", dual)
	}

	if _, ok := bySymbol["VTBR"]; ok {
		t.Fatal("неактивный символ не должен попадать в подписки")
	}
	if _, ok := bySymbol["UNKNOWN"]; ok {
		t.Fatal("символ без маппинга не должен попадать в подписки")
	}
}

func TestResolveDeterministic(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	routes, err := LoadQuotes(ctx, env.pool, env.vault)
	if err != nil {
		t.Fatal(err)
	}
	symbols := []string{"SBER", "BTCUSDT", "TIEUSDT", "DUAL"}

	first, err := Resolve(ctx, env.pool, routes, symbols)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		next, err := Resolve(ctx, env.pool, routes, symbols)
		if err != nil {
			t.Fatal(err)
		}
		if len(next) != len(first) {
			t.Fatalf("вызов %d: подписок %d, ожидалось %d", i, len(next), len(first))
		}
		for j := range first {
			if next[j] != first[j] {
				t.Fatalf("вызов %d: подписка %d плавает: %+v против %+v", i, j, next[j], first[j])
			}
		}
	}
}

func TestResolveEmptySymbols(t *testing.T) {
	env := setupTestEnv(t)
	subscriptions, err := Resolve(context.Background(), env.pool, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(subscriptions) != 0 {
		t.Fatalf("подписки: %+v", subscriptions)
	}
}

func TestResolveReturnsBothExchangesForCollidingSymbol(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO exchanges (code, timezone, is_24_7) VALUES ('AAA_UNSUP', 'UTC', true);
		INSERT INTO providers (code, name, quote_load) VALUES ('unsup_prov', 'Unsup', true);
		INSERT INTO provider_endpoints (provider_code, channel, protocol, url, is_active) VALUES
		    ('unsup_prov', 'quotes', 'ws', 'wss://unsup.example/ws', true);
		INSERT INTO provider_exchanges (exchange_code, channel, provider_code, priority, is_active) VALUES
		    ('AAA_UNSUP', 'quotes', 'unsup_prov', 100, true);
		INSERT INTO symbols (id, exchange_code, symbol, is_active) VALUES
		    ('bbbbbbbb-0000-0000-0000-000000000001', 'AAA_UNSUP', 'SBER', true);
		INSERT INTO symbol_provider_mappings (symbol_id, provider_code, external_symbol, valid_from, is_active) VALUES
		    ('bbbbbbbb-0000-0000-0000-000000000001', 'unsup_prov', 'SBER_X', DATE '2026-01-01', true);
	`); err != nil {
		t.Fatal(err)
	}

	routes, err := LoadQuotes(ctx, env.pool, env.vault)
	if err != nil {
		t.Fatal(err)
	}
	subs, err := Resolve(ctx, env.pool, routes, []string{"SBER"})
	if err != nil {
		t.Fatal(err)
	}
	if len(subs) != 2 || subs[0].Exchange != "AAA_UNSUP" || subs[1].Exchange != "MOEX" {
		t.Fatalf("ожидались обе биржи для фильтрации поддерживаемости в app: %+v", subs)
	}
}
