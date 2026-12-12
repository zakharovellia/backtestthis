package notes_test

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/notes"
)

// fakeStore mimics the PostgreSQL store semantics in memory: second
// precision timestamps and note_date DESC, created_at DESC order.
type fakeStore struct {
	notes []notes.Note

	now func() time.Time
}

func newFakeStore() *fakeStore {
	return &fakeStore{now: func() time.Time { return time.Now().UTC().Truncate(time.Second) }}
}

// setClock installs a second-precision clock that advances by one second
// per call, so successive writes get distinct timestamps.
func (f *fakeStore) setClock(start time.Time) {
	current := start.Truncate(time.Second)
	f.now = func() time.Time {
		current = current.Add(time.Second)
		return current
	}
}

func (f *fakeStore) ListNotes(_ context.Context, filter notes.Filter) ([]notes.Note, error) {
	matched := []notes.Note{}
	for _, n := range f.notes {
		if filter.DateFrom != nil && n.NoteDate < *filter.DateFrom {
			continue
		}
		if filter.DateTo != nil && n.NoteDate > *filter.DateTo {
			continue
		}
		if filter.Symbol != nil && (n.Symbol == nil || *n.Symbol != *filter.Symbol) {
			continue
		}
		if filter.Author != nil && n.Author != *filter.Author {
			continue
		}
		if filter.Tag != nil && !slices.Contains(n.Tags, *filter.Tag) {
			continue
		}
		matched = append(matched, n)
	}
	slices.SortFunc(matched, func(a, b notes.Note) int {
		if a.NoteDate != b.NoteDate {
			if a.NoteDate < b.NoteDate {
				return 1
			}
			return -1
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	return matched, nil
}

func (f *fakeStore) GetNote(_ context.Context, id uuid.UUID) (notes.Note, error) {
	for _, n := range f.notes {
		if n.ID == id {
			return n, nil
		}
	}
	return notes.Note{}, notes.ErrNotFound
}

func (f *fakeStore) InsertNote(_ context.Context, n notes.Note) (notes.Note, error) {
	n.ID = uuid.New()
	n.CreatedAt = f.now()
	n.UpdatedAt = n.CreatedAt
	f.notes = append(f.notes, n)
	return n, nil
}

func (f *fakeStore) UpdateNote(_ context.Context, n notes.Note) (notes.Note, error) {
	for i := range f.notes {
		if f.notes[i].ID != n.ID {
			continue
		}
		n.CreatedAt = f.notes[i].CreatedAt
		n.UpdatedAt = f.now()
		f.notes[i] = n
		return n, nil
	}
	return notes.Note{}, notes.ErrNotFound
}

func (f *fakeStore) DeleteNote(_ context.Context, id uuid.UUID) error {
	for i := range f.notes {
		if f.notes[i].ID == id {
			f.notes = slices.Delete(f.notes, i, i+1)
			return nil
		}
	}
	return nil
}

// fakeCatalog mimics the symbol catalog: MOEX SBER and GAZP, SPB SBER,
// and an inactive MOEX OLD.
type fakeCatalog struct {
	market.Store
	symbols []market.Symbol
}

func newFakeCatalog() *fakeCatalog {
	return &fakeCatalog{symbols: []market.Symbol{
		{Exchange: "MOEX", Symbol: "SBER", IsActive: true},
		{Exchange: "MOEX", Symbol: "GAZP", IsActive: true},
		{Exchange: "SPB", Symbol: "SBER", IsActive: true},
		{Exchange: "MOEX", Symbol: "OLD", IsActive: false},
	}}
}

func (f *fakeCatalog) SymbolsByName(_ context.Context, symbol string) ([]market.Symbol, error) {
	rows := []market.Symbol{}
	for _, s := range f.symbols {
		if s.Symbol == symbol {
			rows = append(rows, s)
		}
	}
	return rows, nil
}

// fakeAuthStore implements just enough of auth.Store for the note
// contract tests to authenticate cookies and bearers.
type fakeAuthStore struct {
	users    []auth.User
	sessions map[string]auth.Session
	tokens   map[string]auth.ServiceToken
}

func newFakeAuthStore() *fakeAuthStore {
	return &fakeAuthStore{
		sessions: map[string]auth.Session{},
		tokens:   map[string]auth.ServiceToken{},
	}
}

func (f *fakeAuthStore) UpsertUser(_ context.Context, _ string, _ auth.OAuthProfile) (auth.User, error) {
	return auth.User{}, nil
}

func (f *fakeAuthStore) GetUser(_ context.Context, id uuid.UUID) (auth.User, error) {
	for _, u := range f.users {
		if u.ID == id {
			return u, nil
		}
	}
	return auth.User{}, auth.ErrNotFound
}

func (f *fakeAuthStore) ListUsers(_ context.Context) ([]auth.User, error) { return nil, nil }

func (f *fakeAuthStore) UpdateUserRole(_ context.Context, id uuid.UUID, role string) (auth.User, error) {
	for i := range f.users {
		if f.users[i].ID == id {
			f.users[i].Role = role
			return f.users[i], nil
		}
	}
	return auth.User{}, auth.ErrNotFound
}

func (f *fakeAuthStore) CreateSession(_ context.Context, session auth.Session) error {
	f.sessions[session.TokenHash] = session
	return nil
}

func (f *fakeAuthStore) SessionUser(_ context.Context, tokenHash string) (auth.Session, auth.User, error) {
	sess, ok := f.sessions[tokenHash]
	if !ok || sess.RevokedAt != nil || !sess.ExpiresAt.After(time.Now()) {
		return auth.Session{}, auth.User{}, auth.ErrNotFound
	}
	for _, u := range f.users {
		if u.ID == sess.UserID {
			return sess, u, nil
		}
	}
	return auth.Session{}, auth.User{}, auth.ErrNotFound
}

func (f *fakeAuthStore) RevokeSession(_ context.Context, tokenHash string) error {
	if sess, ok := f.sessions[tokenHash]; ok && sess.RevokedAt == nil {
		now := time.Now().UTC()
		sess.RevokedAt = &now
		f.sessions[tokenHash] = sess
	}
	return nil
}

func (f *fakeAuthStore) ServiceTokenByHash(_ context.Context, tokenHash string) (auth.ServiceToken, error) {
	t, ok := f.tokens[tokenHash]
	if !ok || t.RevokedAt != nil {
		return auth.ServiceToken{}, auth.ErrNotFound
	}
	return t, nil
}

// seedAuthUser stores an allowed user and a live session cookie for it.
func seedAuthUser(store *fakeAuthStore, login, role, token string) auth.User {
	user := auth.User{ID: uuid.New(), Provider: "github", Login: login, Role: role, IsAllowed: true}
	store.users = append(store.users, user)
	store.sessions[auth.HashToken(token)] = auth.Session{
		ID:        uuid.New(),
		UserID:    user.ID,
		TokenHash: auth.HashToken(token),
		CreatedAt: time.Now().UTC().Add(-time.Hour),
		ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
	}
	return user
}
