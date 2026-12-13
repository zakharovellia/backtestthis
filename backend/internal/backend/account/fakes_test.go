package account_test

import (
	"context"
	"encoding/base64"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/vault"
)

// fakeAuthStore implements just enough of auth.Store for the account
// contract tests to authenticate cookies and tokens.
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

func (f *fakeAuthStore) UpdateUserRole(_ context.Context, _ uuid.UUID, _ string) (auth.User, error) {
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

func (f *fakeAuthStore) RevokeSession(_ context.Context, _ string) error { return nil }

func (f *fakeAuthStore) ServiceTokenByHash(_ context.Context, tokenHash string) (auth.ServiceToken, error) {
	token, ok := f.tokens[tokenHash]
	if !ok || token.RevokedAt != nil {
		return auth.ServiceToken{}, auth.ErrNotFound
	}
	return token, nil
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

// fakeProviderStore implements the providers.Store read paths the
// account summaries exercise; every write method is a programming
// error in these tests.
type fakeProviderStore struct {
	mu          sync.Mutex
	connections map[uuid.UUID]providers.Connection
	secrets     map[uuid.UUID][]providers.SealedSecret
	accounts    map[uuid.UUID]providers.Account
	endpoints   map[string]string
	vault       *vault.Vault
}

func newFakeProviderStore(v *vault.Vault) *fakeProviderStore {
	return &fakeProviderStore{
		connections: map[uuid.UUID]providers.Connection{},
		secrets:     map[uuid.UUID][]providers.SealedSecret{},
		accounts:    map[uuid.UUID]providers.Account{},
		endpoints:   map[string]string{},
		vault:       v,
	}
}

func (f *fakeProviderStore) panicUnused(method string) {
	panic("fakeProviderStore: " + method + " is not part of the account tests")
}

// insertConnection stores one connection with an optional sealed token.
func (f *fakeProviderStore) insertConnection(code string, userID *uuid.UUID, token string) providers.Connection {
	f.mu.Lock()
	defer f.mu.Unlock()
	connection := providers.Connection{
		ID: uuid.New(), ProviderCode: code, UserID: userID, Label: code, IsActive: true,
	}
	if token != "" {
		nonce, ciphertext, version := f.vault.Seal(connection.ID, "token", token)
		f.secrets[connection.ID] = []providers.SealedSecret{{
			FieldKey: "token", KeyVersion: version, Nonce: nonce, Ciphertext: ciphertext,
			UpdatedAt: time.Now().UTC(),
		}}
	}
	f.connections[connection.ID] = connection
	return connection
}

// insertAccount stores one account bound to the connection.
func (f *fakeProviderStore) insertAccount(connectionID uuid.UUID, code, externalAccountID, label, currency string) providers.Account {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := providers.Account{
		ID: uuid.New(), ConnectionID: connectionID, ProviderCode: code,
		ExternalAccountID: externalAccountID, Label: label, Currency: currency, IsActive: true,
	}
	f.accounts[a.ID] = a
	return a
}

func (f *fakeProviderStore) InstrumentCounts(context.Context) (map[string]int, error) {
	f.panicUnused("InstrumentCounts")
	return nil, nil
}

func (f *fakeProviderStore) ListConnections(context.Context, providers.Viewer) ([]providers.Connection, error) {
	f.panicUnused("ListConnections")
	return nil, nil
}

func (f *fakeProviderStore) HasActiveServiceConnection(context.Context, string) (bool, error) {
	f.panicUnused("HasActiveServiceConnection")
	return false, nil
}

func (f *fakeProviderStore) ServiceConnection(context.Context, string) (providers.Connection, []providers.SealedSecret, error) {
	f.panicUnused("ServiceConnection")
	return providers.Connection{}, nil, nil
}

func (f *fakeProviderStore) GetConnection(_ context.Context, id uuid.UUID) (providers.Connection, []providers.SealedSecret, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	connection, ok := f.connections[id]
	if !ok {
		return providers.Connection{}, nil, providers.ErrNotFound
	}
	return connection, append([]providers.SealedSecret(nil), f.secrets[id]...), nil
}

func (f *fakeProviderStore) SecretStatesFor(context.Context, []uuid.UUID) (map[uuid.UUID][]providers.SealedSecret, error) {
	f.panicUnused("SecretStatesFor")
	return nil, nil
}

func (f *fakeProviderStore) InsertConnection(context.Context, providers.Connection, []providers.SealedSecret) (providers.Connection, error) {
	f.panicUnused("InsertConnection")
	return providers.Connection{}, nil
}

func (f *fakeProviderStore) UpdateConnection(context.Context, providers.Connection, []providers.SealedSecret, []string) (providers.Connection, error) {
	f.panicUnused("UpdateConnection")
	return providers.Connection{}, nil
}

func (f *fakeProviderStore) DeleteConnection(context.Context, uuid.UUID) error {
	f.panicUnused("DeleteConnection")
	return nil
}

func (f *fakeProviderStore) ConnectionAccountsCount(context.Context, uuid.UUID) (int, error) {
	f.panicUnused("ConnectionAccountsCount")
	return 0, nil
}

func (f *fakeProviderStore) ListAccounts(_ context.Context, viewer providers.Viewer) ([]providers.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := []providers.Account{}
	for _, a := range f.accounts {
		connection := f.connections[a.ConnectionID]
		visible := connection.OwnedBy(viewer.UserID) ||
			(connection.IsService() && viewer.IncludeService)
		if visible {
			result = append(result, a)
		}
	}
	return result, nil
}

func (f *fakeProviderStore) GetAccount(_ context.Context, id uuid.UUID) (providers.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	account, ok := f.accounts[id]
	if !ok {
		return providers.Account{}, providers.ErrNotFound
	}
	return account, nil
}

func (f *fakeProviderStore) FindAccountByExternal(context.Context, string, string) (providers.Account, bool, error) {
	f.panicUnused("FindAccountByExternal")
	return providers.Account{}, false, nil
}

func (f *fakeProviderStore) InsertAccount(context.Context, providers.Account) (providers.Account, error) {
	f.panicUnused("InsertAccount")
	return providers.Account{}, nil
}

func (f *fakeProviderStore) UpdateAccountLimits(context.Context, uuid.UUID, providers.LimitsUpdate) (providers.Account, error) {
	f.panicUnused("UpdateAccountLimits")
	return providers.Account{}, nil
}

func (f *fakeProviderStore) DeleteAccount(context.Context, uuid.UUID) error {
	f.panicUnused("DeleteAccount")
	return nil
}

func (f *fakeProviderStore) AccountHasExecutionSettings(context.Context, uuid.UUID) (bool, error) {
	f.panicUnused("AccountHasExecutionSettings")
	return false, nil
}

func (f *fakeProviderStore) ActiveEndpoint(_ context.Context, providerCode, channel string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	url, ok := f.endpoints[providerCode+"/"+channel]
	return url, ok, nil
}

func (f *fakeProviderStore) SyncInstruments(context.Context, string, []providers.FetchedInstrument) (providers.SyncCounters, error) {
	f.panicUnused("SyncInstruments")
	return providers.SyncCounters{}, nil
}

// fakeSnapshotStore implements account.Store in memory and records
// every History call.
type fakeSnapshotStore struct {
	mu         sync.Mutex
	snapshots  map[uuid.UUID][]account.Snapshot
	lastAt     map[uuid.UUID]time.Time
	lastExists map[uuid.UUID]bool
	lastErr    map[uuid.UUID]error
	insertErr  error
	historyErr error
	historyIDs []uuid.UUID
	historyCap []int
	histSince  []time.Time
}

func newFakeSnapshotStore() *fakeSnapshotStore {
	return &fakeSnapshotStore{
		snapshots:  map[uuid.UUID][]account.Snapshot{},
		lastAt:     map[uuid.UUID]time.Time{},
		lastExists: map[uuid.UUID]bool{},
		lastErr:    map[uuid.UUID]error{},
	}
}

// seedSnapshot stores one snapshot row with an explicit created_at.
func (f *fakeSnapshotStore) seedSnapshot(accountID uuid.UUID, equity float64, createdAt time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshots[accountID] = append(f.snapshots[accountID], account.Snapshot{
		AccountID: accountID, Equity: &equity, CreatedAt: createdAt,
	})
}

func (f *fakeSnapshotStore) LatestSnapshotAt(_ context.Context, accountID uuid.UUID) (time.Time, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.lastErr[accountID]; err != nil {
		return time.Time{}, false, err
	}
	return f.lastAt[accountID], f.lastExists[accountID], nil
}

func (f *fakeSnapshotStore) InsertSnapshot(_ context.Context, accountID uuid.UUID, m account.Metrics) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.insertErr != nil {
		return f.insertErr
	}
	f.snapshots[accountID] = append(f.snapshots[accountID], account.Snapshot{
		AccountID: accountID, Equity: m.Equity, DayPnl: m.DayPnl,
		OpenPnl: m.OpenPnl, MarginPct: m.MarginPct, CreatedAt: time.Now().UTC(),
	})
	return nil
}

func (f *fakeSnapshotStore) History(_ context.Context, accountID uuid.UUID, since time.Time, limit int) ([]account.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.historyIDs = append(f.historyIDs, accountID)
	f.histSince = append(f.histSince, since)
	f.historyCap = append(f.historyCap, limit)
	if f.historyErr != nil {
		return nil, f.historyErr
	}
	rows := []account.Snapshot{}
	for _, snapshot := range f.snapshots[accountID] {
		if !snapshot.CreatedAt.Before(since) {
			rows = append(rows, snapshot)
		}
	}
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j].CreatedAt.Before(rows[j-1].CreatedAt); j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
	if len(rows) > limit {
		rows = rows[len(rows)-limit:]
	}
	return rows, nil
}

func (f *fakeSnapshotStore) historyCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.historyIDs)
}

func (f *fakeSnapshotStore) snapshotCount(accountID uuid.UUID) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.snapshots[accountID])
}

// fakeCache implements account.Cache with a wall-clock TTL and a
// failure mode.
type fakeCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	entries map[uuid.UUID]cacheEntry
	getErr  error
	setErr  error
	hits    int
}

type cacheEntry struct {
	m     account.Metrics
	setAt time.Time
}

func newFakeCache(ttl time.Duration) *fakeCache {
	return &fakeCache{ttl: ttl, entries: map[uuid.UUID]cacheEntry{}}
}

func (f *fakeCache) Get(_ context.Context, accountID uuid.UUID) (account.Metrics, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return account.Metrics{}, false, f.getErr
	}
	entry, ok := f.entries[accountID]
	if !ok {
		return account.Metrics{}, false, nil
	}
	if f.ttl > 0 && time.Since(entry.setAt) >= f.ttl {
		delete(f.entries, accountID)
		return account.Metrics{}, false, nil
	}
	f.hits++
	return entry.m, true, nil
}

func (f *fakeCache) Set(_ context.Context, accountID uuid.UUID, m account.Metrics) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return f.setErr
	}
	f.entries[accountID] = cacheEntry{m: m, setAt: time.Now()}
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
