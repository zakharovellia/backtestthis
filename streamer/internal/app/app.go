// Package app связывает настройки провайдеров котировок, календарь бирж,
// подписки открытых графиков и потоки WebSocket.
package app

import (
	"context"
	"log/slog"
	"sync"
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

const (
	// DefaultReload — период перечитывания календаря бирж и маршрутов.
	DefaultReload = 5 * time.Minute

	defaultPoll         = 2 * time.Second
	defaultFillRetryMin = time.Second
	defaultFillRetryMax = 30 * time.Second
	ioTimeout           = 10 * time.Second
	writeTimeout        = 5 * time.Second
)

// Options — зависимости приложения. Нулевые Poll, Reload, FillRetryMin,
// FillRetryMax, Dialer и Adapters заменяются штатными значениями.
type Options struct {
	Pool         *pgxpool.Pool
	Redis        *redis.Client
	Secrets      *vault.Vault
	Pipeline     pipeline.Writer
	Log          *slog.Logger
	Poll         time.Duration
	WatchTTL     time.Duration
	GapLookback  time.Duration
	Reload       time.Duration
	FillRetryMin time.Duration
	FillRetryMax time.Duration
	Adapters     map[string]provider.Adapter
	Dialer       provider.Dialer
	Beat         func()
}

// App раз в Poll перечитывает открытые графики и приводит набор потоков
// котировок к желаемому: новым инструментам открывает соединение, исчезнувшим
// закрывает, сессионные биржи слушает только в торговые часы. Раз в Reload
// перечитывает календарь и маршруты.
type App struct {
	options  Options
	calendar *calendar.Calendar
	routes   []providers.QuoteRoute
	warned   map[string]bool
	collided map[string]bool
	streams  map[string]*running
}

type running struct {
	sub     providers.Subscription
	adapter provider.Adapter

	wake       chan struct{}
	fillCancel context.CancelFunc
	fillDone   chan struct{}

	socketCancel context.CancelFunc
	socketDone   chan struct{}
}

func (r *running) notifyFill() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *running) stopSocket() {
	if r.socketCancel == nil {
		return
	}
	r.socketCancel()
	<-r.socketDone
	r.socketCancel = nil
	r.socketDone = nil
}

func (r *running) stop() {
	r.stopSocket()
	if r.fillCancel == nil {
		return
	}
	r.fillCancel()
	<-r.fillDone
	r.fillCancel = nil
	r.fillDone = nil
}

// New собирает приложение. Адаптеры создаются один раз на процесс, поэтому все
// символы Finam делят один кэш JWT-сессии.
func New(options Options) *App {
	if options.Log == nil {
		options.Log = slog.Default()
	}
	if options.Poll <= 0 {
		options.Poll = defaultPoll
	}
	if options.Reload <= 0 {
		options.Reload = DefaultReload
	}
	if options.FillRetryMin <= 0 {
		options.FillRetryMin = defaultFillRetryMin
	}
	if options.FillRetryMax <= 0 {
		options.FillRetryMax = defaultFillRetryMax
	}
	if options.Dialer == nil {
		options.Dialer = provider.DefaultDialer()
	}
	if options.Adapters == nil {
		client := provider.NewHTTPClient()
		options.Adapters = map[string]provider.Adapter{
			"bybit":       provider.NewBybit(client),
			"hyperliquid": provider.NewHyperliquid(client),
			"finam":       provider.NewFinam(client),
		}
	}
	return &App{
		options:  options,
		warned:   map[string]bool{},
		collided: map[string]bool{},
		streams:  map[string]*running{},
	}
}

// Run работает до отмены контекста.
func (a *App) Run(ctx context.Context) error {
	if err := a.reload(ctx); err != nil {
		return err
	}
	poll := time.NewTicker(a.options.Poll)
	defer poll.Stop()
	reload := time.NewTicker(a.options.Reload)
	defer reload.Stop()
	for {
		if err := a.refresh(ctx); err != nil && ctx.Err() == nil {
			a.options.Log.Warn("обновление подписок не удалось", "error", err)
		}
		if a.options.Beat != nil {
			a.options.Beat()
		}
		select {
		case <-ctx.Done():
			a.stopAll()
			return nil
		case <-poll.C:
		case <-reload.C:
			if err := a.reload(ctx); err != nil && ctx.Err() == nil {
				a.options.Log.Warn("перезагрузка настроек не удалась", "error", err)
			}
		}
	}
}

func (a *App) reload(ctx context.Context) error {
	ioCtx, cancel := context.WithTimeout(ctx, ioTimeout)
	defer cancel()
	tradingCalendar, err := calendar.Load(ioCtx, a.options.Pool)
	if err != nil {
		return err
	}
	routes, err := providers.LoadQuotes(ioCtx, a.options.Pool, a.options.Secrets)
	if err != nil {
		return err
	}
	a.calendar = tradingCalendar
	a.routes = routes
	a.options.Log.Info("настройки загружены", "routes", len(routes))
	return nil
}

// refresh приводит набор потоков к активным подпискам.
func (a *App) refresh(ctx context.Context) error {
	ioCtx, cancel := context.WithTimeout(ctx, ioTimeout)
	defer cancel()
	symbols, err := watch.Active(ioCtx, a.options.Redis, a.options.WatchTTL, time.Now())
	if err != nil {
		return err
	}
	subscriptions, err := providers.Resolve(ioCtx, a.options.Pool, a.routes, symbols)
	if err != nil {
		return err
	}
	for _, code := range unsupportedOnce(a.warned, subscriptions, a.supported) {
		a.options.Log.Warn("провайдер не поддерживается", "provider", code)
	}
	supported, collisions := selectSupported(a.collided, subscriptions, a.supported)
	for _, symbol := range collisions {
		a.options.Log.Warn("коллизия тикера на нескольких биржах", "symbol", symbol)
	}
	now := time.Now()
	open := func(exchange string) bool { return a.calendar.Open(exchange, now) }
	a.applyBatch(ctx, reconcileStep(a.streams, supported, open))
	return nil
}

func (a *App) supported(providerCode string) bool {
	_, ok := a.options.Adapters[providerCode]
	return ok
}

func (a *App) applyBatch(ctx context.Context, actions []action) {
	var stops []*running
	var closeSockets []*running
	for _, act := range actions {
		switch act.kind {
		case actStopStream:
			if current, ok := a.streams[act.symbol]; ok {
				stops = append(stops, current)
				delete(a.streams, act.symbol)
				a.options.Log.Info("подписка закрыта", "symbol", act.symbol)
			}
		case actCloseSocket:
			if current, ok := a.streams[act.symbol]; ok {
				closeSockets = append(closeSockets, current)
				a.options.Log.Info("сессия биржи закрыта, поток остановлен",
					"symbol", act.symbol, "exchange", current.sub.Exchange)
			}
		}
	}
	if len(stops) > 0 || len(closeSockets) > 0 {
		var wg sync.WaitGroup
		for _, entry := range stops {
			wg.Add(1)
			go func(r *running) {
				defer wg.Done()
				r.stop()
			}(entry)
		}
		for _, entry := range closeSockets {
			wg.Add(1)
			go func(r *running) {
				defer wg.Done()
				r.stopSocket()
			}(entry)
		}
		wg.Wait()
	}
	for _, act := range actions {
		if act.kind == actStartStream || act.kind == actOpenSocket {
			a.apply(ctx, act)
		}
	}
}

func (a *App) apply(ctx context.Context, act action) {
	switch act.kind {
	case actStartStream:
		current := &running{
			sub:     act.sub,
			adapter: a.options.Adapters[act.sub.Provider],
			wake:    make(chan struct{}, 1),
		}
		current.wake <- struct{}{}
		fillCtx, fillCancel := context.WithCancel(ctx)
		current.fillCancel = fillCancel
		current.fillDone = make(chan struct{})
		a.streams[act.symbol] = current
		go func() {
			defer close(current.fillDone)
			defer a.recoverWorker(act.symbol, "fill")
			a.fillLoop(fillCtx, current.adapter, current.sub, current.wake)
		}()
		a.options.Log.Info("подписка открыта", "symbol", act.symbol, "provider", act.sub.Provider)
	case actOpenSocket:
		current, ok := a.streams[act.symbol]
		if !ok {
			return
		}
		streamCtx, cancel := context.WithCancel(ctx)
		current.socketCancel = cancel
		current.socketDone = make(chan struct{})
		stream := provider.NewStream(provider.StreamConfig{
			Adapter: current.adapter,
			Sub:     current.sub,
			Handler: a.handler(act.symbol),
			OnOpen:  current.notifyFill,
			Dialer:  a.options.Dialer,
			Log:     a.options.Log.With("provider", current.sub.Provider, "symbol", act.symbol),
		})
		go func() {
			defer close(current.socketDone)
			defer a.recoverWorker(act.symbol, "stream")
			stream.Run(streamCtx)
		}()
		a.options.Log.Info("поток открыт",
			"symbol", act.symbol, "provider", current.sub.Provider, "external", current.sub.ExternalSymbol)
	}
}

func (a *App) recoverWorker(symbol, role string) {
	if recovered := recover(); recovered != nil {
		a.options.Log.Error("паника в горутине символа", "symbol", symbol, "role", role, "panic", recovered)
	}
}

func (a *App) stopAll() {
	var wg sync.WaitGroup
	for symbol, current := range a.streams {
		delete(a.streams, symbol)
		wg.Add(1)
		go func(r *running) {
			defer wg.Done()
			r.stop()
		}(current)
	}
	wg.Wait()
}

func (a *App) handler(symbol string) provider.Handler {
	return func(ctx context.Context, tick model.Tick) {
		writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
		defer cancel()
		if err := a.options.Pipeline.Push(writeCtx, symbol, tick); err != nil {
			a.options.Log.Warn("запись минуты не удалась", "error", err)
		}
	}
}

func (a *App) fillLoop(ctx context.Context, adapter provider.Adapter, sub providers.Subscription, wake <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		backoff := a.options.FillRetryMin
		for {
			err := a.fill(ctx, adapter, sub)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return
			}
			a.options.Log.Warn("догон не удался", "symbol", sub.Symbol, "error", err, "retry", backoff)
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff = min(backoff*2, a.options.FillRetryMax)
		}
	}
}

func (a *App) fill(ctx context.Context, adapter provider.Adapter, sub providers.Subscription) error {
	from, to, err := a.gapBounds(ctx, sub)
	if err != nil {
		return err
	}
	if !from.Before(to) {
		return nil
	}
	bars, err := adapter.History(ctx, sub, from, to)
	if err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	added, err := a.options.Pipeline.Backfill(writeCtx, sub.Symbol, bars)
	if err != nil {
		return err
	}
	if added > 0 {
		a.options.Log.Info("пропуск закрыт", "symbol", sub.Symbol, "bars", added, "from", from, "to", to)
	}
	return nil
}

func (a *App) gapBounds(ctx context.Context, sub providers.Subscription) (time.Time, time.Time, error) {
	ioCtx, cancel := context.WithTimeout(ctx, ioTimeout)
	defer cancel()
	lastQuote, hasQuote, err := providers.LastQuoteMinute(ioCtx, a.options.Pool, sub.SymbolID)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	lastBar, hasBar, err := a.options.Pipeline.LastBar(ioCtx, sub.Symbol)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	from, to := gapRange(time.Now(), a.options.GapLookback, lastQuote, hasQuote, lastBar, hasBar)
	return from, to, nil
}
