// Package maintenanceconfig loads the configuration of the maintenance
// container. It shares the naming of the backend's config but not its
// requirements: the executor serves no HTTP, needs no OAuth, and needs no
// secrets vault.
package maintenanceconfig

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config carries every tunable the maintenance executor reads at startup.
type Config struct {
	DatabaseURL string
	DBSchema    string
	RedisURL    string
	WorkerID    string
	Lease       time.Duration
	Heartbeat   time.Duration
	Poll        time.Duration
	Recover     time.Duration
	Batch       int
	RunTimeout  time.Duration
	LogLevel    string
	// SecretsKey is the base64 vault master key the encrypted provider secrets
	// are opened with. Only the Finam token needs it; without the key the Finam
	// job fails with a configuration error while Bybit and Hyperliquid, whose
	// APIs are public, keep working.
	SecretsKey string
}

// dbSchemaRE matches a PostgreSQL identifier that needs no quoting.
var dbSchemaRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// Load reads the environment through getenv and validates the result.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		DatabaseURL: getenv("DATABASE_URL"),
		DBSchema:    value(getenv, "DB_SCHEMA", "backtestthis"),
		RedisURL:    getenv("REDIS_URL"),
		WorkerID:    getenv("MAINTENANCE_WORKER_ID"),
		LogLevel:    value(getenv, "LOG_LEVEL", "info"),
		SecretsKey:  strings.TrimSpace(getenv("PROVIDER_SECRETS_KEY")),
	}
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	if cfg.RedisURL == "" {
		return Config{}, errors.New("REDIS_URL is required")
	}
	if !dbSchemaRE.MatchString(cfg.DBSchema) {
		return Config{}, fmt.Errorf("DB_SCHEMA: invalid PostgreSQL identifier %q", cfg.DBSchema)
	}

	seconds, err := integer(getenv, "MAINTENANCE_LEASE_SECONDS", 120)
	if err != nil {
		return Config{}, err
	}
	if seconds <= 0 {
		return Config{}, errors.New("MAINTENANCE_LEASE_SECONDS must be positive")
	}
	cfg.Lease = time.Duration(seconds) * time.Second

	heartbeat, err := integer(getenv, "MAINTENANCE_HEARTBEAT_SECONDS", 0)
	if err != nil {
		return Config{}, err
	}
	if heartbeat < 0 {
		return Config{}, errors.New("MAINTENANCE_HEARTBEAT_SECONDS must not be negative")
	}
	cfg.Heartbeat = time.Duration(heartbeat) * time.Second

	poll, err := integer(getenv, "MAINTENANCE_POLL_SECONDS", 30)
	if err != nil {
		return Config{}, err
	}
	if poll <= 0 {
		return Config{}, errors.New("MAINTENANCE_POLL_SECONDS must be positive")
	}
	cfg.Poll = time.Duration(poll) * time.Second

	recover, err := integer(getenv, "MAINTENANCE_RECOVER_SECONDS", 0)
	if err != nil {
		return Config{}, err
	}
	if recover < 0 {
		return Config{}, errors.New("MAINTENANCE_RECOVER_SECONDS must not be negative")
	}
	cfg.Recover = time.Duration(recover) * time.Second

	batch, err := integer(getenv, "MAINTENANCE_BATCH", 4)
	if err != nil {
		return Config{}, err
	}
	if batch <= 0 {
		return Config{}, errors.New("MAINTENANCE_BATCH must be positive")
	}
	cfg.Batch = batch

	runTimeout, err := integer(getenv, "MAINTENANCE_RUN_TIMEOUT_SECONDS", 0)
	if err != nil {
		return Config{}, err
	}
	if runTimeout < 0 {
		return Config{}, errors.New("MAINTENANCE_RUN_TIMEOUT_SECONDS must not be negative")
	}
	cfg.RunTimeout = time.Duration(runTimeout) * time.Second
	return cfg, nil
}

func value(getenv func(string) string, key, fallback string) string {
	if raw := getenv(key); raw != "" {
		return raw
	}
	return fallback
}

func integer(getenv func(string) string, key string, fallback int) (int, error) {
	raw := getenv(key)
	if raw == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return parsed, nil
}
