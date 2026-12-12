package templates_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/templates"
)

// newPgStore connects to TEST_DATABASE_URL with the backend's search_path
// and empties the templates table. Without the variable the tests skip;
// apply sql/backend/003_workspace.sql first so the backtestthis schema
// has the workspace tables.
func newPgStore(t *testing.T) (*templates.PgStore, *pgxpool.Pool) {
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
	if _, err := pool.Exec(ctx, `TRUNCATE instrument_templates`); err != nil {
		t.Skipf("workspace tables are missing (apply 003_workspace.sql): %v", err)
	}
	return templates.NewPgStore(pool), pool
}

// pgUser inserts one allowed user and returns its id.
func pgUser(ctx context.Context, t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := pool.QueryRow(ctx,
		`INSERT INTO users (provider, provider_user_id, login, role, is_allowed)
		VALUES ('github', gen_random_uuid()::text, 'pg-' || gen_random_uuid()::text, 'trader', true)
		RETURNING id`).Scan(&id)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return id
}

func TestPgInsertTemplateRoundtrip(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool)

	created, err := store.InsertTemplate(ctx, templates.Template{
		UserID: &owner, Name: "Breakout",
		Instruments: []templates.Instrument{{Symbol: "SBER", Exchange: "MOEX"}},
	})
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	if created.ID == uuid.Nil || created.CreatedAt.IsZero() {
		t.Fatalf("insert did not fill id and timestamps: %+v", created)
	}
	got, err := store.GetTemplate(ctx, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Name != "Breakout" || got.UserID == nil || *got.UserID != owner {
		t.Errorf("got %+v, want owner %s", got, owner)
	}
	if len(got.Instruments) != 1 || got.Instruments[0] != (templates.Instrument{Symbol: "SBER", Exchange: "MOEX"}) {
		t.Errorf("instruments %v, want the stored entry back", got.Instruments)
	}
}

func TestPgInsertTemplateDuplicateName(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool)
	other := pgUser(ctx, t, pool)

	if _, err := store.InsertTemplate(ctx, templates.Template{UserID: &owner, Name: "Breakout"}); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	if _, err := store.InsertTemplate(ctx, templates.Template{UserID: &owner, Name: "breakout"}); !errors.Is(err, templates.ErrDuplicateName) {
		t.Errorf("case-insensitive duplicate name: %v, want ErrDuplicateName", err)
	}
	if _, err := store.InsertTemplate(ctx, templates.Template{UserID: &other, Name: "breakout"}); err != nil {
		t.Errorf("same name on another owner must pass: %v", err)
	}
	if _, err := store.InsertTemplate(ctx, templates.Template{Name: "breakout"}); err != nil {
		t.Errorf("system template without owner must pass: %v", err)
	}
}

func TestPgUpdateTemplate(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool)

	created, err := store.InsertTemplate(ctx, templates.Template{UserID: &owner, Name: "Breakout"})
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	updated, err := store.UpdateTemplate(ctx, templates.Template{
		ID: created.ID, Name: "Renamed",
		Instruments: []templates.Instrument{{Symbol: "GAZP", Exchange: "MOEX"}},
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Errorf("updated_at %v did not move past %v", updated.UpdatedAt, created.UpdatedAt)
	}
	if updated.CreatedAt != created.CreatedAt {
		t.Errorf("created_at changed on update")
	}
	if _, err := store.UpdateTemplate(ctx, templates.Template{ID: uuid.New(), Name: "ghost"}); !errors.Is(err, templates.ErrNotFound) {
		t.Errorf("updating an absent template: %v, want ErrNotFound", err)
	}
	if _, err := store.InsertTemplate(ctx, templates.Template{UserID: &owner, Name: "Taken"}); err != nil {
		t.Fatalf("insert second: %v", err)
	}
	if _, err := store.UpdateTemplate(ctx, templates.Template{ID: created.ID, Name: "taken"}); !errors.Is(err, templates.ErrDuplicateName) {
		t.Errorf("renaming onto an owned name: %v, want ErrDuplicateName", err)
	}
}

func TestPgListTemplatesVisibilityAndOrder(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool)
	other := pgUser(ctx, t, pool)

	seed := []templates.Template{
		{UserID: &owner, Name: "zeta"},
		{UserID: &owner, Name: "Alpha"},
		{UserID: &other, Name: "foreign"},
		{Name: "Системный", IsSystem: true},
	}
	for i := range seed {
		if _, err := store.InsertTemplate(ctx, seed[i]); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}

	own, err := store.ListTemplates(ctx, &owner)
	if err != nil {
		t.Fatalf("list own: %v", err)
	}
	names := []string{}
	for _, t := range own {
		names = append(names, t.Name)
	}
	if len(own) != 3 || names[0] != "Системный" || names[1] != "Alpha" || names[2] != "zeta" {
		t.Fatalf("own list %v, want system first then lower(name)", names)
	}

	all, err := store.ListTemplates(ctx, nil)
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("bearer list %d rows, want 4", len(all))
	}
}

func TestPgDeleteTemplateIdempotent(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool)

	created, err := store.InsertTemplate(ctx, templates.Template{UserID: &owner, Name: "Breakout"})
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := store.DeleteTemplate(ctx, created.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := store.DeleteTemplate(ctx, created.ID); err != nil {
		t.Fatalf("re-delete: %v", err)
	}
	if _, err := store.GetTemplate(ctx, created.ID); !errors.Is(err, templates.ErrNotFound) {
		t.Errorf("deleted template still readable: %v", err)
	}
}
