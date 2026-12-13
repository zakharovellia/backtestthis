package providers_test

import (
	"context"
	"encoding/base64"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/vault"
)

// fakeAuthStore implements just enough of auth.Store for the providers
// contract tests to authenticate cookies.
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

// fakeStore implements providers.Store in memory, mirroring the
// database constraints the service relies on.
type fakeStore struct {
	mu                sync.Mutex
	counts            map[string]int
	connections       map[uuid.UUID]providers.Connection
	secrets           map[uuid.UUID][]providers.SealedSecret
	accounts          map[uuid.UUID]providers.Account
	executionSettings map[uuid.UUID]bool
	endpoints         map[string]string
	syncCounters      providers.SyncCounters
	synced            map[string][]providers.FetchedInstrument
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		counts:            map[string]int{},
		connections:       map[uuid.UUID]providers.Connection{},
		secrets:           map[uuid.UUID][]providers.SealedSecret{},
		accounts:          map[uuid.UUID]providers.Account{},
		executionSettings: map[uuid.UUID]bool{},
		endpoints:         map[string]string{},
		synced:            map[string][]providers.FetchedInstrument{},
	}
}

func (f *fakeStore) InstrumentCounts(_ context.Context) (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return map[string]int(f.counts), nil
}

// visible filters the connections one viewer may see.
func visible(c providers.Connection, viewer providers.Viewer) bool {
	if c.IsService() {
		return viewer.IncludeService
	}
	return c.OwnedBy(viewer.UserID)
}

func (f *fakeStore) ListConnections(_ context.Context, viewer providers.Viewer) ([]providers.Connection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := []providers.Connection{}
	for _, c := range f.connections {
		if visible(c, viewer) {
			result = append(result, c)
		}
	}
	return result, nil
}

func (f *fakeStore) HasActiveServiceConnection(_ context.Context, providerCode string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.connections {
		if c.ProviderCode == providerCode && c.IsService() && c.IsActive {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeStore) GetConnection(_ context.Context, id uuid.UUID) (providers.Connection, []providers.SealedSecret, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.connections[id]
	if !ok {
		return providers.Connection{}, nil, providers.ErrNotFound
	}
	return c, append([]providers.SealedSecret(nil), f.secrets[id]...), nil
}

func (f *fakeStore) SecretStatesFor(_ context.Context, ids []uuid.UUID) (map[uuid.UUID][]providers.SealedSecret, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := map[uuid.UUID][]providers.SealedSecret{}
	for _, id := range ids {
		result[id] = append([]providers.SealedSecret(nil), f.secrets[id]...)
	}
	return result, nil
}

func (f *fakeStore) ServiceConnection(_ context.Context, providerCode string) (providers.Connection, []providers.SealedSecret, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.connections {
		if c.ProviderCode == providerCode && c.IsService() && c.IsActive {
			return c, append([]providers.SealedSecret(nil), f.secrets[c.ID]...), nil
		}
	}
	return providers.Connection{}, nil, providers.ErrNotFound
}

func (f *fakeStore) InsertConnection(_ context.Context, c providers.Connection, secrets []providers.SealedSecret) (providers.Connection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.connections {
		if existing.ProviderCode == c.ProviderCode && existing.IsService() && c.IsService() && existing.IsActive && c.IsActive {
			return providers.Connection{}, providers.ErrConflict
		}
	}
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	now := time.Now().UTC()
	c.CreatedAt, c.UpdatedAt = now, now
	f.connections[c.ID] = c
	f.secrets[c.ID] = append([]providers.SealedSecret(nil), secrets...)
	return c, nil
}

func (f *fakeStore) UpdateConnection(_ context.Context, c providers.Connection, set []providers.SealedSecret, clear []string) (providers.Connection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	stored, ok := f.connections[c.ID]
	if !ok {
		return providers.Connection{}, providers.ErrNotFound
	}
	stored.Label = c.Label
	stored.Settings = c.Settings
	stored.UpdatedAt = time.Now().UTC()
	f.connections[c.ID] = stored

	kept := []providers.SealedSecret{}
	cleared := map[string]bool{}
	for _, key := range clear {
		cleared[key] = true
	}
	for _, secret := range f.secrets[c.ID] {
		if !cleared[secret.FieldKey] {
			kept = append(kept, secret)
		}
	}
	kept = append(kept, set...)
	f.secrets[c.ID] = kept
	return stored, nil
}

func (f *fakeStore) DeleteConnection(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.connections[id]; !ok {
		return providers.ErrNotFound
	}
	delete(f.connections, id)
	delete(f.secrets, id)
	return nil
}

func (f *fakeStore) ConnectionAccountsCount(_ context.Context, id uuid.UUID) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, a := range f.accounts {
		if a.ConnectionID == id {
			count++
		}
	}
	return count, nil
}

func (f *fakeStore) ListAccounts(_ context.Context, viewer providers.Viewer) ([]providers.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := []providers.Account{}
	for _, a := range f.accounts {
		c, ok := f.connections[a.ConnectionID]
		if ok && visible(c, viewer) {
			result = append(result, a)
		}
	}
	return result, nil
}

func (f *fakeStore) GetAccount(_ context.Context, id uuid.UUID) (providers.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.accounts[id]
	if !ok {
		return providers.Account{}, providers.ErrNotFound
	}
	return a, nil
}

func (f *fakeStore) FindAccountByExternal(_ context.Context, providerCode, externalAccountID string) (providers.Account, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.accounts {
		if a.ProviderCode == providerCode && a.ExternalAccountID == externalAccountID {
			return a, true, nil
		}
	}
	return providers.Account{}, false, nil
}

func (f *fakeStore) InsertAccount(_ context.Context, a providers.Account) (providers.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.accounts {
		if existing.ProviderCode == a.ProviderCode && existing.ExternalAccountID == a.ExternalAccountID {
			return providers.Account{}, providers.ErrConflict
		}
	}
	a.ID = uuid.New()
	now := time.Now().UTC()
	a.CreatedAt, a.UpdatedAt = now, now
	f.accounts[a.ID] = a
	return a, nil
}

func (f *fakeStore) UpdateAccountLimits(_ context.Context, id uuid.UUID, limits providers.LimitsUpdate) (providers.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.accounts[id]
	if !ok {
		return providers.Account{}, providers.ErrNotFound
	}
	a.RiskPct = limits.RiskPct
	a.MaxDailyLossPct = limits.MaxDailyLossPct
	a.MaxPositions = limits.MaxPositions
	a.UpdatedAt = time.Now().UTC()
	f.accounts[id] = a
	return a, nil
}

func (f *fakeStore) DeleteAccount(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.accounts[id]; !ok {
		return providers.ErrNotFound
	}
	delete(f.accounts, id)
	return nil
}

func (f *fakeStore) AccountHasExecutionSettings(_ context.Context, id uuid.UUID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.executionSettings[id], nil
}

func (f *fakeStore) ActiveEndpoint(_ context.Context, providerCode, channel string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	url, ok := f.endpoints[providerCode+"/"+channel]
	return url, ok, nil
}

func (f *fakeStore) SyncInstruments(_ context.Context, providerCode string, instruments []providers.FetchedInstrument) (providers.SyncCounters, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.synced[providerCode] = append([]providers.FetchedInstrument(nil), instruments...)
	return f.syncCounters, nil
}

// fakeLastCheck implements LastCheckStore in memory.
type fakeLastCheck struct {
	mu      sync.Mutex
	records map[string]providers.CheckRecord
}

func newFakeLastCheck() *fakeLastCheck {
	return &fakeLastCheck{records: map[string]providers.CheckRecord{}}
}

func (f *fakeLastCheck) Get(_ context.Context, code string) (providers.CheckRecord, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record, ok := f.records[code]
	return record, ok, nil
}

func (f *fakeLastCheck) Save(_ context.Context, code string, record providers.CheckRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records[code] = record
	return nil
}

// testVault builds the contract-test vault from a fixed key.
func testVault() *vault.Vault {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	v, err := vault.NewFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		panic(err)
	}
	return v
}
