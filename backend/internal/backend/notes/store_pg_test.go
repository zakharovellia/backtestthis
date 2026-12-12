package notes_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/notes"
)

// newPgStore connects to TEST_DATABASE_URL with the backend's search_path
// and empties the notes table. Without the variable the tests skip; apply
// sql/backend/003_workspace.sql first so the backtestthis schema has the
// workspace tables.
func newPgStore(t *testing.T) (*notes.PgStore, *pgxpool.Pool) {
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
	if _, err := pool.Exec(ctx, `TRUNCATE session_notes`); err != nil {
		t.Skipf("workspace tables are missing (apply 003_workspace.sql): %v", err)
	}
	return notes.NewPgStore(pool), pool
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

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

func TestPgInsertNoteRoundtrip(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	author := pgUser(ctx, t, pool)

	created, err := store.InsertNote(ctx, notes.Note{
		NoteDate: "2026-12-04", Symbol: strPtr("SBER"),
		AuthorUserID: author, Author: "pg-trader",
		NoteText: "Breakout on volume", Tags: []string{"breakout", "long"}, Rating: intPtr(4),
	})
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	if created.ID == uuid.Nil || created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("insert did not fill id and timestamps: %+v", created)
	}
	if created.NoteDate != "2026-12-04" {
		t.Errorf("note_date %q, want the strict YYYY-MM-DD input", created.NoteDate)
	}
	if created.DayType != nil {
		t.Errorf("day_type %v, want nil (nothing writes it)", created.DayType)
	}
	got, err := store.GetNote(ctx, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Symbol == nil || *got.Symbol != "SBER" || got.AuthorUserID != author ||
		got.Author != "pg-trader" || got.NoteText != "Breakout on volume" ||
		len(got.Tags) != 2 || got.Tags[0] != "breakout" || got.Tags[1] != "long" ||
		got.Rating == nil || *got.Rating != 4 {
		t.Errorf("roundtrip mismatch: got %+v, want the stored note back", got)
	}

	blank, err := store.InsertNote(ctx, notes.Note{
		NoteDate: "2026-12-04", AuthorUserID: author, Author: "pg-trader",
		NoteText: "no symbol or rating", Tags: []string{},
	})
	if err != nil {
		t.Fatalf("insert without symbol and rating: %v", err)
	}
	if blank.Symbol != nil || blank.Rating != nil || blank.DayType != nil {
		t.Errorf("omitted nullable fields %+v, want all nil", blank)
	}
}

func TestPgInsertNoteEmptyTags(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	author := pgUser(ctx, t, pool)

	created, err := store.InsertNote(ctx, notes.Note{
		NoteDate: "2026-12-04", AuthorUserID: author, Author: "pg-trader",
		NoteText: "no tags", Tags: []string{},
	})
	if err != nil {
		t.Fatalf("insert empty tags: %v", err)
	}
	if len(created.Tags) != 0 {
		t.Errorf("empty tags stored as %v, want an empty array back", created.Tags)
	}
}

func TestPgGetNoteAbsent(t *testing.T) {
	ctx := context.Background()
	store, _ := newPgStore(t)

	if _, err := store.GetNote(ctx, uuid.New()); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("absent note: %v, want ErrNotFound", err)
	}
}

func TestPgUpdateNote(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	author := pgUser(ctx, t, pool)

	created, err := store.InsertNote(ctx, notes.Note{
		NoteDate: "2026-12-04", Symbol: strPtr("SBER"),
		AuthorUserID: author, Author: "pg-trader",
		NoteText: "first draft", Tags: []string{"breakout"}, Rating: intPtr(3),
	})
	if err != nil {
		t.Fatalf("insert: %v", err)
	}

	// note_date and symbol are immutable: values sent on update are ignored.
	updated, err := store.UpdateNote(ctx, notes.Note{
		ID: created.ID, NoteDate: "2020-01-01", Symbol: strPtr("GAZP"),
		AuthorUserID: author, Author: "pg-trader",
		NoteText: "revised", Tags: []string{"reversal", "short"}, Rating: intPtr(5),
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Errorf("updated_at %v did not move past %v", updated.UpdatedAt, created.UpdatedAt)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("created_at changed on update")
	}
	if updated.NoteDate != "2026-12-04" || updated.Symbol == nil || *updated.Symbol != "SBER" {
		t.Errorf("immutable fields changed: date %q symbol %v", updated.NoteDate, updated.Symbol)
	}
	if updated.NoteText != "revised" || len(updated.Tags) != 2 || updated.Tags[0] != "reversal" ||
		updated.Tags[1] != "short" || updated.Rating == nil || *updated.Rating != 5 {
		t.Errorf("updated fields: %+v", updated)
	}

	cleared, err := store.UpdateNote(ctx, notes.Note{
		ID: created.ID, AuthorUserID: author, Author: "pg-trader",
		NoteText: "revised", Tags: []string{"reversal"},
	})
	if err != nil {
		t.Fatalf("clear rating: %v", err)
	}
	if cleared.Rating != nil {
		t.Errorf("cleared rating %v, want nil", cleared.Rating)
	}

	if _, err := store.UpdateNote(ctx, notes.Note{ID: uuid.New(), NoteText: "ghost"}); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("updating an absent note: %v, want ErrNotFound", err)
	}
}

func TestPgListNotesOrder(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	author := pgUser(ctx, t, pool)

	empty, err := store.ListNotes(ctx, notes.Filter{})
	if err != nil {
		t.Fatalf("list empty: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty table list %v, want an empty non-nil slice", empty)
	}

	insert := func(date string) uuid.UUID {
		t.Helper()
		n, err := store.InsertNote(ctx, notes.Note{
			NoteDate: date, AuthorUserID: author, Author: "pg-trader", NoteText: "n", Tags: []string{},
		})
		if err != nil {
			t.Fatalf("insert %s: %v", date, err)
		}
		return n.ID
	}
	mark := func(id uuid.UUID, at time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE session_notes SET created_at = $1 WHERE id = $2`, at, id); err != nil {
			t.Fatalf("set created_at: %v", err)
		}
	}

	// Same note_date for the first two: only the created_at tie-break
	// separates them, so the marks cross the insertion order.
	tieEarly := insert("2026-12-04")
	tieLate := insert("2026-12-04")
	oldest := insert("2026-12-03")
	mark(tieEarly, time.Date(2026, 12, 4, 11, 0, 0, 0, time.UTC))
	mark(tieLate, time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	mark(oldest, time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC))

	list, err := store.ListNotes(ctx, notes.Filter{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("list %d notes, want 3", len(list))
	}
	if list[0].ID != tieEarly || list[1].ID != tieLate || list[2].ID != oldest {
		t.Errorf("order %s, %s, %s, want tieEarly, tieLate, oldest", list[0].ID, list[1].ID, list[2].ID)
	}
}

func TestPgListNotesFilters(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	author := pgUser(ctx, t, pool)

	seed := []notes.Note{
		{NoteDate: "2026-12-04", Symbol: strPtr("SBER"), AuthorUserID: author, Author: "alice",
			NoteText: "note-1", Tags: []string{"breakout", "long"}, Rating: intPtr(4)},
		{NoteDate: "2026-12-03", Symbol: strPtr("GAZP"), AuthorUserID: author, Author: "bob",
			NoteText: "note-2", Tags: []string{"breakout"}, Rating: intPtr(2)},
		{NoteDate: "2026-12-02", AuthorUserID: author, Author: "alice", NoteText: "note-3", Tags: []string{}},
	}
	for i := range seed {
		if _, err := store.InsertNote(ctx, seed[i]); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}

	cases := []struct {
		name   string
		filter notes.Filter
		want   []string
	}{
		{"date_from is inclusive", notes.Filter{DateFrom: strPtr("2026-12-03")}, []string{"note-1", "note-2"}},
		{"date_to is inclusive", notes.Filter{DateTo: strPtr("2026-12-03")}, []string{"note-2", "note-3"}},
		{"symbol", notes.Filter{Symbol: strPtr("SBER")}, []string{"note-1"}},
		{"symbol skips null rows", notes.Filter{Symbol: strPtr("GAZP")}, []string{"note-2"}},
		{"author", notes.Filter{Author: strPtr("alice")}, []string{"note-1", "note-3"}},
		{"tag", notes.Filter{Tag: strPtr("breakout")}, []string{"note-1", "note-2"}},
		{"combined", notes.Filter{DateFrom: strPtr("2026-12-03"), Tag: strPtr("breakout"), Symbol: strPtr("GAZP")}, []string{"note-2"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := store.ListNotes(ctx, c.filter)
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			texts := []string{}
			for _, n := range got {
				texts = append(texts, n.NoteText)
			}
			if !slices.Equal(texts, c.want) {
				t.Errorf("got %v, want %v", texts, c.want)
			}
		})
	}
}

func TestPgDeleteNoteIdempotent(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	author := pgUser(ctx, t, pool)

	created, err := store.InsertNote(ctx, notes.Note{
		NoteDate: "2026-12-04", AuthorUserID: author, Author: "pg-trader", NoteText: "doomed", Tags: []string{},
	})
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := store.DeleteNote(ctx, created.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := store.DeleteNote(ctx, created.ID); err != nil {
		t.Fatalf("re-delete: %v", err)
	}
	if _, err := store.GetNote(ctx, created.ID); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("deleted note still readable: %v, want ErrNotFound", err)
	}
}
