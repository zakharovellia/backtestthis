package config

import (
	"log/slog"
	"os"
	"testing"
	"time"
)

var envNames = []string{
	"DB_HOST", "DB_PORT", "DB_USER", "DB_PASSWORD", "DB_DATABASE", "DB_SCHEMA",
	"REDIS_HOST", "REDIS_PORT", "REDIS_PASSWORD", "REDIS_DB",
	"PROVIDER_SECRETS_KEY", "STREAMER_LISTEN_ADDR", "LOG_LEVEL",
	"STREAMER_POLL_SECONDS", "STREAMER_WATCH_TTL_SECONDS", "STREAMER_GAP_LOOKBACK_SECONDS",
}

func clearEnv(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		value, ok := os.LookupEnv(name)
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if ok {
				_ = os.Setenv(name, value)
			} else {
				_ = os.Unsetenv(name)
			}
		})
	}
}

func TestFromEnvDefaults(t *testing.T) {
	clearEnv(t, envNames...)
	t.Setenv("PROVIDER_SECRETS_KEY", "secret")

	cfg, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	wantDB := DB{Host: "localhost", Port: 5432, User: "worker", Password: "", Database: "mydatabase", Schema: "backtestthis"}
	if cfg.DB != wantDB {
		t.Fatalf("DB: %+v", cfg.DB)
	}
	wantRedis := Redis{Host: "localhost", Port: 6379, Password: "", DB: 0}
	if cfg.Redis != wantRedis {
		t.Fatalf("Redis: %+v", cfg.Redis)
	}
	if cfg.SecretsKey != "secret" || cfg.ListenAddr != "0.0.0.0:8090" || cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("ключ/адрес/лог: %q %q %v", cfg.SecretsKey, cfg.ListenAddr, cfg.LogLevel)
	}
	if cfg.Poll != 2*time.Second || cfg.WatchTTL != 90*time.Second || cfg.GapLookback != 24*time.Hour {
		t.Fatalf("таймауты: %s %s %s", cfg.Poll, cfg.WatchTTL, cfg.GapLookback)
	}
}

func TestFromEnvCustomValues(t *testing.T) {
	clearEnv(t, envNames...)
	t.Setenv("DB_HOST", "  db.internal  ")
	t.Setenv("DB_PORT", "6432")
	t.Setenv("DB_USER", " read er ")
	t.Setenv("DB_PASSWORD", " p@ss word ")
	t.Setenv("DB_DATABASE", " trades ")
	t.Setenv("DB_SCHEMA", "  analytics  ")
	t.Setenv("REDIS_HOST", " redis.internal ")
	t.Setenv("REDIS_PORT", "6380")
	t.Setenv("REDIS_PASSWORD", " red!s ")
	t.Setenv("REDIS_DB", "3")
	t.Setenv("PROVIDER_SECRETS_KEY", "  key  ")
	t.Setenv("STREAMER_LISTEN_ADDR", " 127.0.0.1:9090 ")
	t.Setenv("LOG_LEVEL", " DEBUG ")
	t.Setenv("STREAMER_POLL_SECONDS", "5")
	t.Setenv("STREAMER_WATCH_TTL_SECONDS", "120")
	t.Setenv("STREAMER_GAP_LOOKBACK_SECONDS", "3600")

	cfg, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DB.Host != "db.internal" || cfg.DB.Schema != "analytics" || cfg.Redis.Host != "redis.internal" {
		t.Fatalf("хост/схема обрезаны неверно: %+v %+v", cfg.DB, cfg.Redis)
	}
	if cfg.DB.User != " read er " || cfg.DB.Password != " p@ss word " || cfg.DB.Database != " trades " {
		t.Fatalf("имя/пароль/база изменены: %+v", cfg.DB)
	}
	if cfg.Redis.Password != " red!s " {
		t.Fatalf("пароль Redis изменён: %q", cfg.Redis.Password)
	}
	if cfg.SecretsKey != "key" || cfg.ListenAddr != "127.0.0.1:9090" || cfg.LogLevel != slog.LevelDebug {
		t.Fatalf("ключ/адрес/лог: %q %q %v", cfg.SecretsKey, cfg.ListenAddr, cfg.LogLevel)
	}
	if cfg.DB.Port != 6432 || cfg.Redis.Port != 6380 || cfg.Redis.DB != 3 {
		t.Fatalf("порты/база: %+v %+v", cfg.DB, cfg.Redis)
	}
	if cfg.Poll != 5*time.Second || cfg.WatchTTL != 120*time.Second || cfg.GapLookback != time.Hour {
		t.Fatalf("таймауты: %s %s %s", cfg.Poll, cfg.WatchTTL, cfg.GapLookback)
	}
}

func TestDSN(t *testing.T) {
	db := DB{Host: "db.internal", Port: 5432, User: "worker", Password: "p@ss word:/?", Database: "mydatabase"}
	want := "postgres://worker:p%40ss%20word%3A%2F%3F@db.internal:5432/mydatabase"
	if got := db.DSN(); got != want {
		t.Fatalf("DSN:\n%s\nожидалось:\n%s", got, want)
	}
}

func TestAddr(t *testing.T) {
	redis := Redis{Host: "redis.internal", Port: 6380}
	if got := redis.Addr(); got != "redis.internal:6380" {
		t.Fatalf("Addr: %s", got)
	}
}

func TestFromEnvSecretsKey(t *testing.T) {
	t.Run("не задан", func(t *testing.T) {
		clearEnv(t, envNames...)
		if _, err := FromEnv(); err == nil {
			t.Fatal("ожидалась ошибка без PROVIDER_SECRETS_KEY")
		}
	})
	t.Run("пустой", func(t *testing.T) {
		clearEnv(t, envNames...)
		t.Setenv("PROVIDER_SECRETS_KEY", "   ")
		if _, err := FromEnv(); err == nil {
			t.Fatal("ожидалась ошибка с пустым PROVIDER_SECRETS_KEY")
		}
	})
}

func TestFromEnvInvalidPort(t *testing.T) {
	cases := []struct{ name, key, value string }{
		{"DB_PORT ноль", "DB_PORT", "0"},
		{"DB_PORT больше 65535", "DB_PORT", "70000"},
		{"DB_PORT не число", "DB_PORT", "abc"},
		{"REDIS_PORT ноль", "REDIS_PORT", "0"},
		{"REDIS_PORT больше 65535", "REDIS_PORT", "70000"},
		{"REDIS_PORT не число", "REDIS_PORT", "abc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t, envNames...)
			t.Setenv("PROVIDER_SECRETS_KEY", "k")
			t.Setenv(tc.key, tc.value)
			if _, err := FromEnv(); err == nil {
				t.Fatalf("%s=%q: ожидалась ошибка", tc.key, tc.value)
			}
		})
	}
}

func TestFromEnvNegativeRedisDB(t *testing.T) {
	clearEnv(t, envNames...)
	t.Setenv("PROVIDER_SECRETS_KEY", "k")
	t.Setenv("REDIS_DB", "-1")
	if _, err := FromEnv(); err == nil {
		t.Fatal("REDIS_DB=-1: ожидалась ошибка")
	}
}

func TestFromEnvNonPositiveSeconds(t *testing.T) {
	cases := []struct{ name, key, value string }{
		{"POLL ноль", "STREAMER_POLL_SECONDS", "0"},
		{"POLL отрицательный", "STREAMER_POLL_SECONDS", "-1"},
		{"WATCH_TTL ноль", "STREAMER_WATCH_TTL_SECONDS", "0"},
		{"WATCH_TTL отрицательный", "STREAMER_WATCH_TTL_SECONDS", "-5"},
		{"GAP_LOOKBACK ноль", "STREAMER_GAP_LOOKBACK_SECONDS", "0"},
		{"GAP_LOOKBACK отрицательный", "STREAMER_GAP_LOOKBACK_SECONDS", "-60"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t, envNames...)
			t.Setenv("PROVIDER_SECRETS_KEY", "k")
			t.Setenv(tc.key, tc.value)
			if _, err := FromEnv(); err == nil {
				t.Fatalf("%s=%q: ожидалась ошибка", tc.key, tc.value)
			}
		})
	}
}

func TestFromEnvInvalidListenAddr(t *testing.T) {
	cases := []struct{ name, value string }{
		{"пустой", ""},
		{"без порта", "127.0.0.1"},
		{"лишние двоеточия", "a:b:c"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t, envNames...)
			t.Setenv("PROVIDER_SECRETS_KEY", "k")
			t.Setenv("STREAMER_LISTEN_ADDR", tc.value)
			if _, err := FromEnv(); err == nil {
				t.Fatalf("STREAMER_LISTEN_ADDR=%q: ожидалась ошибка", tc.value)
			}
		})
	}
}

func TestFromEnvInvalidSchema(t *testing.T) {
	cases := []struct{ name, value string }{
		{"пустая", ""},
		{"пробелы", "   "},
		{"ведущая цифра", "1schema"},
		{"дефис", "back-testthis"},
		{"инъекция", "public; DROP TABLE users"},
		{"кавычка", `pub"lic`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t, envNames...)
			t.Setenv("PROVIDER_SECRETS_KEY", "k")
			t.Setenv("DB_SCHEMA", tc.value)
			if _, err := FromEnv(); err == nil {
				t.Fatalf("DB_SCHEMA=%q: ожидалась ошибка", tc.value)
			}
		})
	}
}

func TestSchemaIdent(t *testing.T) {
	clearEnv(t, "DB_SCHEMA")
	for _, value := range []string{"backtestthis", "_private", "Schema1", "a_b_c"} {
		got, err := schemaIdent("DB_SCHEMA", value)
		if err != nil || got != value {
			t.Fatalf("schemaIdent(%q) = %q, %v", value, got, err)
		}
	}
	for _, value := range []string{"", "1schema", "back-testthis", "public; DROP", "a b", "схема"} {
		if _, err := schemaIdent("DB_SCHEMA", value); err == nil {
			t.Fatalf("schemaIdent(%q): ожидалась ошибка", value)
		}
	}
}

func TestFromEnvInvalidLogLevel(t *testing.T) {
	for _, value := range []string{"", "trace", "verbose"} {
		t.Run(value, func(t *testing.T) {
			clearEnv(t, envNames...)
			t.Setenv("PROVIDER_SECRETS_KEY", "k")
			t.Setenv("LOG_LEVEL", value)
			if _, err := FromEnv(); err == nil {
				t.Fatalf("LOG_LEVEL=%q: ожидалась ошибка", value)
			}
		})
	}
}
