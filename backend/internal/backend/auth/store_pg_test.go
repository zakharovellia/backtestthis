package auth

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// newTestStore connects to TEST_DATABASE_URL with the backend's search_path
// and empties the auth tables. Without the variable the tests skip; apply
// sql/backend/001_auth.sql first so the backtestthis schema exists.
func newTestStore(t *testing.T) *PgStore {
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
	// CASCADE reaches the workspace tables that reference users.
	if _, err := pool.Exec(ctx,
		`TRUNCATE sessions, users, service_tokens CASCADE`); err != nil {
		t.Skipf("schema backtestthis is missing (apply 001_auth.sql): %v", err)
	}
	return NewPgStore(pool)
}

func TestUpsertUserConflictRefreshes(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	profile := OAuthProfile{ProviderUserID: "42", Login: "octocat", Name: ptr("Octo Cat"), AvatarURL: ptr("https://example.com/a.png")}

	first, err := store.UpsertUser(ctx, "github", profile)
	if err != nil {
		t.Fatal(err)
	}
	if !first.IsAllowed || first.Role != "trader" {
		t.Errorf("new user %+v, want allowed trader", first)
	}
	if first.LastLoginAt == nil {
		t.Error("last_login_at missing on insert")
	}

	profile.Login = "renamed"
	second, err := store.UpsertUser(ctx, "github", profile)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID {
		t.Errorf("upsert created a second user %s, want %s", second.ID, first.ID)
	}
	if second.Login != "renamed" {
		t.Errorf("login %q, want renamed", second.Login)
	}
	if second.LastLoginAt == nil || !second.LastLoginAt.After(*first.LastLoginAt) {
		t.Error("upsert did not refresh last_login_at")
	}

	if _, err := store.pool.Exec(ctx, `UPDATE users SET is_allowed = false WHERE id = $1`, first.ID); err != nil {
		t.Fatal(err)
	}
	third, err := store.UpsertUser(ctx, "github", profile)
	if err != nil {
		t.Fatal(err)
	}
	if third.IsAllowed {
		t.Error("upsert re-allowed a blocked user")
	}

	users, err := store.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 {
		t.Fatalf("users %d, want 1", len(users))
	}
}

func TestSessionUserExpiryAndRevoke(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	user, err := store.UpsertUser(ctx, "github", OAuthProfile{ProviderUserID: "42", Login: "octocat"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateUserRole(ctx, user.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	// Upsert resets nothing about the role; re-read to confirm.
	updated, err := store.GetUser(ctx, user.ID)
	if err != nil || updated.Role != "admin" {
		t.Fatalf("role %q err %v", updated.Role, err)
	}

	now := time.Now().UTC()
	live := Session{ID: uuid.New(), UserID: updated.ID, TokenHash: "hash-live", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := store.CreateSession(ctx, live); err != nil {
		t.Fatal(err)
	}
	expired := Session{ID: uuid.New(), UserID: updated.ID, TokenHash: "hash-expired", CreatedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(-time.Hour)}
	if err := store.CreateSession(ctx, expired); err != nil {
		t.Fatal(err)
	}

	if _, _, err := store.SessionUser(ctx, "hash-expired"); err != ErrNotFound {
		t.Errorf("expired session err %v, want ErrNotFound", err)
	}
	sess, got, err := store.SessionUser(ctx, "hash-live")
	if err != nil {
		t.Fatal(err)
	}
	if sess.ID != live.ID || got.ID != updated.ID || got.Role != "admin" {
		t.Errorf("join returned session %+v user %+v", sess, got)
	}

	if err := store.RevokeSession(ctx, "hash-live"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SessionUser(ctx, "hash-live"); err != ErrNotFound {
		t.Errorf("revoked session err %v, want ErrNotFound", err)
	}
	if err := store.RevokeSession(ctx, "hash-live"); err != nil {
		t.Errorf("second revoke err %v, want nil", err)
	}
	if err := store.RevokeSession(ctx, "hash-absent"); err != nil {
		t.Errorf("absent revoke err %v, want nil", err)
	}
}

func TestListUsersSorts(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	later, err := store.UpsertUser(ctx, "github", OAuthProfile{ProviderUserID: "2", Login: "later"})
	if err != nil {
		t.Fatal(err)
	}
	early, err := store.UpsertUser(ctx, "github", OAuthProfile{ProviderUserID: "1", Login: "early"})
	if err != nil {
		t.Fatal(err)
	}
	// Same created_at second is not guaranteed; force distinct keys.
	if _, err := store.pool.Exec(ctx,
		`UPDATE backtestthis.users SET created_at = $2 WHERE id = $1`, early.ID, later.CreatedAt.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}

	users, err := store.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[0].ID != early.ID || users[1].ID != later.ID {
		t.Errorf("order %v, want early then later", users)
	}
}

func TestServiceTokenByHash(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	if _, err := store.ServiceTokenByHash(ctx, "hash"); err != ErrNotFound {
		t.Errorf("absent token err %v, want ErrNotFound", err)
	}
}

func ptr(s string) *string {
	return &s
}
