package market_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
)

const (
	researcherCookieToken = "market-researcher-cookie-012345"
	scopedBearerToken     = "svc-market-token-0123456789abc"
	emptyScopeBearerToken = "svc-empty-token-0123456789abc"
)

// fixedClock sits late on Monday 2026-12-07 UTC, which is already early
// Tuesday 2026-12-08 in Moscow.
var fixedClock = func() time.Time { return time.Date(2026, 12, 7, 22, 0, 0, 0, time.UTC) }

type fakeStore struct {
	symbols   []market.Symbol
	calendars map[string]market.ExchangeCalendar
	minutes   map[uuid.UUID][]market.Bar
	dailies   map[uuid.UUID][]market.Bar
	turnover  map[string]float64
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		minutes:   map[uuid.UUID][]market.Bar{},
		dailies:   map[uuid.UUID][]market.Bar{},
		calendars: map[string]market.ExchangeCalendar{},
		turnover:  map[string]float64{},
	}
}

func (f *fakeStore) addSymbol(exchange, name string, active bool) market.Symbol {
	symbol := market.Symbol{ID: uuid.New(), Exchange: exchange, Symbol: name, IsActive: active}
	f.symbols = append(f.symbols, symbol)
	return symbol
}

func (f *fakeStore) addMinute(symbolID uuid.UUID, at time.Time, open, high, low, close, volume float64) {
	f.minutes[symbolID] = append(f.minutes[symbolID], market.Bar{
		Datetime: at, Open: open, High: high, Low: low, Close: close, Volume: volume,
	})
}

func (f *fakeStore) addDaily(symbolID uuid.UUID, at time.Time, volume float64) {
	f.dailies[symbolID] = append(f.dailies[symbolID], market.Bar{
		Datetime: at, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: volume,
	})
}

func (f *fakeStore) ListSymbols(_ context.Context, includeInactive bool) ([]market.Symbol, error) {
	out := []market.Symbol{}
	for _, symbol := range f.symbols {
		if includeInactive || symbol.IsActive {
			out = append(out, symbol)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Exchange != out[j].Exchange {
			return out[i].Exchange < out[j].Exchange
		}
		return out[i].Symbol < out[j].Symbol
	})
	return out, nil
}

func (f *fakeStore) SymbolsByName(_ context.Context, name string) ([]market.Symbol, error) {
	out := []market.Symbol{}
	for _, symbol := range f.symbols {
		if symbol.Symbol == name {
			out = append(out, symbol)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Exchange < out[j].Exchange })
	return out, nil
}

func (f *fakeStore) Turnover7d(_ context.Context) (map[string]float64, error) {
	return f.turnover, nil
}

func (f *fakeStore) ExchangeCalendar(_ context.Context, exchange string) (market.ExchangeCalendar, bool, error) {
	calendar, ok := f.calendars[exchange]
	return calendar, ok, nil
}

func (f *fakeStore) bars(interval string, symbolID uuid.UUID) []market.Bar {
	if interval == "1D" {
		return f.dailies[symbolID]
	}
	return f.minutes[symbolID]
}

func (f *fakeStore) OneMinute(_ context.Context, symbolID uuid.UUID, from, to time.Time) ([]market.Bar, error) {
	return barsWithin(f.minutes[symbolID], from, to), nil
}

func (f *fakeStore) Daily(_ context.Context, symbolID uuid.UUID, from, to time.Time) ([]market.Bar, error) {
	return barsWithin(f.dailies[symbolID], from, to), nil
}

func (f *fakeStore) LastBar(_ context.Context, symbolID uuid.UUID, interval string) (market.Bar, bool, error) {
	bars := f.bars(interval, symbolID)
	if len(bars) == 0 {
		return market.Bar{}, false, nil
	}
	newest := bars[0]
	for _, bar := range bars[1:] {
		if bar.Datetime.After(newest.Datetime) {
			newest = bar
		}
	}
	return newest, true, nil
}

func barsWithin(bars []market.Bar, from, to time.Time) []market.Bar {
	out := []market.Bar{}
	for _, bar := range bars {
		if !bar.Datetime.Before(from) && !bar.Datetime.After(to) {
			out = append(out, bar)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Datetime.Before(out[j].Datetime) })
	return out
}

type fakeHot struct {
	fail      bool
	snapshots map[string]*marketSnapshot
	last      map[string]market.Bar
	bars      map[string][]market.Bar
	turnover  map[string]float64
	hours     map[string]market.TradingHours
	saved     map[string]market.TradingHours
}

func newFakeHot() *fakeHot {
	return &fakeHot{
		snapshots: map[string]*marketSnapshot{},
		last:      map[string]market.Bar{},
		bars:      map[string][]market.Bar{},
		turnover:  map[string]float64{},
		hours:     map[string]market.TradingHours{},
		saved:     map[string]market.TradingHours{},
	}
}

func (f *fakeHot) OpenSnapshot(_ context.Context, symbol string) (market.OpenSnapshot, bool, error) {
	snapshot, ok := f.snapshots[symbol]
	if f.fail || !ok {
		return market.OpenSnapshot{}, false, fmt.Errorf("redis down")
	}
	return *snapshot, true, nil
}

func (f *fakeHot) LastHotBar(_ context.Context, symbol string) (market.Bar, bool, error) {
	bar, ok := f.last[symbol]
	if f.fail || !ok {
		return market.Bar{}, false, fmt.Errorf("redis down")
	}
	return bar, true, nil
}

func (f *fakeHot) HotBars(_ context.Context, symbol string, from, to time.Time) ([]market.Bar, error) {
	if f.fail {
		return nil, fmt.Errorf("redis down")
	}
	return barsWithin(f.bars[symbol], from, to), nil
}

func (f *fakeHot) Turnover(_ context.Context) (map[string]float64, error) {
	if f.fail {
		return nil, fmt.Errorf("redis down")
	}
	return f.turnover, nil
}

func (f *fakeHot) CachedHours(_ context.Context, exchange, date string) (market.TradingHours, bool, error) {
	if f.fail {
		return market.TradingHours{}, false, fmt.Errorf("redis down")
	}
	hours, ok := f.hours[exchange+":"+date]
	return hours, ok, nil
}

func (f *fakeHot) SaveHours(_ context.Context, exchange, date string, hours market.TradingHours, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	f.saved[exchange+":"+date] = hours
}

// moexCalendar mirrors the e2e seed: weekdays 10:00-18:40 local, a
// Saturday special, a New Year holiday.
func moexCalendar() market.ExchangeCalendar {
	grid := map[int][]market.SessionWindow{}
	for weekday := 1; weekday <= 5; weekday++ {
		grid[weekday] = []market.SessionWindow{{Start: 10 * time.Hour, End: 18*time.Hour + 40*time.Minute}}
	}
	return market.ExchangeCalendar{
		Code:     "MOEX",
		Location: msk,
		Grid:     grid,
		Specials: map[string]market.SpecialDay{
			"2026-12-05": {Windows: []market.SessionWindow{{Start: 10 * time.Hour, End: 14 * time.Hour}}},
		},
		Holidays: map[string]market.Holiday{
			"2026-12-31": {Name: ptr("Новый год")},
		},
	}
}

func spbCalendar() market.ExchangeCalendar {
	return market.ExchangeCalendar{
		Code:     "SPB",
		Location: msk,
		Grid: map[int][]market.SessionWindow{
			1: {{Start: 22 * time.Hour, End: 2 * time.Hour}},
		},
	}
}

func cryptoCalendar() market.ExchangeCalendar {
	return market.ExchangeCalendar{Code: "CRYPTO", Location: time.UTC, Is24x7: true}
}

func ptr[T any](value T) *T { return &value }

func seedMarketWorld(store *fakeStore) {
	store.calendars["MOEX"] = moexCalendar()
	store.calendars["SPB"] = spbCalendar()
	store.calendars["CRYPTO"] = cryptoCalendar()
	store.addSymbol("CRYPTO", "BTCUSDT", true)
	store.addSymbol("MOEX", "OLD", false)
	store.addSymbol("MOEX", "GAZP", true)
	spb := store.addSymbol("SPB", "SBER", true)
	sber := store.addSymbol("MOEX", "SBER", true)

	for i := range 10 {
		at := time.Date(2026, 12, 4, 7, i, 0, 0, time.UTC)
		store.addMinute(sber.ID, at, float64(i), float64(i)+0.5, float64(i)-0.5, float64(i), float64(i+1))
	}
	store.addDaily(sber.ID, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), 100)
	store.addDaily(sber.ID, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), 120)
	store.addMinute(spb.ID, time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC), 1, 2, 0.5, 1.5, 7)
}

func newMarketServer(store *fakeStore, hot *fakeHot) http.Handler {
	authStore := newFakeAuthStore()
	seedAuthUser(authStore, "watcher", "researcher", researcherCookieToken)
	authStore.tokens[auth.HashToken(scopedBearerToken)] = auth.ServiceToken{Label: "market", Scopes: []string{"market:read"}}
	authStore.tokens[auth.HashToken(emptyScopeBearerToken)] = auth.ServiceToken{Label: "empty"}
	service := market.NewService(store, hot).WithClock(fixedClock)
	return server.New(server.Deps{Auth: auth.NewService(authStore, nil, nil, auth.ServiceConfig{}), Market: service})
}

func doRequest(t *testing.T, handler http.Handler, target string, opts ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for _, opt := range opts {
		opt(req)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// marketBar and marketSnapshot shorten the model types in table tests.
type marketBar = market.Bar

type marketSnapshot = market.OpenSnapshot

// fakeAuthStore implements just enough of auth.Store for the market
// contract tests.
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
