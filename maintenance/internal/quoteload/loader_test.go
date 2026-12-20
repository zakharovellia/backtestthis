package quoteload_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// now is the fixed instant every loader test derives its windows from: a
// rounded minute so the candles line up with the grid.
var now = time.Date(2026, 12, 13, 21, 0, 0, 0, time.UTC)

// bybitSpec is the real Bybit interval: 1000 candles per answer, no published
// depth.
var bybitSpec = map[quoteload.Timeframe]quoteload.IntervalSpec{
	quoteload.Minute: {Name: "1", Limit: 1000},
	quoteload.Daily:  {Name: "D", Limit: 1000},
}

// hyperliquidSpec is the real Hyperliquid interval: 5000 candles per answer and
// a depth of exactly 5000 candles.
var hyperliquidSpec = map[quoteload.Timeframe]quoteload.IntervalSpec{
	quoteload.Minute: {Name: "1m", Limit: 5000,
		Depth: 5000 * time.Minute},
	quoteload.Daily: {Name: "1d", Limit: 5000,
		Depth: 5000 * 24 * time.Hour},
}

// finamSpec is the real Finam interval: 7 days of minutes and 365 days of daily
// bars, sliced by a day-wide minute page and a year-wide daily page.
var finamSpec = map[quoteload.Timeframe]quoteload.IntervalSpec{
	quoteload.Minute: {Name: "TIME_FRAME_M1", Limit: 1440, Depth: 7 * 24 * time.Hour},
	quoteload.Daily:  {Name: "TIME_FRAME_D", Limit: 366, Depth: 365 * 24 * time.Hour},
}

// windowSource builds a source that answers every window with the minute
// candles it covers, so a test can count exactly what the loader asked for.
func windowSource(provider string, spec map[quoteload.Timeframe]quoteload.IntervalSpec,
	earliest time.Time) *fakeSource {
	source := &fakeSource{
		provider:  provider,
		intervals: spec,
		resolve: func(symbol string) (quoteload.Instrument, error) {
			return quoteload.Instrument{
				Exchange: "TEST", Symbol: symbol, ExternalSymbol: symbol,
			}, nil
		},
		candles: nil,
	}
	source.candles = func(_ context.Context, req quoteload.CandlesRequest) ([]quoteload.Candle, error) {
		return candlesIn(req, earliest), nil
	}
	return source
}

// newTestLoaderAt wires a loader over the window source and a fresh store at a
// fixed clock.
func newTestLoaderAt(source *fakeSource, at time.Time) (*quoteload.Loader, *fakeStore) {
	store := newFakeStore()
	// The executor's "leave time for the final report" budget would depend on a
	// real deadline; the tests pass a context without one.
	loader := quoteload.NewLoader(source, store).WithClock(fakeClock(at)).WithBudget(0)
	return loader, store
}

// newTestLoader wires a loader at the package clock.
func newTestLoader(source *fakeSource) (*quoteload.Loader, *fakeStore) {
	return newTestLoaderAt(source, now)
}

func TestLoaderWalkStaysInsideTheRequestLimit(t *testing.T) {
	cases := map[string]struct {
		spec  map[quoteload.Timeframe]quoteload.IntervalSpec
		depth time.Duration
		want  int
	}{
		"bybit 1000-bar pages": {
			spec: bybitSpec, depth: 72 * time.Hour,
			// 4320 minutes needs five pages: 1000 + 1000 + 1000 + 1000 + 320,
			// then the daily timeframe in one page.
			want: 6,
		},
		"hyperliquid 5000-bar page": {
			spec: hyperliquidSpec, depth: 24 * time.Hour,
			// 1440 minutes fit one page, and so does the day.
			want: 2,
		},
		"finam day-wide windows": {
			spec: finamSpec, depth: 3 * 24 * time.Hour,
			// A day of minutes per request: three days of minutes, then the
			// daily timeframe in one year-wide page.
			want: 4,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			source := windowSource("test", tc.spec, now.Add(-30*24*time.Hour))
			loader, store := newTestLoader(source)
			reporter := &fakeReporter{}
			cursor, err := loader.Load(t.Context(), "AAA",
				scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: int(tc.depth.Hours() / 24)},
				nil, reporter)
			if err != nil {
				t.Fatal(err)
			}
			if cursor != nil {
				t.Errorf("cursor %+v, want the instrument finished", cursor)
			}
			requests := source.windows()
			if len(requests) != tc.want {
				t.Fatalf("requests %d, want %d", len(requests), tc.want)
			}
			for _, request := range requests {
				if count := len(candlesIn(request, now)); count > request.Limit {
					t.Errorf("window %s..%s holds %d candles above the limit %d",
						request.From, request.To, count, request.Limit)
				}
				width := time.Duration(tc.spec[request.Timeframe].Limit) * request.Timeframe.Step()
				if request.To.Sub(request.From) > width {
					t.Errorf("window %s..%s is wider than the span %s", request.From, request.To, width)
				}
			}
			// The walk starts at the newest closed bar, not at the forming one.
			if last := requests[0].To; !last.Equal(now.Add(-time.Minute)) {
				t.Errorf("first window ends %s, want the newest closed minute %s",
					last, now.Add(-time.Minute))
			}
			id := store.symbolID("test", "AAA")
			if rows := store.rows(id, quoteload.Minute); rows != int(tc.depth.Minutes()) {
				t.Errorf("stored %d minute rows, want %d", rows, int(tc.depth.Minutes()))
			}
			if rows := store.rows(id, quoteload.Daily); rows != int(tc.depth.Hours()/24) {
				t.Errorf("stored %d daily rows, want the %d-day lookback",
					rows, int(tc.depth.Hours()/24))
			}
		})
	}
}

func TestLoaderBybitDeepBackfillPagesBackwards(t *testing.T) {
	// The exchange keeps 3000 minutes: the max-mode walk asks for the newest
	// 3000 candles and stops where the answers come empty.
	source := windowSource("test", bybitSpec, now.Add(-3000*time.Minute))
	loader, store := newTestLoader(source)
	if _, err := loader.Load(t.Context(), "AAA", scheduler.QuoteParams{DepthMode: scheduler.DepthMax},
		nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	requests := source.windows()
	if len(requests) < 3 {
		t.Fatalf("requests %d, want at least three pages", len(requests))
	}
	// Every minute page after the first must end below the previous page's
	// oldest candle: the walk is strictly backward.
	var minutes []quoteload.CandlesRequest
	for _, request := range requests {
		if request.Timeframe == quoteload.Minute {
			minutes = append(minutes, request)
		}
	}
	for i := 1; i < len(minutes); i++ {
		if !minutes[i].To.Before(minutes[i-1].From) {
			t.Errorf("page %d covers %s..%s, not below the previous page %s..%s",
				i, minutes[i].From, minutes[i].To, minutes[i-1].From, minutes[i-1].To)
		}
	}
	rows := store.rows(store.symbolID("test", "AAA"), quoteload.Minute)
	if rows != 3000 {
		t.Errorf("stored %d rows, want the 3000 the exchange keeps", rows)
	}
}

func TestLoaderHyperliquidMaxIsBoundedByThePublishedDepth(t *testing.T) {
	// The exchange serves 5000 minutes; max mode must not ask for more than one
	// page, because the depth equals one full answer.
	source := windowSource("test", hyperliquidSpec, now.Add(-5000*time.Minute))
	loader, store := newTestLoader(source)
	if _, err := loader.Load(t.Context(), "AAA", scheduler.QuoteParams{DepthMode: scheduler.DepthMax},
		nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	// One page of minutes plus the one daily page the loader also walks.
	minutes := 0
	for _, request := range source.windows() {
		if request.Timeframe == quoteload.Minute {
			minutes++
		}
	}
	if minutes != 1 {
		t.Errorf("minute requests %d, want the single page the depth covers", minutes)
	}
	if rows := store.rows(store.symbolID("test", "AAA"), quoteload.Minute); rows != 5000 {
		t.Errorf("stored %d rows, want 5000", rows)
	}
}

func TestLoaderDaysModeNeverAsksOlderThanTheExchangeDepth(t *testing.T) {
	// A 30-day lookback on an exchange that publishes 7 days of minutes must ask
	// for 7 days, not 30.
	source := windowSource("test", finamSpec, now.Add(-365*24*time.Hour))
	loader, _ := newTestLoader(source)
	if _, err := loader.Load(t.Context(), "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 30},
		nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	var oldest time.Time
	for _, request := range source.windows() {
		if request.Timeframe != quoteload.Minute {
			continue
		}
		if oldest.IsZero() || request.From.Before(oldest) {
			oldest = request.From
		}
	}
	want := now.Add(-7 * 24 * time.Hour).Add(-time.Minute)
	if oldest.Before(want) {
		t.Errorf("walk asks from %s, older than the documented 7 days (%s)", oldest, want)
	}
}

func TestLoaderFillsTheFreshHeadAndTheOlderTail(t *testing.T) {
	source := windowSource("test", bybitSpec, now.Add(-30*24*time.Hour))
	loader, store := newTestLoader(source)
	id := mustEnsure(t, store, "test", "AAA")

	// The store already holds the newest hour and a deep tail: the run fills the
	// tail below the oldest stored candle and the fresh head above the newest,
	// and asks for nothing inside the stored ranges.
	head := now.Add(-30 * time.Minute)
	seed(store, id, head.Add(-time.Hour), head)
	seed(store, id, now.Add(-20*24*time.Hour), now.Add(-10*24*time.Hour))
	storedBefore := store.rows(id, quoteload.Minute)

	if _, err := loader.Load(t.Context(), "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 25},
		nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	// The fresh head is asked for first, then the older tail: nothing between
	// the stored head and the stored tail is requested.
	headRequests, tailRequests := 0, 0
	for _, request := range source.windows() {
		switch {
		case request.Timeframe != quoteload.Minute:
		case request.From.After(head.Add(-time.Minute)):
			headRequests++
		case request.To.Before(now.Add(-20 * 24 * time.Hour)):
			tailRequests++
		default:
			t.Errorf("window %s..%s asks inside the stored range", request.From, request.To)
		}
	}
	if headRequests == 0 || tailRequests == 0 {
		t.Errorf("head requests %d, tail requests %d, want both filled", headRequests, tailRequests)
	}
	rows := store.rows(id, quoteload.Minute)
	if rows <= storedBefore {
		t.Errorf("stored %d rows, want the missing ranges filled above %d", rows, storedBefore)
	}
	// The two edges are now contiguous: from the floor up to the seeded tail, and
	// from the fresh head to the newest closed candle. A hole strictly inside the
	// stored span is what a reconcile job fills, not a backfill.
	held := map[time.Time]bool{}
	for _, candle := range store.stored(id, quoteload.Minute) {
		held[candle.Time] = true
	}
	for at := now.Add(-25 * 24 * time.Hour); !at.After(now.Add(-20 * 24 * time.Hour)); at = at.Add(time.Minute) {
		if !held[at] {
			t.Fatalf("the older tail stops at %s, before the seeded range", at)
		}
	}
	for at := head.Add(time.Minute); !at.After(now.Add(-time.Minute)); at = at.Add(time.Minute) {
		if !held[at] {
			t.Fatalf("the fresh head stops at %s, before the newest closed candle", at)
		}
	}
}

func TestLoaderResumeLeavesNoGapInTheLookback(t *testing.T) {
	// The crash-resume path over a ten-day lookback: the interrupted run keeps
	// three pages and the resumed run must fill the rest contiguously, with no
	// repeated request for the span the store already holds.
	source := windowSource("test", bybitSpec, now.Add(-30*24*time.Hour))
	loader, store := newTestLoader(source)
	params := scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 10}
	cursor, err := loader.Load(t.Context(), "AAA", params, nil, &fakeReporter{stopAfter: 3})
	if !errors.Is(err, quoteload.ErrCancelled) || cursor == nil {
		t.Fatalf("interrupted load: %v %+v", err, cursor)
	}
	id := store.symbolID("test", "AAA")
	if rows := store.rows(id, quoteload.Minute); rows != 3000 {
		t.Fatalf("stored %d rows before the resume, want the three pages", rows)
	}
	source.requests = nil
	if _, err := loader.Load(t.Context(), "AAA", params, cursor, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	// Every minute of the lookback is stored exactly once: the upsert would hide
	// a duplicate, so the row count is the assertion.
	if rows := store.rows(id, quoteload.Minute); rows != 10*1440 {
		t.Errorf("stored %d rows after the resume, want the contiguous %d minutes",
			rows, 10*1440)
	}
	for _, request := range source.windows() {
		if request.Timeframe != quoteload.Minute {
			continue
		}
		// The resumed walk starts at the cursor and only goes down.
		if request.To.After(time.UnixMilli(cursor.To)) {
			t.Errorf("resumed window %s..%s is above the cursor %s",
				request.From, request.To, time.UnixMilli(cursor.To))
		}
	}
}

func TestLoaderSecondRunAsksOnlyForTheFreshHead(t *testing.T) {
	source := windowSource("test", bybitSpec, now.Add(-30*24*time.Hour))
	loader, store := newTestLoader(source)
	params := scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 1}
	if _, err := loader.Load(t.Context(), "AAA", params, nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	first := len(source.windows())
	source.requests = nil

	// The same load one hour later: the stored day covers everything except the
	// newest hour.
	later := now.Add(time.Hour)
	loader = loader.WithClock(fakeClock(later))
	if _, err := loader.Load(t.Context(), "AAA", params, nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	second := source.windows()
	if len(second) == 0 {
		t.Fatal("the second run asked for nothing, want the fresh hour")
	}
	if len(second) >= first {
		t.Errorf("second run asked %d windows, want fewer than the first %d", len(second), first)
	}
	// One day of minutes plus the fresh hour the second run filled.
	if rows := store.rows(store.symbolID("test", "AAA"), quoteload.Minute); rows != 1500 {
		t.Errorf("stored %d rows, want the 1440 minutes plus the fresh 60", rows)
	}
}

func TestLoaderIdempotentUpsertNeverDuplicatesRows(t *testing.T) {
	source := windowSource("test", bybitSpec, now.Add(-30*24*time.Hour))
	loader, store := newTestLoader(source)
	params := scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 1}
	for range 3 {
		if _, err := loader.Load(t.Context(), "AAA", params, nil, &fakeReporter{}); err != nil {
			t.Fatal(err)
		}
	}
	// One day of minutes plus one daily candle, whatever the number of runs.
	rows := store.rows(store.symbolID("test", "AAA"), quoteload.Minute)
	if rows != 1440 {
		t.Errorf("stored %d minute rows after three identical loads, want the 1440 of the day", rows)
	}
}

func TestLoaderResumesFromAnUnfinishedInstrumentCursor(t *testing.T) {
	source := windowSource("test", bybitSpec, now.Add(-30*24*time.Hour))
	loader, store := newTestLoader(source)

	// The first run stores two pages and then its time budget runs out: the
	// cursor names the timeframe still loading.
	loader = loader.WithBudget(time.Hour)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Hour)
	defer cancel()
	firstReporter := &fakeReporter{stopAfter: 2}
	cursor, err := loader.Load(ctx, "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 3}, nil, firstReporter)
	if !errors.Is(err, quoteload.ErrCancelled) {
		t.Fatalf("first load error %v, want the cancelled walk", err)
	}
	if cursor == nil || cursor.Timeframe != quoteload.Minute || cursor.To == 0 {
		t.Fatalf("cursor %+v, want the minute timeframe unfinished with a resume instant", cursor)
	}
	rowsAfterFirst := store.rows(store.symbolID("test", "AAA"), quoteload.Minute)
	if rowsAfterFirst != 2000 {
		t.Fatalf("first run stored %d rows, want the two pages", rowsAfterFirst)
	}

	// The resumed run continues from the cursor, not from the head.
	source.requests = nil
	if _, err := loader.Load(t.Context(), "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 3},
		cursor, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	requests := source.windows()
	if len(requests) == 0 {
		t.Fatal("the resumed run asked for nothing")
	}
	resumeAt := time.UnixMilli(cursor.To)
	if !requests[0].To.After(resumeAt.Add(-2*time.Minute)) || requests[0].To.After(resumeAt) {
		t.Errorf("resumed walk starts at %s, want it continuing from the cursor %s",
			requests[0].To, resumeAt)
	}
	if rows := store.rows(store.symbolID("test", "AAA"), quoteload.Minute); rows != int((3 * 24 * time.Hour).Minutes()) {
		t.Errorf("stored %d rows after the resume, want the full 3-day lookback", rows)
	}
}

func TestLoaderCancellationStopsInsideTheWindowLoop(t *testing.T) {
	source := windowSource("test", bybitSpec, now.Add(-30*24*time.Hour))
	loader, store := newTestLoader(source)
	reporter := &fakeReporter{stopAfter: 2}
	cursor, err := loader.Load(t.Context(), "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 10}, nil, reporter)
	if !errors.Is(err, quoteload.ErrCancelled) {
		t.Fatalf("error %v, want ErrCancelled", err)
	}
	if cursor == nil {
		t.Fatal("a cancelled walk must return a resumable cursor")
	}
	if requests := len(source.windows()); requests != 2 {
		t.Errorf("requests %d, want the walk stopped after the second page", requests)
	}
	if reporter.pages != 2 {
		t.Errorf("pages %d, want two reports before the stop", reporter.pages)
	}
	if rows := store.rows(store.symbolID("test", "AAA"), quoteload.Minute); rows != 2000 {
		t.Errorf("stored %d rows, want the two pages written before the stop", rows)
	}
}

func TestLoaderHonoursTheContextDeadlineBetweenPages(t *testing.T) {
	source := windowSource("test", bybitSpec, now.Add(-30*24*time.Hour))
	loader, _ := newTestLoader(source)
	loader = loader.WithBudget(0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := loader.Load(ctx, "AAA", scheduler.QuoteParams{DepthMode: scheduler.DepthMax},
		nil, &fakeReporter{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want the context cancellation", err)
	}
	if requests := source.windows(); len(requests) != 0 {
		t.Errorf("requests %d, want none from a cancelled context", len(requests))
	}
}

func TestLoaderReportsEveryStoredPage(t *testing.T) {
	source := windowSource("test", bybitSpec, now.Add(-30*24*time.Hour))
	loader, _ := newTestLoader(source)
	reporter := &fakeReporter{}
	if _, err := loader.Load(t.Context(), "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 1}, nil, reporter); err != nil {
		t.Fatal(err)
	}
	// The day of minutes needs two pages at Bybit's 1000-candle limit, and the
	// daily timeframe one more.
	if reporter.pages != 3 {
		t.Fatalf("pages %d, want one report per stored page", reporter.pages)
	}
	if reporter.candles != 1441 {
		t.Errorf("reported %d candles, want the 1440 minutes and the daily bar", reporter.candles)
	}
	for _, symbol := range reporter.symbols {
		if symbol != "AAA" {
			t.Errorf("symbols %v, want the loaded instrument named", reporter.symbols)
		}
	}
	if reporter.cursors[0] == nil || reporter.cursors[0].Timeframe != quoteload.Minute {
		t.Errorf("cursor %+v, want the minute timeframe", reporter.cursors[0])
	}
}

func TestLoaderSkipsTheFormingCandle(t *testing.T) {
	// The source answers with one candle beyond every closed window, as the
	// exchanges do: the forming candle of the current minute must not be stored.
	source := windowSource("test", bybitSpec, now.Add(-time.Hour))
	inner := source.candles
	source.candles = func(ctx context.Context, req quoteload.CandlesRequest) ([]quoteload.Candle, error) {
		candles, err := inner(ctx, req)
		if err != nil {
			return nil, err
		}
		return append(candles, quoteload.Candle{
			Time: now, Open: 99, High: 99, Low: 99, Close: 99, Volume: 1,
		}), nil
	}
	loader, store := newTestLoader(source)
	if _, err := loader.Load(t.Context(), "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 1}, nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	for _, candle := range store.stored(store.symbolID("test", "AAA"), quoteload.Minute) {
		if !candle.Time.Before(now) {
			t.Errorf("stored the forming candle at %s", candle.Time)
		}
	}
}

func TestLoaderCatalogModeSyncsAndWalksEveryInstrument(t *testing.T) {
	source := windowSource("test", bybitSpec, now.Add(-time.Hour))
	source.catalog = []quoteload.Instrument{
		{Exchange: "TEST", Symbol: "AAA", ExternalSymbol: "AAAUSDT"},
		{Exchange: "TEST", Symbol: "BBB", ExternalSymbol: "BBBUSDT"},
	}
	loader, store := newTestLoader(source)
	symbols, err := loader.Instruments(t.Context(), scheduler.QuoteParams{})
	if err != nil {
		t.Fatal(err)
	}
	if len(symbols) != 2 || symbols[0] != "AAA" || symbols[1] != "BBB" {
		t.Fatalf("symbols %v, want the whole catalog", symbols)
	}
	for _, symbol := range symbols {
		if mustEnsure(t, store, "test", symbol) == [16]byte{} {
			t.Errorf("%s was not written to the catalog", symbol)
		}
	}
}

func TestLoaderNamedSymbolsFailIndividually(t *testing.T) {
	source := windowSource("test", bybitSpec, now.Add(-time.Hour))
	source.resolve = func(symbol string) (quoteload.Instrument, error) {
		if symbol == "GONE" {
			return quoteload.Instrument{}, quoteload.ErrRefused
		}
		return quoteload.Instrument{Exchange: "TEST", Symbol: symbol, ExternalSymbol: symbol}, nil
	}
	loader, _ := newTestLoader(source)
	if _, err := loader.Load(t.Context(), "GONE", scheduler.QuoteParams{DepthMode: "days", DepthDays: 1},
		nil, &fakeReporter{}); !errors.Is(err, quoteload.ErrRefused) {
		t.Fatalf("error %v, want the refusal of the unknown symbol", err)
	}
}

func TestLoaderUpsertFailureKeepsTheCursorResumable(t *testing.T) {
	source := windowSource("test", bybitSpec, now.Add(-5*time.Hour))
	loader, store := newTestLoader(source)
	store.failUpsert = errTest
	cursor, err := loader.Load(t.Context(), "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 1}, nil, &fakeReporter{})
	if !errors.Is(err, errTest) {
		t.Fatalf("error %v, want the store failure", err)
	}
	if cursor == nil || cursor.Timeframe != quoteload.Minute {
		t.Errorf("cursor %+v, want a resume point on the minute timeframe", cursor)
	}
}

// closedWeekendSource wraps a window source with a trading calendar: Dec 5 and
// 6 are the weekend and Dec 7 a holiday, so the minute pages above Friday's
// bars answer empty.
func closedWeekendSource(spec map[quoteload.Timeframe]quoteload.IntervalSpec, clock time.Time) *fakeSource {
	source := windowSource("test", spec, clock.Add(-365*24*time.Hour))
	closed := map[time.Time]bool{
		time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC): true,
		time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC): true,
		time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC): true,
	}
	inner := source.candles
	source.candles = func(ctx context.Context, req quoteload.CandlesRequest) ([]quoteload.Candle, error) {
		if req.Timeframe == quoteload.Minute && closed[req.To.Truncate(24*time.Hour)] {
			return nil, nil
		}
		return inner(ctx, req)
	}
	return source
}

func TestLoaderBoundedWalkCrossesTheWeekendHole(t *testing.T) {
	// Tuesday's walk over a seven-day lookback meets three empty pages (the
	// weekend and a Monday holiday) above Friday's bars. The floor is known, so
	// the walk must reach it instead of ending on the second empty answer.
	clock := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	source := closedWeekendSource(finamSpec, clock)
	loader, store := newTestLoaderAt(source, clock)
	if _, err := loader.Load(t.Context(), "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 7},
		nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	id := store.symbolID("test", "AAA")
	held := map[time.Time]bool{}
	for _, candle := range store.stored(id, quoteload.Minute) {
		held[candle.Time] = true
	}
	friday := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	if !held[friday] {
		t.Fatalf("the walk stopped above Friday's bars: %d minute rows", len(held))
	}
	for _, day := range []time.Time{
		time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC),
	} {
		if held[day] {
			t.Errorf("stored a bar on the closed day %s", day.Format("2006-01-02"))
		}
	}
	if rows := len(held); rows != 4*1440 {
		t.Errorf("stored %d minute rows, want the four trading days of the lookback", rows)
	}
}

func TestLoaderStaleCursorBelowANarrowedFloorStartsOver(t *testing.T) {
	// A previous run saved a cursor 30 days back and the job now asks for 3 days
	// over an empty store. The stale cursor must not collapse [floor, ceiling]
	// to nothing: the whole window is loaded.
	source := windowSource("test", bybitSpec, now.Add(-365*24*time.Hour))
	loader, store := newTestLoader(source)
	stale := &quoteload.Cursor{
		Timeframe: quoteload.Minute,
		To:        now.Add(-30 * 24 * time.Hour).UnixMilli(),
	}
	if _, err := loader.Load(t.Context(), "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 3},
		stale, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	id := store.symbolID("test", "AAA")
	if rows := store.rows(id, quoteload.Minute); rows != int((3 * 24 * time.Hour).Minutes()) {
		t.Errorf("stored %d minute rows, want the 3-day window checked from scratch", rows)
	}
}

func TestLoaderUnboundedWalkStillStopsOnTheSecondEmptyPage(t *testing.T) {
	// Bybit publishes no depth, so max mode has no floor to reach: the same hole
	// ends the walk after two empty pages and nothing below it is fetched.
	clock := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	source := closedWeekendSource(bybitSpec, clock)
	loader, store := newTestLoaderAt(source, clock)
	if _, err := loader.Load(t.Context(), "AAA",
		scheduler.QuoteParams{DepthMode: scheduler.DepthMax},
		nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	if rows := store.rows(store.symbolID("test", "AAA"), quoteload.Minute); rows != 0 {
		t.Errorf("stored %d minute rows, want the walk stopped above the hole", rows)
	}
}

// mustEnsure writes one instrument into the fake catalog and returns its id.
func mustEnsure(t *testing.T, store *fakeStore, provider, symbol string) [16]byte {
	t.Helper()
	ensured, err := store.EnsureInstruments(t.Context(), provider, []quoteload.Instrument{{
		Exchange: "TEST", Symbol: symbol, ExternalSymbol: symbol,
	}})
	if err != nil || len(ensured) != 1 {
		t.Fatalf("ensure %s: %v %d", symbol, err, len(ensured))
	}
	return ensured[0].ID
}

// seed fills the fake store with closed minute candles of the range.
func seed(store *fakeStore, id [16]byte, from, to time.Time) {
	candles := []quoteload.Candle{}
	for at := from; !at.After(to); at = at.Add(time.Minute) {
		candles = append(candles, quoteload.Candle{
			Time: at, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10,
		})
	}
	if _, err := store.UpsertCandles(context.Background(), id, quoteload.Minute, candles); err != nil {
		panic(err)
	}
}
