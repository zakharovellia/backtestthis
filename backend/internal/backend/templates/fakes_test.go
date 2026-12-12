package templates_test

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/templates"
)

// fakeStore mimics the PostgreSQL store semantics in memory: a
// case-insensitive unique name per owner and second precision
// timestamps.
type fakeStore struct {
	templates []templates.Template

	now func() time.Time
}

func newFakeStore() *fakeStore {
	return &fakeStore{now: func() time.Time { return time.Now().UTC().Truncate(time.Second) }}
}

func (f *fakeStore) nameTaken(name string, owner, exceptID uuid.UUID) bool {
	for _, t := range f.templates {
		if t.ID == exceptID || t.IsSystem || t.UserID == nil || *t.UserID != owner {
			continue
		}
		if strings.EqualFold(t.Name, name) {
			return true
		}
	}
	return false
}

func (f *fakeStore) ListTemplates(_ context.Context, userID *uuid.UUID) ([]templates.Template, error) {
	visible := []templates.Template{}
	for _, t := range f.templates {
		if t.IsSystem || userID == nil || (t.UserID != nil && *t.UserID == *userID) {
			visible = append(visible, t)
		}
	}
	slices.SortFunc(visible, func(a, b templates.Template) int {
		if a.IsSystem != b.IsSystem {
			if a.IsSystem {
				return -1
			}
			return 1
		}
		if !strings.EqualFold(a.Name, b.Name) {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		}
		return a.CreatedAt.Compare(b.CreatedAt)
	})
	return visible, nil
}

func (f *fakeStore) GetTemplate(_ context.Context, id uuid.UUID) (templates.Template, error) {
	for _, t := range f.templates {
		if t.ID == id {
			return t, nil
		}
	}
	return templates.Template{}, templates.ErrNotFound
}

func (f *fakeStore) InsertTemplate(_ context.Context, t templates.Template) (templates.Template, error) {
	if t.UserID != nil && f.nameTaken(t.Name, *t.UserID, t.ID) {
		return templates.Template{}, templates.ErrDuplicateName
	}
	t.ID = uuid.New()
	t.CreatedAt = f.now()
	t.UpdatedAt = t.CreatedAt
	f.templates = append(f.templates, t)
	return t, nil
}

func (f *fakeStore) UpdateTemplate(_ context.Context, t templates.Template) (templates.Template, error) {
	for i := range f.templates {
		if f.templates[i].ID != t.ID {
			continue
		}
		if f.templates[i].UserID != nil && f.nameTaken(t.Name, *f.templates[i].UserID, t.ID) {
			return templates.Template{}, templates.ErrDuplicateName
		}
		t.CreatedAt = f.templates[i].CreatedAt
		t.UpdatedAt = f.now()
		f.templates[i] = t
		return t, nil
	}
	return templates.Template{}, templates.ErrNotFound
}

func (f *fakeStore) DeleteTemplate(_ context.Context, id uuid.UUID) error {
	for i := range f.templates {
		if f.templates[i].ID == id {
			f.templates = slices.Delete(f.templates, i, i+1)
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

// fakeAuthStore implements just enough of auth.Store for the template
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
