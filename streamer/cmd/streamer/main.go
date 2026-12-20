// Команда streamer держит потоки котировок открытых в дашборде графиков:
// читает настройки провайдеров, подписки streamer:watch и пишет горячие минуты
// в Redis для SSE-потока графиков.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/backtestthis/streamer/internal/app"
	"github.com/zakharovellia/backtestthis/streamer/internal/config"
	"github.com/zakharovellia/backtestthis/streamer/internal/health"
	"github.com/zakharovellia/backtestthis/streamer/internal/pipeline"
	"github.com/zakharovellia/backtestthis/streamer/internal/vault"
)

const startupTimeout = 10 * time.Second

func main() {
	level := &slog.LevelVar{}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)
	if err := run(logger, level); err != nil {
		logger.Error("streamer остановлен", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger, level *slog.LevelVar) error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	level.Set(cfg.LogLevel)
	secrets, err := vault.NewFromBase64(cfg.SecretsKey)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	poolConfig, err := pgxpool.ParseConfig(cfg.DB.DSN())
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = cfg.DB.Schema
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	defer pool.Close()
	if err := pingWithTimeout(ctx, pool.Ping); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}

	redisClient := redis.NewClient(&redis.Options{
		Addr:     cfg.Redis.Addr(),
		Password: cfg.Redis.Password,
		DB:       cfg.Redis.DB,
	})
	defer func() { _ = redisClient.Close() }()
	if err := pingWithTimeout(ctx, func(pingCtx context.Context) error {
		return redisClient.Ping(pingCtx).Err()
	}); err != nil {
		return fmt.Errorf("redis: %w", err)
	}

	probe, err := health.New(cfg.ListenAddr)
	if err != nil {
		return err
	}
	probe.WatchLoop(max(3*cfg.Poll, 30*time.Second))
	go func() {
		if err := probe.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Error("проба живости остановлена", "error", err)
		}
	}()

	application := app.New(app.Options{
		Pool:        pool,
		Redis:       redisClient,
		Secrets:     secrets,
		Pipeline:    pipeline.New(redisClient),
		Log:         logger,
		Poll:        cfg.Poll,
		WatchTTL:    cfg.WatchTTL,
		GapLookback: cfg.GapLookback,
		Beat:        probe.Beat,
	})
	return application.Run(ctx)
}

func pingWithTimeout(ctx context.Context, ping func(context.Context) error) error {
	pingCtx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	return ping(pingCtx)
}
