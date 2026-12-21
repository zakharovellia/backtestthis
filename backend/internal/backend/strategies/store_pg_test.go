package strategies_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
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
		`INSERT INTO strategy_versions (version_hash, strategy_id, source, indicators_manifest)
		VALUES ($1, $2, 'local M={} return M', $3)`,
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

func TestCreateAndActivateStrategyVersion(t *testing.T) {
	ctx := context.Background()
	svc, pool := newPgService(t)
	owner := pgUser(ctx, t, pool, "ver-owner", "researcher")
	stranger := pgUser(ctx, t, pool, "ver-stranger", "researcher")
	stratID, hash1 := seedStrategy(ctx, t, pool, owner.ID, "Waves", false)

	// Stranger cannot add or activate versions.
	if _, err := svc.CreateVersion(ctx, sessionActor(stranger), strategies.CreateStrategyVersionInput{
		StrategyID: stratID,
		Source:     "local M={} -- hacked\nreturn M",
	}); !errors.Is(err, strategies.ErrNotFound) {
		t.Fatalf("stranger CreateVersion err %v, want ErrNotFound", err)
	}

	// Owner creates a second version; indicators manifest is inherited when omitted.
	newDesc := "Updated description"
	v2, err := svc.CreateVersion(ctx, sessionActor(owner), strategies.CreateStrategyVersionInput{
		StrategyID:  stratID,
		Source:      "local M={}\nfunction M.on_bar() end\nreturn M",
		Description: &newDesc,
	})
	if err != nil {
		t.Fatalf("CreateVersion: %v", err)
	}
	if v2.VersionHash == hash1 || !v2.IsActive {
		t.Fatalf("unexpected v2: %+v (old %s)", v2, hash1)
	}
	if len(v2.Indicators) != 1 || v2.Indicators[0].Alias != "fast" {
		t.Fatalf("expected inherited indicators, got %+v", v2.Indicators)
	}

	// Versions list returns both with v2 active.
	versions, err := svc.Versions(ctx, sessionActor(owner), stratID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("Versions = %+v, %v", versions, err)
	}

	// Owner can switch active version back to hash1.
	if _, err := svc.ActivateVersion(ctx, sessionActor(stranger), strategies.ActivateStrategyVersionInput{
		StrategyID: stratID, VersionHash: hash1,
	}); !errors.Is(err, strategies.ErrNotFound) {
		t.Fatalf("stranger ActivateVersion err %v, want ErrNotFound", err)
	}
	activated, err := svc.ActivateVersion(ctx, sessionActor(owner), strategies.ActivateStrategyVersionInput{
		StrategyID: stratID, VersionHash: hash1,
	})
	if err != nil {
		t.Fatalf("ActivateVersion: %v", err)
	}
	if activated.ActiveVersionHash == nil || *activated.ActiveVersionHash != hash1 {
		t.Fatalf("active version = %v, want %s", activated.ActiveVersionHash, hash1)
	}
	if activated.Description != newDesc {
		t.Fatalf("description = %q, want %q", activated.Description, newDesc)
	}
}

func TestGenerateRevisionCreatesNewVersion(t *testing.T) {
	ctx := context.Background()
	_, pool := newPgService(t)
	owner := pgUser(ctx, t, pool, "rev-owner", "researcher")
	stranger := pgUser(ctx, t, pool, "rev-stranger", "researcher")
	stratID, hash1 := seedStrategy(ctx, t, pool, owner.ID, "Krechetov", false)

	var mu sync.Mutex
	var postedBody string
	taskState := "running"
	newSource := "local M={}\nM.meta={name='Krechetov v2'}\nfunction M.on_bar(s,b,c) end\nreturn M"

	fake418 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPost && r.URL.Path == "/api/tasks" {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			postedBody, _ = payload["body"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"key": "T-42", "state": "queued", "attempts": 1})
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/tasks/T-42" {
			report := ""
			if taskState == "merged" {
				draft, _ := json.Marshal(map[string]any{
					"name":        "Krechetov",
					"description": "Revised",
					"source":      newSource,
					"warmup_bars": 80,
				})
				report = "Готово.\n```json\n" + string(draft) + "\n```"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"key": "T-42", "state": taskState, "attempts": 1, "last_report": report,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer fake418.Close()

	svc := strategies.NewService(pool, strategies.Code418Config{
		URL:   fake418.URL,
		Token: "test-token",
		Repo:  "backtestthis",
	})
	sidStr := stratID.String()

	// Stranger cannot revise someone else's strategy.
	if _, err := svc.Generate(ctx, sessionActor(stranger), strategies.GenerateInput{
		Prompt:     "Добавь фильтр тренда по EMA 200",
		StrategyID: &sidStr,
	}); !errors.Is(err, strategies.ErrNotFound) {
		t.Fatalf("stranger Generate revision err %v, want ErrNotFound", err)
	}

	// Owner starts revision.
	started, err := svc.Generate(ctx, sessionActor(owner), strategies.GenerateInput{
		Prompt:     "Добавь фильтр тренда по EMA 200",
		StrategyID: &sidStr,
	})
	if err != nil {
		t.Fatalf("Generate revision: %v", err)
	}
	taskID := started["task_id"].(uuid.UUID)

	mu.Lock()
	bodyCopy := postedBody
	mu.Unlock()
	if !strings.Contains(bodyCopy, "local M={} return M") || !strings.Contains(bodyCopy, "Добавь фильтр тренда по EMA 200") {
		t.Fatalf("code418 body missing base source or user prompt: %s", bodyCopy)
	}

	// While running, List marks the strategy as implementing.
	list, err := svc.List(ctx, sessionActor(owner))
	if err != nil || len(list) != 1 {
		t.Fatalf("List while running = %+v, %v", list, err)
	}
	if list[0].GenerationStatus == nil || *list[0].GenerationStatus != "implementing" {
		t.Fatalf("expected implementing status on strategy, got %+v", list[0].GenerationStatus)
	}

	// Complete task in code418 -> FetchGeneration imports a NEW version on stratID.
	mu.Lock()
	taskState = "merged"
	mu.Unlock()

	gen, err := svc.FetchGeneration(ctx, sessionActor(owner), taskID)
	if err != nil {
		t.Fatalf("FetchGeneration: %v", err)
	}
	if gen.Status != "done" {
		t.Fatalf("generation status = %s, want done (err=%s)", gen.Status, string(gen.Error))
	}
	var draft map[string]any
	if err := json.Unmarshal(gen.Draft, &draft); err != nil {
		t.Fatalf("unmarshal draft: %v", err)
	}
	newHash, _ := draft["version_hash"].(string)
	if newHash == "" || newHash == hash1 {
		t.Fatalf("expected new version_hash != %s, got %q", hash1, newHash)
	}

	versions, err := svc.Versions(ctx, sessionActor(owner), stratID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("expected 2 versions after revision, got %+v (%v)", versions, err)
	}
	vNew, err := svc.Version(ctx, sessionActor(owner), newHash)
	if err != nil || !vNew.IsActive || vNew.Source == nil || *vNew.Source != newSource || vNew.WarmupBars != 80 {
		t.Fatalf("unexpected imported version: %+v (%v)", vNew, err)
	}
}
