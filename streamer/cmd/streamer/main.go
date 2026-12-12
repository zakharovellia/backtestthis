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

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/trading_helper/streamer/internal/app"
	"github.com/zakharovellia/trading_helper/streamer/internal/config"
	"github.com/zakharovellia/trading_helper/streamer/internal/health"
	"github.com/zakharovellia/trading_helper/streamer/internal/pipeline"
	"github.com/zakharovellia/trading_helper/streamer/internal/vault"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	if err := run(logger); err != nil {
		logger.Error("streamer остановлен", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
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
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}

	redisClient := redis.NewClient(&redis.Options{
		Addr:     cfg.Redis.Addr(),
		Password: cfg.Redis.Password,
		DB:       cfg.Redis.DB,
	})
	defer func() { _ = redisClient.Close() }()
	if err := redisClient.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("redis: %w", err)
	}

	probe, err := health.New(cfg.ListenAddr)
	if err != nil {
		return err
	}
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
	})
	return application.Run(ctx)
}
