package app

import (
	"maps"
	"sort"
	"time"

	"github.com/zakharovellia/backtestthis/streamer/internal/model"
	"github.com/zakharovellia/backtestthis/streamer/internal/pipeline"
	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
)

type actionKind int

const (
	actStopStream actionKind = iota
	actStartStream
	actOpenSocket
	actCloseSocket
)

type action struct {
	kind   actionKind
	symbol string
	sub    providers.Subscription
}

func reconcileStep(running map[string]*running, desired []providers.Subscription, open func(exchange string) bool) []action {
	wanted := make(map[string]providers.Subscription, len(desired))
	for _, sub := range desired {
		wanted[sub.Symbol] = sub
	}
	var actions []action
	for _, symbol := range sortedSymbols(running) {
		if _, ok := wanted[symbol]; !ok {
			actions = append(actions, action{kind: actStopStream, symbol: symbol, sub: running[symbol].sub})
		}
	}
	for _, sub := range desired {
		current, ok := running[sub.Symbol]
		if ok && !sameSubscription(current.sub, sub) {
			actions = append(actions, action{kind: actStopStream, symbol: sub.Symbol, sub: current.sub})
			ok = false
		}
		if !ok {
			actions = append(actions, action{kind: actStartStream, symbol: sub.Symbol, sub: sub})
			if open(sub.Exchange) {
				actions = append(actions, action{kind: actOpenSocket, symbol: sub.Symbol, sub: sub})
			}
			continue
		}
		switch {
		case current.socketCancel == nil && open(sub.Exchange):
			actions = append(actions, action{kind: actOpenSocket, symbol: sub.Symbol, sub: sub})
		case current.socketCancel != nil && !open(sub.Exchange):
			actions = append(actions, action{kind: actCloseSocket, symbol: sub.Symbol, sub: sub})
		}
	}
	return actions
}

func sortedSymbols(running map[string]*running) []string {
	symbols := make([]string, 0, len(running))
	for symbol := range running {
		symbols = append(symbols, symbol)
	}
	sort.Strings(symbols)
	return symbols
}

func sameSubscription(a, b providers.Subscription) bool {
	return a.SymbolID == b.SymbolID &&
		a.Exchange == b.Exchange &&
		a.Provider == b.Provider &&
		a.ExternalSymbol == b.ExternalSymbol &&
		a.ExternalMarket == b.ExternalMarket &&
		a.Route.Endpoint == b.Route.Endpoint &&
		a.Route.HistoryURL == b.Route.HistoryURL &&
		sameConnection(a.Route.Connection, b.Route.Connection)
}

func sameConnection(a, b *providers.Connection) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ID == b.ID && maps.Equal(a.Secrets, b.Secrets)
}

func unsupportedOnce(warned map[string]bool, subs []providers.Subscription, supported func(string) bool) []string {
	present := map[string]bool{}
	for _, sub := range subs {
		if !supported(sub.Provider) {
			present[sub.Provider] = true
		}
	}
	for code := range warned {
		if !present[code] {
			delete(warned, code)
		}
	}
	var fresh []string
	for code := range present {
		if !warned[code] {
			fresh = append(fresh, code)
		}
	}
	sort.Strings(fresh)
	for _, code := range fresh {
		warned[code] = true
	}
	return fresh
}

func selectSupported(collided map[string]bool, subs []providers.Subscription, supported func(string) bool) ([]providers.Subscription, []string) {
	seen := make(map[string]bool, len(subs))
	presentCollisions := map[string]bool{}
	chosen := make([]providers.Subscription, 0, len(subs))
	for _, sub := range subs {
		if !supported(sub.Provider) {
			continue
		}
		if seen[sub.Symbol] {
			presentCollisions[sub.Symbol] = true
			continue
		}
		seen[sub.Symbol] = true
		chosen = append(chosen, sub)
	}
	for symbol := range collided {
		if !presentCollisions[symbol] {
			delete(collided, symbol)
		}
	}
	var fresh []string
	for symbol := range presentCollisions {
		if !collided[symbol] {
			fresh = append(fresh, symbol)
		}
	}
	sort.Strings(fresh)
	for _, symbol := range fresh {
		collided[symbol] = true
	}
	return chosen, fresh
}

func gapRange(now time.Time, lookback time.Duration, lastQuote time.Time, hasQuote bool, lastBar time.Time, hasBar bool) (from, to time.Time) {
	to = model.MinuteStart(now)
	floor := model.MinuteStart(to.Add(-min(lookback, pipeline.Retention)))
	if !hasQuote && !hasBar {
		return floor, to
	}
	latest := time.Time{}
	if hasQuote {
		latest = lastQuote
	}
	if hasBar && lastBar.After(latest) {
		latest = lastBar
	}
	from = model.MinuteStart(latest).Add(time.Minute)
	if from.Before(floor) {
		from = floor
	}
	return from, to
}
