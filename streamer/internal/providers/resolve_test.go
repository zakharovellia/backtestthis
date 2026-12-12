package providers

import (
	"context"
	"testing"
)

func TestResolve(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	routes, err := LoadQuotes(ctx, env.pool, env.vault)
	if err != nil {
		t.Fatal(err)
	}

	subscriptions, err := Resolve(ctx, env.pool, routes,
		[]string{"SBER", "GAZP", "BTCUSDT", "AAPL", "VTBR", "UNKNOWN"})
	if err != nil {
		t.Fatal(err)
	}
	if len(subscriptions) != 2 {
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
	if btc.Exchange != "HYPERLIQUID" || btc.Provider != "hyperliquid" ||
		btc.ExternalSymbol != "BTC" || btc.ExternalMarket != "perp" {
		t.Fatalf("BTCUSDT: %+v", btc)
	}
	if btc.Route.Endpoint != "wss://api.hyperliquid.xyz/ws" || btc.Route.Connection != nil {
		t.Fatalf("BTCUSDT маршрут: %+v", btc.Route)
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
