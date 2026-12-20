package app

import (
	"maps"
	"sort"
	"time"

	"github.com/zakharovellia/backtestthis/streamer/internal/model"
	"github.com/zakharovellia/backtestthis/streamer/internal/pipeline"
	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
)

// actionKind — шаг сверки подписок.
type actionKind int

const (
	actStopStream actionKind = iota
	actStartStream
	actOpenSocket
	actCloseSocket
)

// action — приказ привести поток символа к желаемому состоянию.
type action struct {
	kind   actionKind
	symbol string
	sub    providers.Subscription
}

// reconcileStep сравнивает живые потоки с желаемыми подписками и выдаёт
// упорядоченные действия: исчезнувшие потоки закрываются, изменившиеся
// перезапускаются, сокет следует за календарём биржи. Чистая функция без I/O.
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

// sortedSymbols — символы потоков в устойчивом порядке.
func sortedSymbols(running map[string]*running) []string {
	symbols := make([]string, 0, len(running))
	for symbol := range running {
		symbols = append(symbols, symbol)
	}
	sort.Strings(symbols)
	return symbols
}

// sameSubscription — подписка не менялась: тот же инструмент, маршрут и
// служебное подключение с теми же секретами.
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

// sameConnection сравнивает служебные подключения: смена секрета (например,
// протухший токен Finam) обязана перезапустить поток.
func sameConnection(a, b *providers.Connection) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ID == b.ID && maps.Equal(a.Secrets, b.Secrets)
}

// unsupportedOnce выдаёт код неподдерживаемого провайдера один раз, пока он
// присутствует в подписках, и забывает его при исчезновении. warned меняется
// на месте.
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

// gapRange — границы недостающего окна минут. to — начало текущей минуты,
// floor — горизонт lookback, урезанный окном хранения live:bars: старые минуты
// всё равно не переживают подрезку, и тянуть их из истории бессмысленно.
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
