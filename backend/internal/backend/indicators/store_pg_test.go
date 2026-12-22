package indicators_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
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

func TestStoreUpsertFetchDeleteCustomIndicator(t *testing.T) {
	ctx := context.Background()
	_, pool := newPgScope(t)
	store := indicators.NewStore(pool)

	var ownerID, strangerID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (provider, provider_user_id, login, role, is_allowed)
		VALUES ('github', 'ind-owner', 'ind-owner', 'trader', true) RETURNING id`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (provider, provider_user_id, login, role, is_allowed)
		VALUES ('github', 'ind-stranger', 'ind-stranger', 'trader', true) RETURNING id`).Scan(&strangerID); err != nil {
		t.Fatal(err)
	}
	owner := auth.User{ID: ownerID, Login: "ind-owner", Role: "trader"}
	stranger := auth.User{ID: strangerID, Login: "ind-stranger", Role: "trader"}

	// Reject colliding system indicator code.
	if _, err := store.UpsertForUser(ctx, owner, indicators.UpsertInput{
		Code:   "sma",
		Source: "local M={} return M",
	}); err == nil {
		t.Fatal("expected error when colliding with system indicator code")
	}

	// Create custom segments indicator.
	v1, err := store.UpsertForUser(ctx, owner, indicators.UpsertInput{
		Code:       "custom_waves_test",
		Name:       "Тестовые волны",
		Source:     "local M={} return M",
		Scale:      "price",
		OutputType: "segments",
		MinBars:    60,
	})
	if err != nil {
		t.Fatalf("UpsertForUser create: %v", err)
	}
	if v1.Code != "custom_waves_test" || v1.OutputType != "segments" || v1.VersionHash == "" {
		t.Fatalf("unexpected v1: %+v", v1)
	}

	// Stranger cannot overwrite or read private indicator.
	if _, err := store.UpsertForUser(ctx, stranger, indicators.UpsertInput{
		Code:   "custom_waves_test",
		Source: "local M={x=1} return M",
	}); !errors.Is(err, indicators.ErrForbidden) {
		t.Fatalf("stranger Upsert err %v, want ErrForbidden", err)
	}
	if _, err := store.FetchVersion(ctx, auth.Actor{Kind: auth.KindSession, User: &stranger}, "custom_waves_test", ""); !errors.Is(err, indicators.ErrNotFound) {
		t.Fatalf("stranger FetchVersion err %v, want ErrNotFound", err)
	}

	// Owner updates indicator -> new version hash.
	pub := true
	v2, err := store.UpsertForUser(ctx, owner, indicators.UpsertInput{
		Code:       "custom_waves_test",
		Name:       "Тестовые волны v2",
		Source:     "local M={v=2} return M",
		Scale:      "price",
		OutputType: "segments",
		IsPublic:   &pub,
	})
	if err != nil {
		t.Fatalf("UpsertForUser update: %v", err)
	}
	if v2.VersionHash == v1.VersionHash || !v2.IsPublic {
		t.Fatalf("expected new public version, got %+v", v2)
	}

	// Now stranger can read public version.
	got, err := store.FetchVersion(ctx, auth.Actor{Kind: auth.KindSession, User: &stranger}, "custom_waves_test", "")
	if err != nil || got.VersionHash != v2.VersionHash {
		t.Fatalf("stranger FetchVersion public = %+v, %v", got, err)
	}

	// Owner deletes it.
	if err := store.Delete(ctx, owner, "custom_waves_test"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.FetchVersion(ctx, auth.Actor{Kind: auth.KindSession, User: &owner}, "custom_waves_test", ""); !errors.Is(err, indicators.ErrNotFound) {
		t.Fatalf("after Delete err %v, want ErrNotFound", err)
	}
}
