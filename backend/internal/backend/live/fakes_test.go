package live_test

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/live"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
)

// fakeStore is the live.Store over in-memory slices, with the control
// mutations applied in place.
type fakeStore struct {
	mu         sync.Mutex
	strategies []live.Strategy
	pnl        map[uuid.UUID][]live.PnlPoint
	positions  []live.Position
	entries    []live.JournalEntry
}

func newFakeStore() *fakeStore {
	return &fakeStore{pnl: map[uuid.UUID][]live.PnlPoint{}}
}

func (f *fakeStore) ListStrategies(_ context.Context, userID uuid.UUID) ([]live.Strategy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []live.Strategy{}
	for _, s := range f.strategies {
		if s.UserID == userID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeStore) ActiveStrategies(_ context.Context, userID uuid.UUID) ([]live.Strategy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []live.Strategy{}
	for _, s := range f.strategies {
		if s.UserID == userID && (s.Status == "running" || s.Status == "paused") {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeStore) find(userID, id uuid.UUID) int {
	for i, s := range f.strategies {
		if s.ID == id && s.UserID == userID {
			return i
		}
	}
	return -1
}

func (f *fakeStore) Strategy(_ context.Context, userID, id uuid.UUID) (live.Strategy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := f.find(userID, id); i >= 0 {
		return f.strategies[i], nil
	}
	return live.Strategy{}, live.ErrNotFound
}

func (f *fakeStore) PauseStrategy(ctx context.Context, userID, id uuid.UUID) (live.Strategy, error) {
	return f.mutate(ctx, userID, id, func(s *live.Strategy) { s.Paused, s.Status = true, "paused" })
}

func (f *fakeStore) ResumeStrategy(ctx context.Context, userID, id uuid.UUID) (live.Strategy, error) {
	return f.mutate(ctx, userID, id, func(s *live.Strategy) { s.Paused, s.Status = false, "running" })
}

func (f *fakeStore) RestartStrategy(ctx context.Context, userID, id uuid.UUID) (live.Strategy, error) {
	return f.mutate(ctx, userID, id, func(s *live.Strategy) {
		s.Error, s.RequiresManual, s.Paused, s.Status = nil, false, false, "running"
		heartbeat := time.Now().UTC()
		s.HeartbeatAt = &heartbeat
	})
}

func (f *fakeStore) mutate(_ context.Context, userID, id uuid.UUID, apply func(*live.Strategy)) (live.Strategy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.find(userID, id)
	if i < 0 {
		return live.Strategy{}, live.ErrNotFound
	}
	apply(&f.strategies[i])
	return f.strategies[i], nil
}

func (f *fakeStore) SetInstruments(ctx context.Context, userID, id uuid.UUID, instruments []live.Instrument) (live.Strategy, error) {
	return f.mutate(ctx, userID, id, func(s *live.Strategy) { s.Instruments = instruments })
}

func (f *fakeStore) PnlPoints(_ context.Context, ids []uuid.UUID, limit int) (map[uuid.UUID][]live.PnlPoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[uuid.UUID][]live.PnlPoint{}
	for _, id := range ids {
		points := f.pnl[id]
		if len(points) > limit {
			points = points[len(points)-limit:]
		}
		out[id] = points
	}
	return out, nil
}

func (f *fakeStore) ListPositions(_ context.Context, userID uuid.UUID) ([]live.Position, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []live.Position{}
	for _, p := range f.positions {
		if p.StrategyID == nil {
			continue
		}
		if i := f.find(userID, *p.StrategyID); i >= 0 {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeStore) Journal(_ context.Context, filter live.JournalFilter) ([]live.JournalEntry, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	matched := []live.JournalEntry{}
	for _, e := range f.entries {
		if filter.UserID != nil {
			// Mirrors the SQL: strategy_id IN (SELECT id FROM strategy_runtime WHERE user_id = ...).
			if e.StrategyID == nil || f.find(*filter.UserID, *e.StrategyID) < 0 {
				continue
			}
		}
		if filter.Kind != nil && e.Kind != *filter.Kind {
			continue
		}
		if filter.From != nil && e.CreatedAt.Before(*filter.From) {
			continue
		}
		if filter.To != nil && !e.CreatedAt.Before(*filter.To) {
			continue
		}
		matched = append(matched, e)
	}
	total := len(matched)
	if filter.Offset >= len(matched) {
		return []live.JournalEntry{}, total, nil
	}
	end := filter.Offset + filter.Limit
	if end > len(matched) {
		end = len(matched)
	}
	return matched[filter.Offset:end], total, nil
}

// fakeHot is the market.Hot over a mutable snapshot map.
type fakeHot struct {
	mu    sync.Mutex
	snap  map[string]market.OpenSnapshot
	erred error
}

func newFakeHot() *fakeHot {
	return &fakeHot{snap: map[string]market.OpenSnapshot{}}
}

func (f *fakeHot) OpenSnapshot(_ context.Context, symbol string) (market.OpenSnapshot, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.erred != nil {
		return market.OpenSnapshot{}, false, f.erred
	}
	snapshot, ok := f.snap[symbol]
	return snapshot, ok, nil
}

func (f *fakeHot) LastHotBar(_ context.Context, _ string) (market.Bar, bool, error) {
	return market.Bar{}, false, nil
}

func (f *fakeHot) HotBars(_ context.Context, _ string, _, _ time.Time) ([]market.Bar, error) {
	return nil, nil
}

func (f *fakeHot) Turnover(_ context.Context) (map[string]float64, error) {
	return map[string]float64{}, nil
}

func (f *fakeHot) CachedHours(_ context.Context, _, _ string) (market.TradingHours, bool, error) {
	return market.TradingHours{}, false, nil
}

func (f *fakeHot) SaveHours(_ context.Context, _, _ string, _ market.TradingHours, _ time.Duration) {}

// fakeCatalog is the market.Store catalog subset the validation reads.
type fakeCatalog struct {
	mu      sync.Mutex
	symbols map[string][]market.Symbol
}

func newFakeCatalog(rows ...market.Symbol) *fakeCatalog {
	catalog := &fakeCatalog{symbols: map[string][]market.Symbol{}}
	for _, row := range rows {
		catalog.symbols[row.Symbol] = append(catalog.symbols[row.Symbol], row)
	}
	return catalog
}

func (f *fakeCatalog) SymbolsByName(_ context.Context, symbol string) ([]market.Symbol, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.symbols[symbol], nil
}

func (f *fakeCatalog) ListSymbols(_ context.Context, _ bool) ([]market.Symbol, error) {
	return nil, nil
}

func (f *fakeCatalog) Turnover7d(_ context.Context) (map[string]float64, error) {
	return map[string]float64{}, nil
}

func (f *fakeCatalog) ExchangeCalendar(_ context.Context, _ string) (market.ExchangeCalendar, bool, error) {
	return market.ExchangeCalendar{}, false, nil
}

func (f *fakeCatalog) OneMinute(_ context.Context, _ uuid.UUID, _, _ time.Time) ([]market.Bar, error) {
	return nil, nil
}

func (f *fakeCatalog) Daily(_ context.Context, _ uuid.UUID, _, _ time.Time) ([]market.Bar, error) {
	return nil, nil
}

func (f *fakeCatalog) LastBar(_ context.Context, _ uuid.UUID, _ string) (market.Bar, bool, error) {
	return market.Bar{}, false, nil
}

// fakeRedis is the live.Redis over a quota map, with injectable
// failures.
type fakeRedis struct {
	mu        sync.Mutex
	pingErr   error
	claimErr  error
	watchOps  []map[string]int64
	slots     map[string]map[string]float64
	refreshes []string
	dropped   []string
}

func newFakeRedis() *fakeRedis {
	return &fakeRedis{slots: map[string]map[string]float64{}}
}

func (f *fakeRedis) Ping(_ context.Context) error { return f.pingErr }

func (f *fakeRedis) Watch(_ context.Context, symbols map[string]int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watchOps = append(f.watchOps, symbols)
	return nil
}

func (f *fakeRedis) ClaimQuotaSlot(_ context.Context, user string, now time.Time, ttl time.Duration, slot string, max int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimErr != nil {
		return false, f.claimErr
	}
	entries, ok := f.slots[user]
	if !ok {
		entries = map[string]float64{}
		f.slots[user] = entries
	}
	for id, expiry := range entries {
		if expiry <= float64(now.Unix()) {
			delete(entries, id)
		}
	}
	if len(entries) >= max {
		return false, nil
	}
	entries[slot] = float64(now.Add(ttl).Unix())
	return true, nil
}

func (f *fakeRedis) RefreshQuotaSlot(_ context.Context, user string, now time.Time, ttl time.Duration, slot string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshes = append(f.refreshes, user+"/"+slot)
	if entries, ok := f.slots[user]; ok {
		entries[slot] = float64(now.Add(ttl).Unix())
	}
	return nil
}

func (f *fakeRedis) DropQuotaSlot(ctx context.Context, user, slot string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropped = append(f.dropped, user+"/"+slot)
	if entries, ok := f.slots[user]; ok {
		delete(entries, slot)
	}
	return nil
}

// fakeSessions answers the session re-checks, with a revocation toggle.
type fakeSessions struct {
	mu        sync.Mutex
	revoked   bool
	users     map[string]auth.User
	infraFail error
}

func (f *fakeSessions) SessionActor(_ context.Context, token string) (auth.Actor, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.revoked {
		return auth.Actor{}, auth.ErrNotFound
	}
	if f.infraFail != nil {
		return auth.Actor{}, f.infraFail
	}
	user, ok := f.users[token]
	if !ok {
		return auth.Actor{}, auth.ErrNotFound
	}
	return auth.Actor{Kind: auth.KindSession, User: &user}, nil
}

// fakeAccounts answers the primary account and one summary.
type fakeAccounts struct {
	primary   providers.Account
	found     bool
	summary   account.Summary
	summaryOK bool
}

func (f *fakeAccounts) PrimaryAccount(_ context.Context, _ auth.Actor) (providers.Account, bool, error) {
	return f.primary, f.found, nil
}

func (f *fakeAccounts) Summary(_ context.Context, _ auth.Actor, _ uuid.UUID) (account.Summary, error) {
	if !f.summaryOK {
		return account.Summary{}, providers.ErrUnreachable
	}
	return f.summary, nil
}

// fakeAuthStore serves the real auth middleware with in-memory users and
// sessions, keyed by token hash.
type fakeAuthStore struct {
	mu       sync.Mutex
	users    []auth.User
	sessions map[string]auth.Session
	tokens   map[string]auth.ServiceToken
}

func newFakeAuthStore() *fakeAuthStore {
	return &fakeAuthStore{sessions: map[string]auth.Session{}, tokens: map[string]auth.ServiceToken{}}
}

func (f *fakeAuthStore) UpsertUser(_ context.Context, _ string, _ auth.OAuthProfile) (auth.User, error) {
	return auth.User{}, nil
}

func (f *fakeAuthStore) GetUser(_ context.Context, id uuid.UUID) (auth.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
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
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions[session.TokenHash] = session
	return nil
}

func (f *fakeAuthStore) SessionUser(_ context.Context, tokenHash string) (auth.Session, auth.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	session, ok := f.sessions[tokenHash]
	if !ok || session.RevokedAt != nil || !session.ExpiresAt.After(time.Now()) {
		return auth.Session{}, auth.User{}, auth.ErrNotFound
	}
	for _, u := range f.users {
		if u.ID == session.UserID {
			return session, u, nil
		}
	}
	return auth.Session{}, auth.User{}, auth.ErrNotFound
}

func (f *fakeAuthStore) RevokeSession(_ context.Context, tokenHash string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	session, ok := f.sessions[tokenHash]
	if ok {
		now := time.Now()
		session.RevokedAt = &now
		f.sessions[tokenHash] = session
	}
	return nil
}

func (f *fakeAuthStore) ServiceTokenByHash(_ context.Context, hash string) (auth.ServiceToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.tokens[hash]; ok {
		return t, nil
	}
	return auth.ServiceToken{}, auth.ErrNotFound
}
