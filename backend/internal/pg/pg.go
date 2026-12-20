// Package pg builds the PostgreSQL connection pool.
package pg

import (
	"context"
	"fmt"
	neturl "net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// minPoolConns is the pool floor. pgxpool defaults to max(4, NumCPU), which
// is four connections on a small VM, while three parallel maintenance runs
// overlap claim, heartbeat, and progress writes.
const minPoolConns int32 = 12

// New opens a pgxpool for url with every connection pinned to schema via
// search_path, and verifies the pool with a ping.
func New(ctx context.Context, url, schema string) (*pgxpool.Pool, error) {
	poolConfig, err := parsePoolConfig(url, schema)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	return pool, nil
}

// parsePoolConfig turns a connection string into a pool config with the
// search_path pinned to schema and the connection floor applied. It touches
// no network, so tests can exercise the defaults.
func parsePoolConfig(url, schema string) (*pgxpool.Config, error) {
	poolConfig, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	if !hasMaxConnsParam(url) && poolConfig.MaxConns < minPoolConns {
		poolConfig.MaxConns = minPoolConns
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = schema
	return poolConfig, nil
}

// hasMaxConnsParam reports whether the connection string pins
// pool_max_conns, in a URL query or a keyword/value DSN.
func hasMaxConnsParam(raw string) bool {
	if parsed, err := neturl.Parse(raw); err == nil && (parsed.Scheme == "postgres" || parsed.Scheme == "postgresql") {
		return parsed.Query().Has("pool_max_conns")
	}
	// A keyword/value DSN (host=... pool_max_conns=5) has no URL scheme.
	for _, field := range strings.Fields(raw) {
		key, _, ok := strings.Cut(field, "=")
		if ok && key == "pool_max_conns" {
			return true
		}
	}
	return false
}
