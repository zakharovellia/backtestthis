package pg

import (
	"testing"
)

func TestParsePoolConfigRaisesDefaultMaxConnsToFloor(t *testing.T) {
	config, err := parsePoolConfig("postgres://user:pass@localhost:5432/backtestthis?sslmode=disable", "backtestthis")
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxConns < minPoolConns {
		t.Errorf("MaxConns %d, want at least the %d floor", config.MaxConns, minPoolConns)
	}
	if got := config.ConnConfig.RuntimeParams["search_path"]; got != "backtestthis" {
		t.Errorf("search_path %q, want the requested schema", got)
	}
}

func TestParsePoolConfigHonoursExplicitMaxConns(t *testing.T) {
	for name, url := range map[string]string{
		"url query":   "postgres://user:pass@localhost:5432/backtestthis?pool_max_conns=5",
		"keyword dsn": "host=localhost user=postgres dbname=backtestthis pool_max_conns=5",
	} {
		t.Run(name, func(t *testing.T) {
			config, err := parsePoolConfig(url, "backtestthis")
			if err != nil {
				t.Fatal(err)
			}
			if config.MaxConns != 5 {
				t.Errorf("MaxConns %d, want the explicit 5", config.MaxConns)
			}
		})
	}
}

func TestParsePoolConfigIgnoresParamSubstringInPassword(t *testing.T) {
	for name, url := range map[string]string{
		"url password": "postgres://user:my_pool_max_conns_secret@localhost:5432/backtestthis",
		"dsn password": "host=localhost user=postgres password=pool_max_conns dbname=backtestthis",
	} {
		t.Run(name, func(t *testing.T) {
			config, err := parsePoolConfig(url, "backtestthis")
			if err != nil {
				t.Fatal(err)
			}
			if config.MaxConns < minPoolConns {
				t.Errorf("MaxConns %d, want floor %d preserved", config.MaxConns, minPoolConns)
			}
		})
	}
}
