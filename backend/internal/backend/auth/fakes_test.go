package auth_test

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
)

// fakeStore mimics the PostgreSQL store semantics in memory, keyed the way
// the real store is.
type fakeStore struct {
	users    []auth.User
	ghosts   map[uuid.UUID]auth.User
	sessions map[string]auth.Session
	tokens   map[string]auth.ServiceToken

	allowNewUsers bool
	upsertErr     error
	sessionErr    error
	revokeErr     error
	listErr       error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		ghosts:        map[uuid.UUID]auth.User{},
		sessions:      map[string]auth.Session{},
		tokens:        map[string]auth.ServiceToken{},
		allowNewUsers: true,
	}
}

func (f *fakeStore) UpsertUser(_ context.Context, provider string, profile auth.OAuthProfile) (auth.User, error) {
	if f.upsertErr != nil {
		return auth.User{}, f.upsertErr
	}
	now := time.Now().UTC()
	for i := range f.users {
		u := &f.users[i]
		if u.Provider == provider && u.ProviderUserID == profile.ProviderUserID {
			u.Login = profile.Login
			u.Name = profile.Name
			u.AvatarURL = profile.AvatarURL
			u.LastLoginAt = &now
			return *u, nil
		}
	}
	u := auth.User{
		ID:             uuid.New(),
		Provider:       provider,
		ProviderUserID: profile.ProviderUserID,
		Login:          profile.Login,
		Name:           profile.Name,
		AvatarURL:      profile.AvatarURL,
		Role:           "trader",
		IsAllowed:      f.allowNewUsers,
		CreatedAt:      now,
		LastLoginAt:    &now,
	}
	f.users = append(f.users, u)
	return u, nil
}

func (f *fakeStore) GetUser(_ context.Context, id uuid.UUID) (auth.User, error) {
	for _, u := range f.users {
		if u.ID == id {
			return u, nil
		}
	}
	if u, ok := f.ghosts[id]; ok {
		return u, nil
	}
	return auth.User{}, auth.ErrNotFound
}

// seedGhost stores a user that GetUser resolves but ListUsers omits, to
// drive responses that hold no users at all.
func seedGhost(store *fakeStore, u auth.User) {
	store.ghosts[u.ID] = u
}

func (f *fakeStore) ListUsers(_ context.Context) ([]auth.User, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]auth.User(nil), f.users...), nil
}

func (f *fakeStore) UpdateUserRole(_ context.Context, id uuid.UUID, role string) (auth.User, error) {
	for i := range f.users {
		if f.users[i].ID == id {
			f.users[i].Role = role
			return f.users[i], nil
		}
	}
	return auth.User{}, auth.ErrNotFound
}

func (f *fakeStore) CreateSession(_ context.Context, session auth.Session) error {
	f.sessions[session.TokenHash] = session
	return nil
}

func (f *fakeStore) SessionUser(ctx context.Context, tokenHash string) (auth.Session, auth.User, error) {
	if f.sessionErr != nil {
		return auth.Session{}, auth.User{}, f.sessionErr
	}
	sess, ok := f.sessions[tokenHash]
	if !ok || sess.RevokedAt != nil || !sess.ExpiresAt.After(time.Now()) {
		return auth.Session{}, auth.User{}, auth.ErrNotFound
	}
	u, err := f.GetUser(ctx, sess.UserID)
	if err != nil {
		return auth.Session{}, auth.User{}, err
	}
	return sess, u, nil
}

func (f *fakeStore) RevokeSession(_ context.Context, tokenHash string) error {
	if f.revokeErr != nil {
		return f.revokeErr
	}
	if sess, ok := f.sessions[tokenHash]; ok && sess.RevokedAt == nil {
		now := time.Now().UTC()
		sess.RevokedAt = &now
		f.sessions[tokenHash] = sess
	}
	return nil
}

func (f *fakeStore) ServiceTokenByHash(_ context.Context, hash string) (auth.ServiceToken, error) {
	t, ok := f.tokens[hash]
	if !ok || t.RevokedAt != nil {
		return auth.ServiceToken{}, auth.ErrNotFound
	}
	return t, nil
}

// fakeState mimics the Redis state store with single-use keys.
type fakeState struct {
	values map[string][]byte
	ttl    time.Duration
	putErr error
	getErr error
}

func newFakeState() *fakeState {
	return &fakeState{values: map[string][]byte{}}
}

func (f *fakeState) Put(_ context.Context, key string, value []byte, ttl time.Duration) error {
	if f.putErr != nil {
		return f.putErr
	}
	f.values[key] = value
	f.ttl = ttl
	return nil
}

func (f *fakeState) TakeDel(_ context.Context, key string) ([]byte, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	value, ok := f.values[key]
	if !ok {
		return nil, auth.ErrNotFound
	}
	delete(f.values, key)
	return value, nil
}
