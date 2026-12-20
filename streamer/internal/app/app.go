// Package app связывает настройки провайдеров котировок, календарь бирж,
// подписки открытых графиков и потоки WebSocket.
package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/backtestthis/streamer/internal/calendar"
	"github.com/zakharovellia/backtestthis/streamer/internal/model"
	"github.com/zakharovellia/backtestthis/streamer/internal/pipeline"
	"github.com/zakharovellia/backtestthis/streamer/internal/provider"
	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
	"github.com/zakharovellia/backtestthis/streamer/internal/vault"
	"github.com/zakharovellia/backtestthis/streamer/internal/watch"
)

// Options — зависимости приложения.
type Options struct {
	Pool        *pgxpool.Pool
	Redis       *redis.Client
	Secrets     *vault.Vault
	Pipeline    *pipeline.Pipeline
	Log         *slog.Logger
	Poll        time.Duration
	WatchTTL    time.Duration
	GapLookback time.Duration
}

// App раз в Poll перечитывает открытые графики и приводит набор потоков
// котировок к желаемому: новым инструментам открывает соединение, исчезнувшим
// закрывает, сессионные биржи слушает только в торговые часы.
type App struct {
	options  Options
	calendar *calendar.Calendar
	routes   []providers.QuoteRoute
	streams  map[string]*running
}

type running struct {
	sub          providers.Subscription
	adapter      provider.Adapter
	backfilled   bool
	streamCancel context.CancelFunc
}

func (r *running) stopStream() {
	if r.streamCancel != nil {
		r.streamCancel()
		r.streamCancel = nil
	}
}

// New собирает приложение.
func New(options Options) *App {
	if options.Log == nil {
		options.Log = slog.Default()
	}
	return &App{options: options, streams: map[string]*running{}}
}

// Run работает до отмены контекста.
func (a *App) Run(ctx context.Context) error {
	tradingCalendar, err := calendar.Load(ctx, a.options.Pool)
	if err != nil {
		return err
	}
	a.calendar = tradingCalendar

	routes, err := providers.LoadQuotes(ctx, a.options.Pool, a.options.Secrets)
	if err != nil {
		return err
	}
	a.routes = routes
	a.options.Log.Info("настройки загружены", "routes", len(routes))

	ticker := time.NewTicker(a.options.Poll)
	defer ticker.Stop()
	for {
		if err := a.refresh(ctx); err != nil && ctx.Err() == nil {
			a.options.Log.Warn("обновление подписок не удалось", "error", err)
		}
		select {
		case <-ctx.Done():
			a.stopAll()
			return nil
		case <-ticker.C:
		}
	}
}

// refresh приводит набор потоков к активным подпискам.
func (a *App) refresh(ctx context.Context) error {
	symbols, err := watch.Active(ctx, a.options.Redis, a.options.WatchTTL, time.Now())
	if err != nil {
		return err
	}
	subscriptions, err := providers.Resolve(ctx, a.options.Pool, a.routes, symbols)
	if err != nil {
		return err
	}
	desired := make(map[string]providers.Subscription, len(subscriptions))
	for _, sub := range subscriptions {
		desired[sub.Symbol] = sub
	}

	for symbol, current := range a.streams {
		if _, ok := desired[symbol]; ok {
			continue
		}
		current.stopStream()
		delete(a.streams, symbol)
		a.options.Log.Info("подписка закрыта", "symbol", symbol)
	}
	now := time.Now()
	for symbol, sub := range desired {
		current, ok := a.streams[symbol]
		if ok && !sameSubscription(current.sub, sub) {
			current.stopStream()
			ok = false
		}
		if !ok {
			adapter, supported := adapterFor(sub.Provider)
			if !supported {
				a.options.Log.Warn("провайдер не поддерживается", "provider", sub.Provider, "symbol", symbol)
				continue
			}
			current = &running{sub: sub, adapter: adapter}
			a.streams[symbol] = current
		}
		if !current.backfilled {
			current.backfilled = true
			go a.backfill(ctx, current.adapter, sub)
		}
		a.syncStream(ctx, symbol, current, now)
	}
	return nil
}

// syncStream держит поток инструмента в соответствии с календарём биржи.
func (a *App) syncStream(ctx context.Context, symbol string, current *running, now time.Time) {
	open := a.calendar.Open(current.sub.Exchange, now)
	switch {
	case open && current.streamCancel == nil:
		streamCtx, cancel := context.WithCancel(ctx)
		current.streamCancel = cancel
		stream := provider.NewStream(provider.StreamConfig{
			Adapter: current.adapter,
			Sub:     current.sub,
			Handler: a.handler(symbol),
			Dialer:  provider.DefaultDialer(),
			Log:     a.options.Log.With("provider", current.sub.Provider, "symbol", symbol),
		})
		go stream.Run(streamCtx)
		a.options.Log.Info("подписка открыта",
			"symbol", symbol, "provider", current.sub.Provider, "external", current.sub.ExternalSymbol)
	case !open && current.streamCancel != nil:
		current.stopStream()
		a.options.Log.Info("сессия биржи закрыта, поток остановлен",
			"symbol", symbol, "exchange", current.sub.Exchange)
	}
}

func (a *App) stopAll() {
	for symbol, current := range a.streams {
		current.stopStream()
		delete(a.streams, symbol)
	}
}

// handler пишет минуты инструмента в Redis.
func (a *App) handler(symbol string) provider.Handler {
	return func(_ context.Context, tick model.Tick) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.options.Pipeline.Push(ctx, symbol, tick); err != nil {
			a.options.Log.Warn("запись минуты не удалась", "error", err)
		}
	}
}

func sameSubscription(current, next providers.Subscription) bool {
	return current.Provider == next.Provider &&
		current.ExternalSymbol == next.ExternalSymbol &&
		current.ExternalMarket == next.ExternalMarket &&
		current.Route.Endpoint == next.Route.Endpoint &&
		current.Route.HistoryURL == next.Route.HistoryURL
}

// backfill закрывает пропуск между последней известной минутой инструмента и
// текущей: читает историю провайдера и кладёт минуты в окно live:bars.
func (a *App) backfill(ctx context.Context, adapter provider.Adapter, sub providers.Subscription) {
	from, err := a.gapStart(ctx, sub)
	if err != nil {
		a.options.Log.Warn("догон: не удалось найти начало пропуска", "symbol", sub.Symbol, "error", err)
		return
	}
	to := model.MinuteStart(time.Now())
	if !from.Before(to) {
		return
	}
	bars, err := adapter.History(ctx, sub, from, to)
	if err != nil {
		a.options.Log.Warn("догон не удался", "symbol", sub.Symbol, "error", err)
		return
	}
	for _, bar := range bars {
		if err := a.options.Pipeline.Append(ctx, sub.Symbol, bar); err != nil {
			a.options.Log.Warn("догон: запись не удалась", "symbol", sub.Symbol, "error", err)
			return
		}
	}
	if len(bars) > 0 {
		a.options.Log.Info("пропуск закрыт", "symbol", sub.Symbol, "bars", len(bars), "from", from, "to", to)
	}
}

// gapStart — первая недостающая минута: максимум последней минуты в quotes и
// в окне live:bars плюс минута; без данных — горизонт GapLookback.
func (a *App) gapStart(ctx context.Context, sub providers.Subscription) (time.Time, error) {
	var latest time.Time
	if last, ok, err := providers.LastQuoteMinute(ctx, a.options.Pool, sub.SymbolID); err != nil {
		return time.Time{}, err
	} else if ok && last.After(latest) {
		latest = last
	}
	if last, ok, err := a.options.Pipeline.LastBar(ctx, sub.Symbol); err != nil {
		return time.Time{}, err
	} else if ok && last.After(latest) {
		latest = last
	}
	if latest.IsZero() {
		return model.MinuteStart(time.Now().Add(-a.options.GapLookback)), nil
	}
	return latest.Add(time.Minute), nil
}

func adapterFor(providerCode string) (provider.Adapter, bool) {
	switch providerCode {
	case "hyperliquid":
		return provider.NewHyperliquid(nil), true
	case "bybit":
		return provider.NewBybit(nil), true
	case "finam":
		return provider.NewFinam(nil), true
	default:
		return nil, false
	}
}
