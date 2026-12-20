package live_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/live"
)

func TestLiveRoleMatrix(t *testing.T) {
	f := newFixture(t)

	resp, cancel := f.streamProbe(t, researcherToken, "?symbols=SBER")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("researcher LiveStream %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
		t.Fatalf("content type %q", got)
	}
	cancel()

	for _, target := range []string{"/api/FetchLiveState", "/api/FetchLiveJournal"} {
		rec := f.request(t, http.MethodGet, target, nil, withCookie(researcherToken))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("researcher %s %d, want 403", target, rec.Code)
		}
	}
	for _, target := range []string{
		"/api/PauseLiveStrategy", "/api/ResumeLiveStrategy",
		"/api/RestartLiveStrategy", "/api/SetLiveStrategyInstruments",
	} {
		rec := f.request(t, http.MethodPost, target, strategyBody(f.strategy.ID), withCookie(researcherToken))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("researcher %s %d, want 403", target, rec.Code)
		}
	}

	bearerTargets := []struct {
		method, target string
	}{
		{http.MethodGet, "/api/LiveStream"},
		{http.MethodGet, "/api/FetchLiveState"},
		{http.MethodGet, "/api/FetchLiveJournal"},
		{http.MethodPost, "/api/PauseLiveStrategy"},
		{http.MethodPost, "/api/ResumeLiveStrategy"},
		{http.MethodPost, "/api/RestartLiveStrategy"},
		{http.MethodPost, "/api/SetLiveStrategyInstruments"},
	}
	for _, target := range bearerTargets {
		rec := f.request(t, target.method, target.target, strategyBody(f.strategy.ID), withBearer(bearerToken))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("bearer %s %s %d, want 403", target.method, target.target, rec.Code)
		}
	}

	for _, target := range []string{
		"/api/LiveStream?symbols=SBER", "/api/FetchLiveState", "/api/FetchLiveJournal",
	} {
		rec := f.request(t, http.MethodGet, target, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s %d, want 401", target, rec.Code)
		}
		if strings.Contains(target, "LiveStream") {
			if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Fatalf("anonymous LiveStream WWW-Authenticate %q", got)
			}
			if got := rec.Header().Get("Set-Cookie"); !strings.Contains(got, "bt_session=") || !strings.Contains(got, "Max-Age=0") {
				t.Fatalf("anonymous LiveStream Set-Cookie %q", got)
			}
		}
	}

	for _, target := range []string{"/api/FetchLiveState", "/api/FetchLiveJournal"} {
		rec := f.request(t, http.MethodGet, target, nil, withCookie(adminToken))
		if rec.Code != http.StatusOK {
			t.Fatalf("admin %s %d, want 200", target, rec.Code)
		}
	}
}

func TestLiveStreamPreChecks(t *testing.T) {
	t.Run("unknown symbol", func(t *testing.T) {
		f := newFixture(t)
		rec := f.request(t, http.MethodGet, "/api/LiveStream?symbols=NOPE", nil, withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("unknown symbol %d, want 422", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "NOPE") {
			t.Fatalf("422 detail misses the symbol: %s", rec.Body.String())
		}
	})

	t.Run("inactive symbol", func(t *testing.T) {
		f := newFixture(t)
		rec := f.request(t, http.MethodGet, "/api/LiveStream?symbols=OLD", nil, withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("inactive symbol %d, want 422", rec.Code)
		}
	})

	t.Run("ambiguous symbol", func(t *testing.T) {
		f := newFixture(t)
		rec := f.request(t, http.MethodGet, "/api/LiveStream?symbols=DUP", nil, withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("ambiguous symbol %d, want 422", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "MOEX") || !strings.Contains(rec.Body.String(), "SPB") {
			t.Fatalf("422 detail must name both exchanges: %s", rec.Body.String())
		}
	})

	t.Run("over the symbol cap", func(t *testing.T) {
		f := newFixture(t)
		symbols := []string{}
		for i := 0; i < 21; i++ {
			symbols = append(symbols, "SBER")
		}
		rec := f.request(t, http.MethodGet, "/api/LiveStream?symbols="+strings.Join(symbols, ","), nil, withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("21 symbols %d, want 422", rec.Code)
		}
	})

	t.Run("quota", func(t *testing.T) {
		f := newFixture(t)
		for i := 0; i < 2; i++ {
			if _, err := f.svc.OpenStream(t.Context(), f.traderActor(), traderToken, "SBER"); err != nil {
				t.Fatalf("stream %d: %v", i, err)
			}
		}
		if _, err := f.svc.OpenStream(t.Context(), f.traderActor(), traderToken, "SBER"); !errors.Is(err, live.ErrQuotaExhausted) {
			t.Fatalf("third stream %v, want ErrQuotaExhausted", err)
		}
		rec := f.request(t, http.MethodGet, "/api/LiveStream?symbols=SBER", nil, withCookie(traderToken))
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("third stream %d, want 429", rec.Code)
		}
		if got := rec.Header().Get("Retry-After"); got != "5" {
			t.Fatalf("Retry-After %q, want 5", got)
		}
	})

	t.Run("redis down", func(t *testing.T) {
		f := newFixture(t)
		f.redis.pingErr = errRedisDown
		rec := f.request(t, http.MethodGet, "/api/LiveStream?symbols=SBER", nil, withCookie(traderToken))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("redis down %d, want 503", rec.Code)
		}
	})

	t.Run("empty symbols falls back to strategies", func(t *testing.T) {
		f := newFixture(t)
		f.hot.snap["SBER"] = snapshotAt("2026-12-03T10:17:00Z", 10, 12, 9, 11, 10, "2026-12-03T10:17:43Z", false)
		frames := f.collect(t, traderToken, "", 150*time.Millisecond)
		if len(frames) == 0 || frames[0].event != "bar" || !strings.Contains(frames[0].data, `"symbol":"SBER"`) {
			t.Fatalf("strategy fallback streamed %v", frames)
		}
	})

	t.Run("invalid symbols query", func(t *testing.T) {
		f := newFixture(t)
		rec := f.request(t, http.MethodGet, "/api/LiveStream?symbols=SBER,,GAZP", nil, withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("empty ticker %d, want 422", rec.Code)
		}
	})
}

// traderActor builds the session actor the service entry points expect,
// pinned to the fixture's trader so quota keys line up.
func (f *fixture) traderActor() auth.Actor {
	return auth.Actor{Kind: auth.KindSession, User: &auth.User{ID: f.traderID, Role: "trader", IsAllowed: true}}
}

var errRedisDown = errStatic("redis down")

type errStatic string

func (e errStatic) Error() string { return string(e) }

func TestLiveState(t *testing.T) {
	f := newFixture(t)

	t.Run("empty showcase", func(t *testing.T) {
		rec := f.request(t, http.MethodGet, "/api/FetchLiveState", nil, withCookie(adminToken))
		if rec.Code != http.StatusOK {
			t.Fatalf("empty state %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{`"strategies":[]`, `"positions":[]`, `"account":null`} {
			if !strings.Contains(body, want) {
				t.Fatalf("empty state misses %s: %s", want, body)
			}
		}
	})

	t.Run("strategy card with history and positions", func(t *testing.T) {
		f.store.pnl[f.strategy.ID] = []live.PnlPoint{
			{At: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), PnlPct: 1.5},
		}
		strategyID := f.strategy.ID
		f.store.positions = []live.Position{{
			ID: uuid.New(), Status: "open", Symbol: "SBER", StrategyID: &strategyID,
			StrategyName: "Breakout", Side: "long", Qty: 10, EntryPrice: 100,
			CurrentPrice: floatPtr(101), Pnl: floatPtr(10), StopLoss: floatPtr(90),
			OpenedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		}}
		rec := f.request(t, http.MethodGet, "/api/FetchLiveState", nil, withCookie(traderToken))
		if rec.Code != http.StatusOK {
			t.Fatalf("state %d", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			`"name":"Breakout"`, `"status":"running"`, `"instruments":[{"symbol":"SBER","timeframe":null}]`,
			`"pnl_pct":1.5`, `"entry_price":100`, `"side":"long"`, `"strategy_name":"Breakout"`,
			`"current_price":101`, `"stop_loss":90`, `"requires_manual":false`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("state misses %s: %s", want, body)
			}
		}
	})

	t.Run("history capped at 100 points", func(t *testing.T) {
		points := []live.PnlPoint{}
		for i := 0; i < 150; i++ {
			points = append(points, live.PnlPoint{At: time.Unix(int64(i), 0), PnlPct: float64(i)})
		}
		f.store.pnl[f.strategy.ID] = points
		rec := f.request(t, http.MethodGet, "/api/FetchLiveState", nil, withCookie(traderToken))
		if rec.Code != http.StatusOK {
			t.Fatalf("state %d", rec.Code)
		}
		if got := strings.Count(rec.Body.String(), `"pnl_pct"`); got != 100 {
			t.Fatalf("history points %d, want 100", got)
		}
	})

	t.Run("account summary present", func(t *testing.T) {
		f.accounts.found = true
		f.accounts.summaryOK = true
		f.accounts.summary = account.Summary{AccountID: "acc-1", Provider: "finam", Label: "Основной", Currency: "RUB"}
		rec := f.request(t, http.MethodGet, "/api/FetchLiveState", nil, withCookie(traderToken))
		if rec.Code != http.StatusOK {
			t.Fatalf("state %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"account_id":"acc-1"`) {
			t.Fatalf("account card missing: %s", rec.Body.String())
		}
	})

	t.Run("account degraded to null on provider failure", func(t *testing.T) {
		f.accounts.found = true
		f.accounts.summaryOK = false
		rec := f.request(t, http.MethodGet, "/api/FetchLiveState", nil, withCookie(traderToken))
		if rec.Code != http.StatusOK {
			t.Fatalf("state %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"account":null`) {
			t.Fatalf("account must degrade to null: %s", rec.Body.String())
		}
	})

	t.Run("researcher owns no strategies", func(t *testing.T) {
		rec := f.request(t, http.MethodGet, "/api/FetchLiveState", nil, withCookie(trader2Token))
		if rec.Code != http.StatusOK {
			t.Fatalf("state %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"strategies":[]`) {
			t.Fatalf("other user's strategies leaked: %s", rec.Body.String())
		}
	})
}

func strPtr(s string) *string { return &s }

func floatPtr(v float64) *float64 { return &v }

func TestLiveJournal(t *testing.T) {
	f := newFixture(t)
	strategyID := f.strategy.ID
	// A second trader's running strategy: its journal entries must never
	// reach the first trader's page.
	trader2 := f.sessions.users[trader2Token]
	foreign := live.Strategy{
		ID: uuid.New(), UserID: trader2.ID, Name: "Foreign", Status: "running",
		Instruments: []live.Instrument{{Symbol: "GAZP"}},
	}
	f.store.strategies = append(f.store.strategies, foreign)
	f.store.entries = []live.JournalEntry{
		{ID: 1, Kind: "event", StrategyID: &strategyID, Symbol: strPtr("SBER"), Message: "старт", CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
		{ID: 2, Kind: "order", StrategyID: &strategyID, Message: "заявка", CreatedAt: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)},
		{ID: 3, Kind: "closed", StrategyID: &strategyID, Message: "закрытие", CreatedAt: time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)},
		{ID: 4, Kind: "event", StrategyID: &strategyID, Message: "новее", CreatedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)},
		{ID: 5, Kind: "event", StrategyID: &foreign.ID, Symbol: strPtr("GAZP"), Message: "чужая запись", CreatedAt: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)},
		{ID: 6, Kind: "order", StrategyID: nil, Symbol: strPtr("SBER"), Message: "без стратегии", CreatedAt: time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC)},
	}

	rec := f.request(t, http.MethodGet, "/api/FetchLiveJournal", nil, withCookie(traderToken))
	if rec.Code != http.StatusOK {
		t.Fatalf("journal %d", rec.Code)
	}
	if strings.Count(rec.Body.String(), `"kind":`) != 4 || !strings.Contains(rec.Body.String(), `"total":4`) {
		t.Fatalf("journal default page wrong: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "чужая запись") || strings.Contains(rec.Body.String(), "без стратегии") {
		t.Fatalf("journal leaked a foreign or unattributed entry: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"id":"`) {
		t.Fatalf("journal ids must be numeric: %s", rec.Body.String())
	}

	rec = f.request(t, http.MethodGet, "/api/FetchLiveJournal?kind=order", nil, withCookie(traderToken))
	if rec.Code != http.StatusOK || strings.Count(rec.Body.String(), `"kind":"order"`) != 1 {
		t.Fatalf("kind filter wrong: %s", rec.Body.String())
	}

	// The other trader's page holds exactly their own entry.
	rec = f.request(t, http.MethodGet, "/api/FetchLiveJournal", nil, withCookie(trader2Token))
	if rec.Code != http.StatusOK {
		t.Fatalf("second trader journal %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "чужая запись") || strings.Contains(rec.Body.String(), "старт") ||
		strings.Count(rec.Body.String(), `"kind":`) != 1 {
		t.Fatalf("second trader journal page wrong: %s", rec.Body.String())
	}

	rec = f.request(t, http.MethodGet, "/api/FetchLiveJournal?date_from=2026-12-02&date_to=2026-12-02&offset=1&limit=1", nil, withCookie(traderToken))
	if rec.Code != http.StatusOK {
		t.Fatalf("date filter %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"message":"закрытие"`) || strings.Count(rec.Body.String(), `"kind":`) != 1 {
		t.Fatalf("date filter page wrong: %s", rec.Body.String())
	}

	rec = f.request(t, http.MethodGet, "/api/FetchLiveJournal?date_from=2027-01-01", nil, withCookie(traderToken))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"entries":[]`) {
		t.Fatalf("empty journal must stay an array: %s", rec.Body.String())
	}

	for _, bad := range []string{
		"kind=bogus", "limit=0", "limit=501", "limit=x", "offset=-1", "offset=y",
		"date_from=2026-13-01", "date_to=yesterday",
	} {
		rec := f.request(t, http.MethodGet, "/api/FetchLiveJournal?"+bad, nil, withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad filter %s gave %d, want 422", bad, rec.Code)
		}
	}
}

func TestLiveControls(t *testing.T) {
	f := newFixture(t)

	t.Run("pause, resume, restart mutate and return the card", func(t *testing.T) {
		errorText := "worker crashed"
		f.store.strategies[0].Error = &errorText
		f.store.strategies[0].RequiresManual = true
		f.store.strategies[0].Status = "stopped"

		rec := f.request(t, http.MethodPost, "/api/PauseLiveStrategy", strategyBody(f.strategy.ID), withCookie(traderToken))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"paused"`) {
			t.Fatalf("pause %d %s", rec.Code, rec.Body.String())
		}

		rec = f.request(t, http.MethodPost, "/api/ResumeLiveStrategy", strategyBody(f.strategy.ID), withCookie(traderToken))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"running"`) {
			t.Fatalf("resume %d %s", rec.Code, rec.Body.String())
		}

		rec = f.request(t, http.MethodPost, "/api/RestartLiveStrategy", strategyBody(f.strategy.ID), withCookie(traderToken))
		if rec.Code != http.StatusOK {
			t.Fatalf("restart %d", rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, "worker crashed") {
			t.Fatalf("restart must clear the error: %s", body)
		}
		if !strings.Contains(body, `"status":"running"`) || !strings.Contains(body, `"requires_manual":false`) {
			t.Fatalf("restart card wrong: %s", body)
		}
		if f.store.strategies[0].HeartbeatAt == nil {
			t.Fatalf("restart must refresh the heartbeat")
		}
	})

	t.Run("foreign and unknown strategy answers 404", func(t *testing.T) {
		rec := f.request(t, http.MethodPost, "/api/PauseLiveStrategy", strategyBody(f.strategy.ID), withCookie(trader2Token))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("foreign pause %d, want 404", rec.Code)
		}
		rec = f.request(t, http.MethodPost, "/api/ResumeLiveStrategy", strategyBody(uuid.New()), withCookie(traderToken))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("unknown resume %d, want 404", rec.Code)
		}
	})

	t.Run("bad body answers 400 or 422", func(t *testing.T) {
		rec := f.request(t, http.MethodPost, "/api/PauseLiveStrategy", []byte(`{"strategy_id":"not-a-uuid"}`), withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad uuid %d, want 422", rec.Code)
		}
		rec = f.request(t, http.MethodPost, "/api/PauseLiveStrategy", []byte(`not json`), withCookie(traderToken))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("broken body %d, want 400", rec.Code)
		}
		rec = f.request(t, http.MethodPost, "/api/PauseLiveStrategy", []byte(`{}`), withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("missing strategy_id %d, want 422", rec.Code)
		}
	})
}

func TestLiveSetInstruments(t *testing.T) {
	f := newFixture(t)

	t.Run("validates activity and canonicalizes the exchange", func(t *testing.T) {
		rec := f.request(t, http.MethodPost, "/api/SetLiveStrategyInstruments",
			[]byte(`{"strategy_id":"`+f.strategy.ID.String()+`","instruments":[{"symbol":"GAZP","exchange":"moex"}]}`),
			withCookie(traderToken))
		if rec.Code != http.StatusOK {
			t.Fatalf("set instruments %d %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"instruments":[{"symbol":"GAZP","timeframe":null}]`) {
			t.Fatalf("card instruments wrong: %s", rec.Body.String())
		}
		if got := f.store.strategies[0].Instruments; len(got) != 1 || got[0].Symbol != "GAZP" {
			t.Fatalf("stored instruments %+v", got)
		}
	})

	t.Run("dedups by symbol", func(t *testing.T) {
		rec := f.request(t, http.MethodPost, "/api/SetLiveStrategyInstruments",
			[]byte(`{"strategy_id":"`+f.strategy.ID.String()+`","instruments":[{"symbol":"SBER"},{"symbol":"SBER"}]}`),
			withCookie(traderToken))
		if rec.Code != http.StatusOK {
			t.Fatalf("dedup set %d", rec.Code)
		}
		if got := f.store.strategies[0].Instruments; len(got) != 1 {
			t.Fatalf("stored instruments %+v", got)
		}
	})

	t.Run("rejects unknown, inactive, ambiguous, and capped sets", func(t *testing.T) {
		rec := f.request(t, http.MethodPost, "/api/SetLiveStrategyInstruments",
			[]byte(`{"strategy_id":"`+f.strategy.ID.String()+`","instruments":[{"symbol":"NOPE"}]}`),
			withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("unknown instrument %d, want 422", rec.Code)
		}
		rec = f.request(t, http.MethodPost, "/api/SetLiveStrategyInstruments",
			[]byte(`{"strategy_id":"`+f.strategy.ID.String()+`","instruments":[{"symbol":"OLD"}]}`),
			withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("inactive instrument %d, want 422", rec.Code)
		}
		rec = f.request(t, http.MethodPost, "/api/SetLiveStrategyInstruments",
			[]byte(`{"strategy_id":"`+f.strategy.ID.String()+`","instruments":[{"symbol":"DUP"}]}`),
			withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "SPB") {
			t.Fatalf("ambiguous instrument %d %s", rec.Code, rec.Body.String())
		}
		rec = f.request(t, http.MethodPost, "/api/SetLiveStrategyInstruments",
			[]byte(`{"strategy_id":"`+f.strategy.ID.String()+`","instruments":[{"symbol":"SBER","exchange":"NOPE"}]}`),
			withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("unknown exchange %d, want 422", rec.Code)
		}

		instruments := []string{}
		for i := 0; i < 21; i++ {
			instruments = append(instruments, `{"symbol":"SBER"}`)
		}
		rec = f.request(t, http.MethodPost, "/api/SetLiveStrategyInstruments",
			[]byte(`{"strategy_id":"`+f.strategy.ID.String()+`","instruments":[`+strings.Join(instruments, ",")+`]}`),
			withCookie(traderToken))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("21 instruments %d, want 422", rec.Code)
		}
	})

	t.Run("foreign strategy answers 404", func(t *testing.T) {
		rec := f.request(t, http.MethodPost, "/api/SetLiveStrategyInstruments",
			[]byte(`{"strategy_id":"`+uuid.New().String()+`","instruments":[]}`),
			withCookie(trader2Token))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("foreign set %d, want 404", rec.Code)
		}
	})

	t.Run("empty set replaces", func(t *testing.T) {
		rec := f.request(t, http.MethodPost, "/api/SetLiveStrategyInstruments",
			[]byte(`{"strategy_id":"`+f.strategy.ID.String()+`","instruments":[]}`),
			withCookie(traderToken))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"instruments":[]`) {
			t.Fatalf("empty set %d %s", rec.Code, rec.Body.String())
		}
	})
}
