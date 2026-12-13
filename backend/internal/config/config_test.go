package config

import (
	"testing"
	"time"
)

func getenvFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// testSecretsKey is a valid 32-byte base64 master key for the fixtures.
const testSecretsKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY"

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(getenvFrom(map[string]string{
		"DATABASE_URL":         "postgres://x",
		"REDIS_URL":            "redis://y",
		"PROVIDER_SECRETS_KEY": testSecretsKey,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr %q", cfg.HTTPAddr)
	}
	if cfg.StateTTL != 600*time.Second {
		t.Errorf("StateTTL %v", cfg.StateTTL)
	}
	if cfg.SessionDays != 30 {
		t.Errorf("SessionDays %d", cfg.SessionDays)
	}
	if cfg.CookieSecure {
		t.Error("CookieSecure should default to false")
	}
	if cfg.GitHubAuthorizeURL != "https://github.com/login/oauth/authorize" {
		t.Errorf("GitHubAuthorizeURL %q", cfg.GitHubAuthorizeURL)
	}
	if cfg.GitHubTokenURL != "https://github.com/login/oauth/access_token" {
		t.Errorf("GitHubTokenURL %q", cfg.GitHubTokenURL)
	}
	if cfg.GitHubAPIURL != "https://api.github.com" {
		t.Errorf("GitHubAPIURL %q", cfg.GitHubAPIURL)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel %q", cfg.LogLevel)
	}
	if cfg.DBSchema != "backtestthis" {
		t.Errorf("DBSchema %q", cfg.DBSchema)
	}
}

func TestLoadAccountIntervals(t *testing.T) {
	cfg, err := Load(getenvFrom(map[string]string{
		"DATABASE_URL":         "postgres://x",
		"REDIS_URL":            "redis://y",
		"PROVIDER_SECRETS_KEY": testSecretsKey,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AccountCacheTTL != 60*time.Second {
		t.Errorf("AccountCacheTTL %v", cfg.AccountCacheTTL)
	}
	if cfg.AccountSnapshotInterval != 3600*time.Second {
		t.Errorf("AccountSnapshotInterval %v", cfg.AccountSnapshotInterval)
	}
	if cfg.LiveStreamQuota != 5 || cfg.LiveStreamMaxHz != 25 ||
		cfg.LiveWatchRefresh != 30*time.Second || cfg.LiveStreamEntryTTL != 90*time.Second {
		t.Errorf("live defaults: %v %v %v %v", cfg.LiveStreamQuota, cfg.LiveStreamMaxHz,
			cfg.LiveWatchRefresh, cfg.LiveStreamEntryTTL)
	}

	cfg, err = Load(getenvFrom(map[string]string{
		"DATABASE_URL":             "postgres://x",
		"REDIS_URL":                "redis://y",
		"PROVIDER_SECRETS_KEY":     testSecretsKey,
		"ACCOUNT_CACHE_SECONDS":    "30",
		"ACCOUNT_SNAPSHOT_SECONDS": "1800",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AccountCacheTTL != 30*time.Second || cfg.AccountSnapshotInterval != 1800*time.Second {
		t.Errorf("explicit intervals: %v %v", cfg.AccountCacheTTL, cfg.AccountSnapshotInterval)
	}

	cfg, err = Load(getenvFrom(map[string]string{
		"DATABASE_URL":                  "postgres://x",
		"REDIS_URL":                     "redis://y",
		"PROVIDER_SECRETS_KEY":          testSecretsKey,
		"LIVE_STREAM_QUOTA":             "7",
		"LIVE_STREAM_MAX_HZ":            "10",
		"LIVE_WATCH_REFRESH_SECONDS":    "15",
		"LIVE_STREAM_ENTRY_TTL_SECONDS": "60",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LiveStreamQuota != 7 || cfg.LiveStreamMaxHz != 10 ||
		cfg.LiveWatchRefresh != 15*time.Second || cfg.LiveStreamEntryTTL != 60*time.Second {
		t.Errorf("explicit live values: %v %v %v %v", cfg.LiveStreamQuota, cfg.LiveStreamMaxHz,
			cfg.LiveWatchRefresh, cfg.LiveStreamEntryTTL)
	}

	for name, values := range map[string]map[string]string{
		"zero cache": {
			"DATABASE_URL": "postgres://x", "REDIS_URL": "redis://y",
			"PROVIDER_SECRETS_KEY": testSecretsKey, "ACCOUNT_CACHE_SECONDS": "0",
		},
		"negative snapshot": {
			"DATABASE_URL": "postgres://x", "REDIS_URL": "redis://y",
			"PROVIDER_SECRETS_KEY": testSecretsKey, "ACCOUNT_SNAPSHOT_SECONDS": "-5",
		},
		"zero stream quota": {
			"DATABASE_URL": "postgres://x", "REDIS_URL": "redis://y",
			"PROVIDER_SECRETS_KEY": testSecretsKey, "LIVE_STREAM_QUOTA": "0",
		},
		"negative max hz": {
			"DATABASE_URL": "postgres://x", "REDIS_URL": "redis://y",
			"PROVIDER_SECRETS_KEY": testSecretsKey, "LIVE_STREAM_MAX_HZ": "-1",
		},
		"zero watch refresh": {
			"DATABASE_URL": "postgres://x", "REDIS_URL": "redis://y",
			"PROVIDER_SECRETS_KEY": testSecretsKey, "LIVE_WATCH_REFRESH_SECONDS": "0",
		},
		"zero entry ttl": {
			"DATABASE_URL": "postgres://x", "REDIS_URL": "redis://y",
			"PROVIDER_SECRETS_KEY": testSecretsKey, "LIVE_STREAM_ENTRY_TTL_SECONDS": "0",
		},
	} {
		if _, err := Load(getenvFrom(values)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestLoadRequiredValues(t *testing.T) {
	if _, err := Load(getenvFrom(nil)); err == nil {
		t.Error("expected DATABASE_URL error")
	}
	if _, err := Load(getenvFrom(map[string]string{"DATABASE_URL": "p"})); err == nil {
		t.Error("expected REDIS_URL error")
	}
	if _, err := Load(getenvFrom(map[string]string{"DATABASE_URL": "p", "REDIS_URL": "r"})); err == nil {
		t.Error("expected PROVIDER_SECRETS_KEY error")
	}
}

func TestLoadSessionDaysFloorsToOne(t *testing.T) {
	cfg, err := Load(getenvFrom(map[string]string{
		"DATABASE_URL":          "p",
		"REDIS_URL":             "r",
		"PROVIDER_SECRETS_KEY":  testSecretsKey,
		"AUTH_SESSION_TTL_DAYS": "0",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionDays != 1 {
		t.Errorf("SessionDays %d, want 1", cfg.SessionDays)
	}
}

func TestLoadRejectsInvalidDBSchema(t *testing.T) {
	for _, schema := range []string{"TradingHelper", "1abc", "bt schema", "bt-schema"} {
		_, err := Load(getenvFrom(map[string]string{
			"DATABASE_URL":         "p",
			"REDIS_URL":            "r",
			"PROVIDER_SECRETS_KEY": testSecretsKey,
			"DB_SCHEMA":            schema,
		}))
		if err == nil {
			t.Errorf("DB_SCHEMA %q should fail", schema)
		}
	}
	cfg, err := Load(getenvFrom(map[string]string{
		"DATABASE_URL":         "p",
		"REDIS_URL":            "r",
		"PROVIDER_SECRETS_KEY": testSecretsKey,
		"DB_SCHEMA":            "my_schema2",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DBSchema != "my_schema2" {
		t.Errorf("DBSchema %q, want my_schema2", cfg.DBSchema)
	}
}

func TestLoadCookieSecure(t *testing.T) {
	cfg, err := Load(getenvFrom(map[string]string{
		"DATABASE_URL":         "p",
		"REDIS_URL":            "r",
		"PROVIDER_SECRETS_KEY": testSecretsKey,
		"AUTH_COOKIE_SECURE":   "true",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.CookieSecure {
		t.Error("CookieSecure should be true")
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "p", "REDIS_URL": "r", "PROVIDER_SECRETS_KEY": testSecretsKey}
	for key, value := range map[string]string{
		"AUTH_STATE_TTL_SECONDS": "0",
		"AUTH_SESSION_TTL_DAYS":  "banana",
		"AUTH_COOKIE_SECURE":     "sometimes",
		"DB_SCHEMA":              "TradingHelper",
	} {
		values := map[string]string{}
		for k, v := range base {
			values[k] = v
		}
		values[key] = value
		if _, err := Load(getenvFrom(values)); err == nil {
			t.Errorf("%s=%s should fail", key, value)
		}
	}
}
