// Command backend serves the backtestthis HTTP API.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "time/tzdata" // the alpine runtime image ships no tz database

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/backtests"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicatorclient"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicators"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/live"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/notes"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/runtimeclient"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/strategies"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/templates"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/vault"
	"github.com/zakharovellia/backtestthis/backend/internal/config"
	"github.com/zakharovellia/backtestthis/backend/internal/httpsrv"
	"github.com/zakharovellia/backtestthis/backend/internal/logging"
	"github.com/zakharovellia/backtestthis/backend/internal/pg"
	"github.com/zakharovellia/backtestthis/backend/internal/redisx"
)

// liveAccounts adapts the providers and account services to the primary
// account summary the live showcase needs.
type liveAccounts struct {
	providers *providers.Service
	account   *account.Service
}

func (a liveAccounts) PrimaryAccount(ctx context.Context, actor auth.Actor) (providers.Account, bool, error) {
	return a.providers.PrimaryAccount(ctx, actor)
}

func (a liveAccounts) Summary(ctx context.Context, actor auth.Actor, id uuid.UUID) (account.Summary, error) {
	return a.account.Summary(ctx, actor, id)
}

func main() {
	if err := run(); err != nil {
		slog.Error("backend stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	logger, err := logging.New(cfg.LogLevel)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pg.New(ctx, cfg.DatabaseURL, cfg.DBSchema)
	if err != nil {
		return err
	}
	defer pool.Close()

	rdb, err := redisx.New(cfg.RedisURL)
	if err != nil {
		return err
	}
	defer rdb.Close()
	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelPing()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		return err
	}

	svc := auth.NewService(
		auth.NewPgStore(pool),
		auth.NewRedisStateStore(rdb),
		auth.NewOAuth(auth.OAuthConfig{
			ClientID:     cfg.GitHubClientID,
			Secret:       cfg.GitHubClientSecret,
			AuthorizeURL: cfg.GitHubAuthorizeURL,
			TokenURL:     cfg.GitHubTokenURL,
			APIURL:       cfg.GitHubAPIURL,
		}),
		auth.ServiceConfig{
			StateTTL:     cfg.StateTTL,
			SessionDays:  cfg.SessionDays,
			CookieSecure: cfg.CookieSecure,
			CallbackURL:  cfg.AuthCallbackURL,
		},
	)
	// The scheduler publishes a wake-up signal to the maintenance container
	// after any change that can make a run due. The signal is a hint: the
	// schedule and the pending run are already committed, so the executor's
	// fallback poll picks up a lost signal.
	schedulerSvc := scheduler.NewService(scheduler.NewPgStore(pool)).
		WithNotifier(scheduler.NewRedisNotifier(rdb))
	marketStore, err := market.NewParquetStore(pool, cfg.QuotesDir)
	if err != nil {
		return err
	}
	marketHot := market.NewHot(rdb)
	marketSvc := market.NewService(marketStore, marketHot)
	templatesSvc := templates.NewService(templates.NewPgStore(pool), marketStore)
	notesSvc := notes.NewService(notes.NewPgStore(pool), marketStore)

	secretsVault, err := vault.NewFromBase64(cfg.SecretsKey)
	if err != nil {
		return err
	}
	providerStore := providers.NewPgStore(pool)
	providerSvc := providers.NewService(
		providerStore,
		secretsVault,
		providers.NewProber(providerStore),
		providers.NewLastCheck(rdb),
	)
	// Public catalogs (Hyperliquid, Bybit) refresh in the background: the
	// deploy needs no manual sync, a failing exchange never delays
	// startup, and the loop stops with ctx on shutdown.
	providerSvc.StartCatalogSync(ctx)
	accountSvc := account.NewService(
		providerSvc,
		account.NewPgStore(pool),
		account.NewRedisCache(rdb, cfg.AccountCacheTTL),
		cfg.AccountCacheTTL,
		cfg.AccountSnapshotInterval,
	)
	liveSvc := live.NewService(
		live.NewPgStore(pool),
		marketHot,
		marketStore,
		live.NewRedis(rdb),
		svc,
		liveAccounts{providers: providerSvc, account: accountSvc},
		live.ServiceConfig{
			Quota:    cfg.LiveStreamQuota,
			MaxHz:    cfg.LiveStreamMaxHz,
			Refresh:  cfg.LiveWatchRefresh,
			EntryTTL: cfg.LiveStreamEntryTTL,
		},
	)

	runtimeClient := runtimeclient.New(cfg.RuntimeURL)
	indicatorClient, err := indicatorclient.New(cfg.IndicatorRuntimeAddr)
	if err != nil {
		return err
	}
	defer indicatorClient.Close()
	indicatorsHandlers := &indicators.Handlers{
		Client: indicatorClient,
		Quotes: marketSvc,
		Store:  indicators.NewStore(pool),
	}
	strategiesSvc := strategies.NewService(pool, strategies.Code418Config{
		URL: cfg.Code418URL, Token: cfg.Code418Token, Repo: cfg.Code418Repo,
		ReposDir: cfg.Code418ReposDir,
	})
	strategiesHandlers := &strategies.Handlers{Svc: strategiesSvc}
	backtestsSvc := backtests.NewService(pool, marketStore, rdb)
	backtestsHandlers := &backtests.Handlers{Svc: backtestsSvc}
	liveControl := live.NewControl(live.ControlConfig{
		Pool: pool, Redis: rdb, Runtime: nil, Catalog: marketStore,
		Hot: marketHot, Accounts: accountSvc,
		Telegram: live.TelegramConfig{
			Token: cfg.TelegramBotToken, Username: cfg.TelegramBotUsername,
			WebhookSecret: cfg.TelegramWebhookSecret,
		},
		Tick: time.Duration(cfg.LiveTickSeconds) * time.Second,
	})
	go liveControl.Run(ctx)

	srv := httpsrv.New(cfg.HTTPAddr, server.New(server.Deps{
		Auth: svc, Scheduler: schedulerSvc, Market: marketSvc,
		Templates: templatesSvc, Notes: notesSvc, Providers: providerSvc,
		Account: accountSvc, Live: liveSvc,
		Indicators: indicatorsHandlers, Strategies: strategiesHandlers,
		Backtests:        backtestsHandlers,
		LiveControl:      &live.ControlHandlers{Svc: liveControl},
		Runtime:          runtimeClient,
		IndicatorRuntime: indicatorClient,
	}))

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.ListenAndServe()
	}()
	slog.Info("backend listening", "addr", cfg.HTTPAddr)

	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()
	return srv.Shutdown(shutdownCtx)
}
