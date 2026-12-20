package indicators_test

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicators"
)

// newPgScope connects to TEST_DATABASE_URL with the backend's search_path
// and empties the indicator tables. Without the variable the test skips;
// apply sql/backend/*.sql first.
func newPgScope(t *testing.T) (*indicators.PgScope, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	poolConfig, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Skipf("cannot parse TEST_DATABASE_URL: %v", err)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = "backtestthis"
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Skipf("cannot connect to TEST_DATABASE_URL: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `TRUNCATE indicators, users CASCADE`); err != nil {
		t.Skipf("indicator tables are missing (apply sql/backend/*.sql): %v", err)
	}
	return indicators.NewPgScope(pool), pool
}

func TestPgScopeVisibleIndicators(t *testing.T) {
	ctx := context.Background()
	scope, pool := newPgScope(t)
	var owner, stranger uuid.UUID
	for _, row := range []struct {
		login  string
		target *uuid.UUID
	}{{"pg-indicator-owner", &owner}, {"pg-indicator-stranger", &stranger}} {
		if err := pool.QueryRow(ctx,
			`INSERT INTO users (provider, provider_user_id, login, role, is_allowed)
			VALUES ('github', $1, $1, 'researcher', true) RETURNING id`, row.login).Scan(row.target); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		code   string
		owner  uuid.UUID
		public bool
	}{
		{"public_band", owner, true},
		{"mine_only", owner, false},
		{"stranger_secret", stranger, false},
	} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO indicators (code, name, owner_user_id, is_public) VALUES ($1, $1, $2, $3)`,
			row.code, row.owner, row.public); err != nil {
			t.Fatal(err)
		}
	}

	visible, err := scope.VisibleIndicators(ctx, &owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"public_band", "mine_only"} {
		if !visible[code] {
			t.Fatalf("owner cannot see %s: %v", code, visible)
		}
	}
	if visible["stranger_secret"] {
		t.Fatalf("owner sees another user's private indicator: %v", visible)
	}

	visible, err = scope.VisibleIndicators(ctx, &stranger)
	if err != nil {
		t.Fatal(err)
	}
	if !visible["public_band"] || !visible["stranger_secret"] || visible["mine_only"] {
		t.Fatalf("stranger visibility wrong: %v", visible)
	}

	visible, err = scope.VisibleIndicators(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 1 || !visible["public_band"] {
		t.Fatalf("anonymous visibility %v, want only the public indicator", visible)
	}
}
