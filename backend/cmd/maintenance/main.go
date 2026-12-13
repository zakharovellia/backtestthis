// Command maintenance executes the admin-scheduled background jobs: the
// quote loads for Finam, Bybit, and Hyperliquid. It is a separate container
// from the backend. It wakes on a Redis signal from the API, claims the run
// in PostgreSQL under a lease, executes it through the handler registry, and
// writes progress and the outcome back to the same row.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "time/tzdata" // the alpine runtime image ships no tz database

	"github.com/zakharovellia/backtestthis/backend/internal/backend/maintenance"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/internal/logging"
	"github.com/zakharovellia/backtestthis/backend/internal/maintenanceconfig"
	"github.com/zakharovellia/backtestthis/backend/internal/pg"
	"github.com/zakharovellia/backtestthis/backend/internal/redisx"
)

func main() {
	if err := run(); err != nil {
		slog.Error("maintenance stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := maintenanceconfig.Load(os.Getenv)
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
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		cancelPing()
		return fmt.Errorf("connect to redis: %w", err)
	}
	cancelPing()

	registry := maintenance.NewRegistry(maintenance.NewStubQuoteLoaders()...)
	executor := maintenance.NewExecutor(
		scheduler.NewPgStore(pool),
		scheduler.NewRedisSubscriber(rdb),
		registry,
		maintenance.Config{
			WorkerID:        cfg.WorkerID,
			Lease:           cfg.Lease,
			Heartbeat:       cfg.Heartbeat,
			Poll:            cfg.Poll,
			RecoverInterval: cfg.Recover,
			Batch:           cfg.Batch,
			RunTimeout:      cfg.RunTimeout,
		},
	)
	slog.Info("maintenance: configured", "worker", executor.WorkerID(), "types", registry.Types())
	return executor.Run(ctx)
}
