package config

import (
	"testing"
	"time"
)

func getenvFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(getenvFrom(map[string]string{
		"DATABASE_URL": "postgres://x",
		"REDIS_URL":    "redis://y",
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

func TestLoadRequiredValues(t *testing.T) {
	if _, err := Load(getenvFrom(nil)); err == nil {
		t.Error("expected DATABASE_URL error")
	}
	if _, err := Load(getenvFrom(map[string]string{"DATABASE_URL": "p"})); err == nil {
		t.Error("expected REDIS_URL error")
	}
}

func TestLoadSessionDaysFloorsToOne(t *testing.T) {
	cfg, err := Load(getenvFrom(map[string]string{
		"DATABASE_URL":          "p",
		"REDIS_URL":             "r",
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
			"DATABASE_URL": "p",
			"REDIS_URL":    "r",
			"DB_SCHEMA":    schema,
		}))
		if err == nil {
			t.Errorf("DB_SCHEMA %q should fail", schema)
		}
	}
	cfg, err := Load(getenvFrom(map[string]string{
		"DATABASE_URL": "p",
		"REDIS_URL":    "r",
		"DB_SCHEMA":    "my_schema2",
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
		"DATABASE_URL":       "p",
		"REDIS_URL":          "r",
		"AUTH_COOKIE_SECURE": "true",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.CookieSecure {
		t.Error("CookieSecure should be true")
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "p", "REDIS_URL": "r"}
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
