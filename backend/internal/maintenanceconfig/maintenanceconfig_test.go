package maintenanceconfig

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
	if cfg.DBSchema != "backtestthis" {
		t.Errorf("DBSchema %q", cfg.DBSchema)
	}
	if cfg.Lease != 120*time.Second {
		t.Errorf("Lease %v", cfg.Lease)
	}
	if cfg.Poll != 30*time.Second {
		t.Errorf("Poll %v", cfg.Poll)
	}
	if cfg.Batch != 4 {
		t.Errorf("Batch %d", cfg.Batch)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel %q", cfg.LogLevel)
	}
	if cfg.WorkerID != "" {
		t.Errorf("WorkerID %q, want empty so the executor generates one", cfg.WorkerID)
	}
	if cfg.Heartbeat != 0 || cfg.RunTimeout != 0 {
		t.Errorf("Heartbeat %v RunTimeout %v, want the zero fallbacks", cfg.Heartbeat, cfg.RunTimeout)
	}
	// Without the vault key the Finam job reports a configuration error and the
	// public exchanges keep loading, so the key is optional for the container.
	if cfg.SecretsKey != "" {
		t.Errorf("SecretsKey %q, want it optional", cfg.SecretsKey)
	}
}

func TestLoadReadsTheSecretsKey(t *testing.T) {
	cfg, err := Load(getenvFrom(map[string]string{
		"DATABASE_URL":         "postgres://x",
		"REDIS_URL":            "redis://y",
		"PROVIDER_SECRETS_KEY": "  MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=  ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SecretsKey != "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" {
		t.Errorf("SecretsKey %q, want the trimmed key", cfg.SecretsKey)
	}
}

func TestLoadRequiresDatabaseAndRedis(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"no database": {"REDIS_URL": "redis://y"},
		"no redis":    {"DATABASE_URL": "postgres://x"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(getenvFrom(values)); err == nil {
				t.Error("Load accepted the environment")
			}
		})
	}
}

func TestLoadTunables(t *testing.T) {
	cfg, err := Load(getenvFrom(map[string]string{
		"DATABASE_URL":                    "postgres://x",
		"REDIS_URL":                       "redis://y",
		"DB_SCHEMA":                       "other_schema",
		"MAINTENANCE_WORKER_ID":           "container-1",
		"MAINTENANCE_LEASE_SECONDS":       "60",
		"MAINTENANCE_HEARTBEAT_SECONDS":   "15",
		"MAINTENANCE_POLL_SECONDS":        "5",
		"MAINTENANCE_RECOVER_SECONDS":     "10",
		"MAINTENANCE_BATCH":               "2",
		"MAINTENANCE_RUN_TIMEOUT_SECONDS": "1800",
		"LOG_LEVEL":                       "debug",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DBSchema != "other_schema" || cfg.WorkerID != "container-1" {
		t.Errorf("schema %q worker %q", cfg.DBSchema, cfg.WorkerID)
	}
	if cfg.Lease != time.Minute || cfg.Heartbeat != 15*time.Second {
		t.Errorf("lease %v heartbeat %v", cfg.Lease, cfg.Heartbeat)
	}
	if cfg.Poll != 5*time.Second || cfg.Recover != 10*time.Second {
		t.Errorf("poll %v recover %v", cfg.Poll, cfg.Recover)
	}
	if cfg.Batch != 2 || cfg.RunTimeout != 30*time.Minute {
		t.Errorf("batch %d timeout %v", cfg.Batch, cfg.RunTimeout)
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel %q", cfg.LogLevel)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"bad schema":         {"DB_SCHEMA": "Backtest-This"},
		"zero lease":         {"MAINTENANCE_LEASE_SECONDS": "0"},
		"negative lease":     {"MAINTENANCE_LEASE_SECONDS": "-1"},
		"zero poll":          {"MAINTENANCE_POLL_SECONDS": "0"},
		"zero batch":         {"MAINTENANCE_BATCH": "0"},
		"unparsable poll":    {"MAINTENANCE_POLL_SECONDS": "soon"},
		"negative recover":   {"MAINTENANCE_RECOVER_SECONDS": "-5"},
		"negative heartbeat": {"MAINTENANCE_HEARTBEAT_SECONDS": "-1"},
		"negative timeout":   {"MAINTENANCE_RUN_TIMEOUT_SECONDS": "-1"},
	} {
		t.Run(name, func(t *testing.T) {
			base := map[string]string{"DATABASE_URL": "postgres://x", "REDIS_URL": "redis://y"}
			for key, value := range values {
				base[key] = value
			}
			if _, err := Load(getenvFrom(base)); err == nil {
				t.Errorf("Load accepted %v", values)
			}
		})
	}
}
