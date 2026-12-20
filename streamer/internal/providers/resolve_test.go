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
