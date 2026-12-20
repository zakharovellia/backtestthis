package strategies_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/strategies"
)

// newPgService connects to TEST_DATABASE_URL with the backend's
// search_path and empties the strategy tables. Without the variable the
// tests skip; apply sql/backend/*.sql first.
func newPgService(t *testing.T) (*strategies.Service, *pgxpool.Pool) {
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
	if _, err := pool.Exec(ctx, `TRUNCATE strategies, users CASCADE`); err != nil {
		t.Skipf("strategy tables are missing (apply sql/backend/*.sql): %v", err)
	}
	return strategies.NewService(pool, strategies.Code418Config{}), pool
}

func pgUser(ctx context.Context, t *testing.T, pool *pgxpool.Pool, login, role string) auth.User {
	t.Helper()
	user := auth.User{Login: login, Role: role}
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (provider, provider_user_id, login, role, is_allowed)
		VALUES ('github', $1, $2, $3, true) RETURNING id`, login, login, role).Scan(&user.ID); err != nil {
		t.Fatal(err)
	}
	return user
}

// seedStrategy inserts one strategy with a single version and returns
// its version hash.
func seedStrategy(ctx context.Context, t *testing.T, pool *pgxpool.Pool, owner uuid.UUID, name string, isPublic bool) (uuid.UUID, string) {
	t.Helper()
	id := uuid.New()
	hash := uuid.NewString()
	if _, err := pool.Exec(ctx,
		`INSERT INTO strategies (id, name, owner_user_id, is_public) VALUES ($1, $2, $3, $4)`,
		id, name, owner, isPublic); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO strategy_versions (version_hash, strategy_id, source, timeframes, indicators_manifest)
		VALUES ($1, $2, 'local M={} return M', ARRAY['H1'], $3)`,
		hash, id, `[{"alias":"fast","indicator":"sma","indicator_kind":"system","name":"sma","params":{},"params_schema":[],"ordinal":1}]`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE strategies SET active_version_hash = $2 WHERE id = $1`, id, hash); err != nil {
		t.Fatal(err)
	}
	return id, hash
}

func sessionActor(user auth.User) auth.Actor {
	return auth.Actor{Kind: auth.KindSession, User: &user}
}

func TestStrategyReadAccess(t *testing.T) {
	ctx := context.Background()
	svc, pool := newPgService(t)
	owner := pgUser(ctx, t, pool, "pg-strategy-owner", "researcher")
	stranger := pgUser(ctx, t, pool, "pg-strategy-stranger", "researcher")
	privateID, privateHash := seedStrategy(ctx, t, pool, owner.ID, "Private", false)
	publicID, publicHash := seedStrategy(ctx, t, pool, owner.ID, "Public", true)

	t.Run("versions of a foreign private strategy are hidden", func(t *testing.T) {
		if _, err := svc.Versions(ctx, sessionActor(stranger), privateID); !errors.Is(err, strategies.ErrNotFound) {
			t.Fatalf("foreign Versions err %v, want ErrNotFound", err)
		}
		list, err := svc.Versions(ctx, sessionActor(owner), privateID)
		if err != nil || len(list) != 1 || list[0].VersionHash != privateHash {
			t.Fatalf("owner Versions %+v, %v", list, err)
		}
		list, err = svc.Versions(ctx, sessionActor(stranger), publicID)
		if err != nil || len(list) != 1 || list[0].VersionHash != publicHash {
			t.Fatalf("public Versions %+v, %v", list, err)
		}
	})

	t.Run("version source of a foreign private strategy is hidden", func(t *testing.T) {
		if _, err := svc.Version(ctx, sessionActor(stranger), privateHash); !errors.Is(err, strategies.ErrNotFound) {
			t.Fatalf("foreign Version err %v, want ErrNotFound", err)
		}
		view, err := svc.Version(ctx, sessionActor(owner), privateHash)
		if err != nil || view.VersionHash != privateHash {
			t.Fatalf("owner Version %+v, %v", view, err)
		}
		if view, err = svc.Version(ctx, sessionActor(stranger), publicHash); err != nil || view.VersionHash != publicHash {
			t.Fatalf("public Version %+v, %v", view, err)
		}
	})

	t.Run("indicators of a foreign private strategy are hidden", func(t *testing.T) {
		if _, err := svc.Indicators(ctx, sessionActor(stranger), privateHash); !errors.Is(err, strategies.ErrNotFound) {
			t.Fatalf("foreign Indicators err %v, want ErrNotFound", err)
		}
		list, err := svc.Indicators(ctx, sessionActor(owner), privateHash)
		if err != nil || len(list) != 1 || list[0].Alias != "fast" {
			t.Fatalf("owner Indicators %+v, %v", list, err)
		}
		if list, err = svc.Indicators(ctx, sessionActor(stranger), publicHash); err != nil || len(list) != 1 {
			t.Fatalf("public Indicators %+v, %v", list, err)
		}
	})

	t.Run("an admin reads any strategy", func(t *testing.T) {
		admin := pgUser(ctx, t, pool, "pg-strategy-admin", "admin")
		if view, err := svc.Version(ctx, sessionActor(admin), privateHash); err != nil || view.VersionHash != privateHash {
			t.Fatalf("admin Version %+v, %v", view, err)
		}
		if list, err := svc.Versions(ctx, sessionActor(admin), privateID); err != nil || len(list) != 1 {
			t.Fatalf("admin Versions %+v, %v", list, err)
		}
	})

	t.Run("a missing strategy stays not found", func(t *testing.T) {
		if _, err := svc.Versions(ctx, sessionActor(owner), uuid.New()); !errors.Is(err, strategies.ErrNotFound) {
			t.Fatalf("unknown Versions err %v, want ErrNotFound", err)
		}
		if _, err := svc.Version(ctx, sessionActor(owner), "deadbeef"); !errors.Is(err, strategies.ErrNotFound) {
			t.Fatalf("unknown Version err %v, want ErrNotFound", err)
		}
	})

	t.Run("the handlers answer 404 for a foreign private strategy", func(t *testing.T) {
		handlers := &strategies.Handlers{Svc: svc}
		get := func(user auth.User, target string, handler http.HandlerFunc) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req = req.WithContext(auth.WithActor(req.Context(), sessionActor(user)))
			rec := httptest.NewRecorder()
			handler(rec, req)
			return rec
		}
		privateCases := []struct {
			name    string
			target  string
			handler http.HandlerFunc
		}{
			{"versions", "/api/FetchStrategyVersions?strategy_id=" + privateID.String(), handlers.FetchVersions},
			{"version", "/api/FetchStrategyVersion?version_hash=" + privateHash, handlers.FetchVersion},
			{"indicators", "/api/FetchStrategyIndicators?version_hash=" + privateHash, handlers.FetchIndicators},
		}
		for _, tc := range privateCases {
			if rec := get(owner, tc.target, tc.handler); rec.Code != http.StatusOK {
				t.Fatalf("owner %s %d, want 200: %s", tc.name, rec.Code, rec.Body.String())
			}
			if rec := get(stranger, tc.target, tc.handler); rec.Code != http.StatusNotFound {
				t.Fatalf("stranger %s %d, want 404: %s", tc.name, rec.Code, rec.Body.String())
			}
		}
		publicCases := []struct {
			name    string
			target  string
			handler http.HandlerFunc
		}{
			{"versions", "/api/FetchStrategyVersions?strategy_id=" + publicID.String(), handlers.FetchVersions},
			{"version", "/api/FetchStrategyVersion?version_hash=" + publicHash, handlers.FetchVersion},
			{"indicators", "/api/FetchStrategyIndicators?version_hash=" + publicHash, handlers.FetchIndicators},
		}
		for _, tc := range publicCases {
			if rec := get(stranger, tc.target, tc.handler); rec.Code != http.StatusOK {
				t.Fatalf("stranger %s of a public strategy %d, want 200: %s", tc.name, rec.Code, rec.Body.String())
			}
		}
	})
}
