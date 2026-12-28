// Package config loads backend configuration from the environment with
// defaults and startup validation.
package config

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// Config carries every tunable the backend reads at startup.
type Config struct {
	HTTPAddr                string
	DatabaseURL             string
	DBSchema                string
	QuotesDir               string
	RedisURL                string
	GitHubClientID          string
	GitHubClientSecret      string
	AuthCallbackURL         string
	SecretsKey              string
	StateTTL                time.Duration
	SessionDays             int
	CookieSecure            bool
	AccountCacheTTL         time.Duration
	AccountSnapshotInterval time.Duration
	LiveStreamQuota         int
	LiveStreamMaxHz         int
	LiveWatchRefresh        time.Duration
	LiveStreamEntryTTL      time.Duration
	GitHubAuthorizeURL      string
	GitHubTokenURL          string
	GitHubAPIURL            string
	LogLevel                string
	RuntimeURL              string
	IndicatorRuntimeAddr    string
	Code418URL              string
	Code418Token            string
	Code418Repo             string
	Code418ReposDir         string
	TelegramBotToken        string
	TelegramBotUsername     string
	TelegramWebhookSecret   string
	LiveTickSeconds         int
}

// dbSchemaRE matches a PostgreSQL identifier that needs no quoting.
var dbSchemaRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// Load reads the environment through getenv and validates the result.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		HTTPAddr:              value(getenv, "HTTP_ADDR", ":8080"),
		DatabaseURL:           getenv("DATABASE_URL"),
		DBSchema:              value(getenv, "DB_SCHEMA", "backtestthis"),
		QuotesDir:             value(getenv, "QUOTES_DIR", "/var/lib/backtestthis/quotes"),
		RedisURL:              getenv("REDIS_URL"),
		GitHubClientID:        getenv("GITHUB_CLIENT_ID"),
		GitHubClientSecret:    getenv("GITHUB_CLIENT_SECRET"),
		AuthCallbackURL:       getenv("AUTH_CALLBACK_URL"),
		SecretsKey:            getenv("PROVIDER_SECRETS_KEY"),
		GitHubAuthorizeURL:    value(getenv, "GITHUB_AUTHORIZE_URL", "https://github.com/login/oauth/authorize"),
		GitHubTokenURL:        value(getenv, "GITHUB_TOKEN_URL", "https://github.com/login/oauth/access_token"),
		GitHubAPIURL:          value(getenv, "GITHUB_API_URL", "https://api.github.com"),
		LogLevel:              value(getenv, "LOG_LEVEL", "info"),
		RuntimeURL:            value(getenv, "RUNTIME_URL", "http://runtime:8095"),
		IndicatorRuntimeAddr:  value(getenv, "INDICATOR_RUNTIME_ADDR", "indicator-runtime:50051"),
		Code418URL:            getenv("CODE418_URL"),
		Code418Token:          getenv("CODE418_TOKEN"),
		Code418Repo:           value(getenv, "CODE418_REPO", "backtestthis"),
		Code418ReposDir:       value(getenv, "CODE418_REPOS_DIR", "/code418-repos"),
		TelegramBotToken:      getenv("TELEGRAM_BOT_TOKEN"),
		TelegramBotUsername:   getenv("TELEGRAM_BOT_USERNAME"),
		TelegramWebhookSecret: getenv("TELEGRAM_WEBHOOK_SECRET"),
	}

	seconds, err := integer(getenv, "AUTH_STATE_TTL_SECONDS", 600)
	if err != nil {
		return Config{}, err
	}
	if seconds <= 0 {
		return Config{}, errors.New("AUTH_STATE_TTL_SECONDS must be positive")
	}
	cfg.StateTTL = time.Duration(seconds) * time.Second

	cacheSeconds, err := integer(getenv, "ACCOUNT_CACHE_SECONDS", 60)
	if err != nil {
		return Config{}, err
	}
	if cacheSeconds <= 0 {
		return Config{}, errors.New("ACCOUNT_CACHE_SECONDS must be positive")
	}
	cfg.AccountCacheTTL = time.Duration(cacheSeconds) * time.Second

	snapshotSeconds, err := integer(getenv, "ACCOUNT_SNAPSHOT_SECONDS", 3600)
	if err != nil {
		return Config{}, err
	}
	if snapshotSeconds <= 0 {
		return Config{}, errors.New("ACCOUNT_SNAPSHOT_SECONDS must be positive")
	}
	cfg.AccountSnapshotInterval = time.Duration(snapshotSeconds) * time.Second

	for _, rule := range []struct {
		name     string
		fallback int
		target   *int
	}{
		{"LIVE_STREAM_QUOTA", 5, &cfg.LiveStreamQuota},
		{"LIVE_STREAM_MAX_HZ", 25, &cfg.LiveStreamMaxHz},
	} {
		value, err := integer(getenv, rule.name, rule.fallback)
		if err != nil {
			return Config{}, err
		}
		if value <= 0 {
			return Config{}, errors.New(rule.name + " must be positive")
		}
		*rule.target = value
	}

	for _, rule := range []struct {
		name     string
		fallback int
		target   *time.Duration
	}{
		{"LIVE_WATCH_REFRESH_SECONDS", 30, &cfg.LiveWatchRefresh},
		{"LIVE_STREAM_ENTRY_TTL_SECONDS", 90, &cfg.LiveStreamEntryTTL},
	} {
		value, err := integer(getenv, rule.name, rule.fallback)
		if err != nil {
			return Config{}, err
		}
		if value <= 0 {
			return Config{}, errors.New(rule.name + " must be positive")
		}
		*rule.target = time.Duration(value) * time.Second
	}

	tickSeconds, err := integer(getenv, "LIVE_TICK_SECONDS", 1)
	if err != nil {
		return Config{}, err
	}
	if tickSeconds <= 0 {
		return Config{}, errors.New("LIVE_TICK_SECONDS must be positive")
	}
	cfg.LiveTickSeconds = tickSeconds

	days, err := integer(getenv, "AUTH_SESSION_TTL_DAYS", 30)
	if err != nil {
		return Config{}, err
	}
	if days < 1 {
		days = 1
	}
	cfg.SessionDays = days

	if raw := getenv("AUTH_COOKIE_SECURE"); raw != "" {
		secure, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("AUTH_COOKIE_SECURE: %w", err)
		}
		cfg.CookieSecure = secure
	}

	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	if cfg.RedisURL == "" {
		return Config{}, errors.New("REDIS_URL is required")
	}
	if cfg.SecretsKey == "" {
		return Config{}, errors.New("PROVIDER_SECRETS_KEY is required")
	}
	if !dbSchemaRE.MatchString(cfg.DBSchema) {
		return Config{}, fmt.Errorf("DB_SCHEMA: invalid PostgreSQL identifier %q", cfg.DBSchema)
	}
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
