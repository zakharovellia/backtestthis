package quoteload

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

// Reporter is the loader's view of the run: it publishes one stored page and
// asks whether the run may continue. A false answer means the run is gone (the
// lease was lost or the admin cancelled it) and the loader must stop.
type Reporter interface {
	// Report publishes the candles a page stored and the instrument's resume
	// cursor. It returns false once the run must stop.
	Report(candles int, symbol string, cursor *Cursor) bool
	// Cancelled reports whether the run must stop.
	Cancelled() bool
}

// Cursor is the loader's checkpoint inside one instrument: the timeframe being
// loaded and the newest instant still to read, so the next attempt resumes
// exactly where the stored page ended. It carries no candle count: the quotes
// table is the record of what was stored.
type Cursor struct {
	Timeframe Timeframe `json:"tf"`
	// To is the inclusive end of the next window to read, in unix
	// milliseconds. Zero means the timeframe has not started: the walk opens at
	// the newest closed candle.
	To int64 `json:"to,omitempty"`
}

// Loader fills the stored history of one exchange. It reads the exchange
// catalog, walks each instrument's missing history backwards one bounded window
// per request, and publishes every stored page with the cursor that resumes it.
//
// Two ranges are missing for an instrument: the fresh head above the newest
// stored candle, and the older tail below the oldest one. A run always fills the
// head first, so fresh data lands even when a deep backfill cannot finish inside
// one run, and the tail only after that.
type Loader struct {
	source Source
	store  Store
	now    func() time.Time
	// budget is how much of the run's remaining time the loader leaves to the
	// handler's final report and the executor's cleanup. Once the deadline is
	// closer, the walk stops at a page boundary and returns a resumable cursor
	// instead of being killed mid-request.
	budget time.Duration
}

// NewLoader wires a loader over one exchange source and the store.
func NewLoader(source Source, store Store) *Loader {
	return &Loader{source: source, store: store, now: time.Now, budget: 2 * time.Minute}
}

// WithClock overrides the clock the windows are derived from.
func (l *Loader) WithClock(now func() time.Time) *Loader {
	l.now = now
	return l
}

// WithBudget overrides how much of the run's budget the loader keeps for the
// final report. The tests set zero so a context deadline means nothing until it
// actually fires.
func (l *Loader) WithBudget(budget time.Duration) *Loader {
	l.budget = budget
	return l
}

// Provider returns the provider code of the source.
func (l *Loader) Provider() string { return l.source.Provider() }

// Instruments lists the symbols a load covers: the requested ones when the job
// names any, or the exchange's whole tradable catalog otherwise. The catalog
// rows and provider mappings are written before returning, so every listed
// symbol resolves to the symbol_id the quotes table references.
func (l *Loader) Instruments(ctx context.Context, params scheduler.QuoteParams) ([]string, error) {
	if len(params.Symbols) > 0 {
		return params.Symbols, nil
	}
	instruments, err := l.source.Instruments(ctx)
	if err != nil {
		return nil, err
	}
	ensured, err := l.store.EnsureInstruments(ctx, l.source.Provider(), instruments)
	if err != nil {
		return nil, err
	}
	symbols := make([]string, 0, len(ensured))
	for _, instrument := range ensured {
		symbols = append(symbols, instrument.Symbol)
	}
	return symbols, nil
}

// Load stores what one instrument is missing, resuming inside the timeframe a
// non-nil cursor names. The returned cursor is nil when the instrument is done;
// otherwise it names the timeframe and the instant the next attempt resumes at,
// which happens when the run's time budget ends. The error carries the same
// cursor, so a failed run resumes where it stopped.
func (l *Loader) Load(ctx context.Context, symbol string, params scheduler.QuoteParams,
	resume *Cursor, report Reporter) (*Cursor, error) {
	instrument, err := l.resolve(ctx, symbol)
	if err != nil {
		if report.Cancelled() {
			return nil, ErrCancelled
		}
		return nil, err
	}
	start := 0
	if resume != nil {
		if index := slices.Index(Timeframes, resume.Timeframe); index >= 0 {
			start = index
		} else {
			resume = nil
		}
	}
	for index := start; index < len(Timeframes); index++ {
		tf := Timeframes[index]
		var at *time.Time
		if resume != nil && tf == resume.Timeframe && resume.To != 0 {
			value := time.UnixMilli(resume.To).UTC()
			at = &value
		}
		done, reached, err := l.loadTimeframe(ctx, instrument, tf, params, at, report)
		if err != nil || !done {
			return &Cursor{Timeframe: tf, To: reached}, err
		}
	}
	return nil, nil
}

// loadTimeframe walks the parts of one timeframe still missing, newest range
// first. It reports whether the timeframe finished and, when it did not, the
// instant the last stored page reached — the resume point of the next attempt.
func (l *Loader) loadTimeframe(ctx context.Context, instrument Instrument, tf Timeframe,
	params scheduler.QuoteParams, resume *time.Time, report Reporter) (bool, int64, error) {
	spec := l.source.Interval(tf)
	step := tf.Step()
	ceiling := newestClosed(l.now().UTC(), step)
	floor, bounded := l.floor(params, spec, step, ceiling)
	bounds, err := l.store.Bounds(ctx, instrument.ID, tf)
	if err != nil {
		return false, 0, err
	}
	reached := int64(0)
	for _, target := range missingRanges(bounds, floor, ceiling, bounded, step, resume) {
		var done bool
		done, reached, err = l.walk(ctx, instrument, tf, spec, target, ceiling, report)
		if err != nil || !done {
			return false, reached, err
		}
	}
	return true, reached, nil
}

// span is one range of instants to load, oldest-first bounds: [from, to].
// bounded marks a span that has a known floor, so the walk must reach it even
// across empty pages; forward walks from from up to to so the fresh head
// advances max(datetime) contiguously without leaving an interior hole if cut
// short.
type span struct {
	from, to time.Time
	bounded  bool
	forward  bool
}

// missingRanges is the part of the target range the quotes table does not hold
// yet: the fresh head above the newest stored candle, then the older tail below
// the oldest one. Without stored rows the whole target range is missing.
func missingRanges(bounds Bounds, floor, ceiling time.Time, bounded bool,
	step time.Duration, resume *time.Time) []span {
	if !bounds.Exists {
		if bounded && resume != nil && resume.Before(floor) {
			resume = nil
		}
		top := ceiling
		if resume != nil && resume.Before(top) {
			top = *resume
		}
		return single(span{from: floor, to: top, bounded: bounded})
	}
	ranges := []span{}
	if head := bounds.Newest.Add(step); !head.After(ceiling) {
		ranges = append(ranges, span{from: head, to: ceiling, bounded: true, forward: true})
	}
	if bounded && !bounds.Oldest.After(floor) {
		return ranges
	}
	tailTop := bounds.Oldest.Add(-step)
	if resume != nil && resume.Before(tailTop) {
		tailTop = *resume
	}
	return append(ranges, single(span{from: floor, to: tailTop, bounded: bounded})...)
}

// single keeps a range only when it holds at least one instant.
func single(candidate span) []span {
	if candidate.from.After(candidate.to) {
		return nil
	}
	return []span{candidate}
}

// finalReportGrace keeps page retries from overrunning the run deadline when a
// walk budget is active, leaving room to publish the resume cursor cleanly.
const finalReportGrace = 15 * time.Second

// walk reads one range in windows that never exceed the interval's candle
// limit, storing every page as it arrives. A forward span walks up from
// target.from to target.to; a backward span walks down from target.to to
// target.from.
func (l *Loader) walk(ctx context.Context, instrument Instrument, tf Timeframe, spec IntervalSpec,
	target span, ceiling time.Time, report Reporter) (bool, int64, error) {
	if target.forward {
		return l.walkForward(ctx, instrument, tf, spec, target, ceiling, report)
	}
	step := tf.Step()
	reach := time.Duration(spec.Limit-1) * step
	to := target.to
	empty := 0
	reached := to.UnixMilli()
	for {
		if err := ctx.Err(); err != nil {
			return false, reached, err
		}
		if report.Cancelled() {
			return false, reached, ErrCancelled
		}
		if l.outOfTime(ctx) {
			return false, reached, nil
		}
		from := truncate(to.Add(-reach), step)
		if from.Before(target.from) {
			from = target.from
		}
		candles, timedOut, err := l.fetchPage(ctx, CandlesRequest{
			Instrument: instrument, Timeframe: tf, From: from, To: to, Limit: spec.Limit,
		})
		if timedOut {
			return false, reached, nil
		}
		if err != nil {
			return false, reached, err
		}
		closed := closedCandles(candles, tf, ceiling)
		stored := 0
		if len(closed) > 0 {
			stored, err = l.store.UpsertCandles(ctx, instrument.ID, tf, closed)
			if err != nil {
				return false, reached, err
			}
		}
		if stored > 0 {
			reached = from.Add(-step).UnixMilli()
			if !report.Report(stored, instrument.Symbol, &Cursor{Timeframe: tf, To: reached}) {
				return false, reached, ErrCancelled
			}
		}
		if len(closed) == 0 {
			empty++
		} else {
			empty = 0
		}
		if from.Equal(target.from) {
			return true, reached, nil
		}
		if !target.bounded && empty >= emptyPageLimit {
			// An unbounded walk has no floor to reach: the exchange holds nothing
			// older here. A second empty page guards a transient hole at the
			// oldest candle the exchange still serves. A bounded walk keeps going
			// to its floor, because weekends and holidays answer empty between
			// trading days.
			return true, reached, nil
		}
		to = from.Add(-step)
	}
}

func (l *Loader) walkForward(ctx context.Context, instrument Instrument, tf Timeframe, spec IntervalSpec,
	target span, ceiling time.Time, report Reporter) (bool, int64, error) {
	step := tf.Step()
	reach := time.Duration(spec.Limit-1) * step
	from := target.from
	for {
		if err := ctx.Err(); err != nil {
			return false, 0, err
		}
		if report.Cancelled() {
			return false, 0, ErrCancelled
		}
		if l.outOfTime(ctx) {
			return false, 0, nil
		}
		to := truncate(from.Add(reach), step)
		if to.After(target.to) {
			to = target.to
		}
		candles, timedOut, err := l.fetchPage(ctx, CandlesRequest{
			Instrument: instrument, Timeframe: tf, From: from, To: to, Limit: spec.Limit,
		})
		if timedOut {
			return false, 0, nil
		}
		if err != nil {
			return false, 0, err
		}
		closed := closedCandles(candles, tf, ceiling)
		if len(closed) > 0 {
			stored, err := l.store.UpsertCandles(ctx, instrument.ID, tf, closed)
			if err != nil {
				return false, 0, err
			}
			if stored > 0 {
				if !report.Report(stored, instrument.Symbol, &Cursor{Timeframe: tf}) {
					return false, 0, ErrCancelled
				}
			}
		}
		if to.Equal(target.to) {
			return true, 0, nil
		}
		from = to.Add(step)
	}
}

func (l *Loader) fetchPage(ctx context.Context, req CandlesRequest) ([]Candle, bool, error) {
	if l.budget <= 0 {
		candles, err := l.source.Candles(ctx, req)
		return candles, false, err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		candles, err := l.source.Candles(ctx, req)
		return candles, false, err
	}
	cutoff := deadline.Add(-finalReportGrace)
	if !time.Now().Before(cutoff) {
		return nil, true, nil
	}
	pageCtx, cancel := context.WithDeadline(ctx, cutoff)
	defer cancel()
	candles, err := l.source.Candles(pageCtx, req)
	if err != nil && ctx.Err() == nil && pageCtx.Err() != nil {
		return nil, true, nil
	}
	return candles, false, err
}

// emptyPageLimit is how many consecutive empty answers end a backward walk.
const emptyPageLimit = 2

// floor is the oldest candle the job asks for, expressed on the timeframe grid so
// the inclusive window [floor, ceiling] holds exactly as many candles as the job
// means. Days mode asks for the last N days; max mode asks for everything the
// exchange publishes. bounded is false when nothing limits the walk, so the
// loader keeps going until the exchange runs out of history.
func (l *Loader) floor(params scheduler.QuoteParams, spec IntervalSpec, step time.Duration,
	ceiling time.Time) (time.Time, bool) {
	candles := params.DepthDays * int((24*time.Hour)/step)
	if params.DepthMode == scheduler.DepthMax {
		if spec.Depth <= 0 {
			return time.Time{}, false
		}
		candles = int(spec.Depth / step)
	} else if published := int(spec.Depth / step); published > 0 && candles > published {
		candles = published
	}
	if candles < 1 {
		candles = 1
	}
	return ceiling.Add(-time.Duration(candles-1) * step), true
}

// outOfTime reports whether the run's deadline is closer than the loader's
// budget: the walk then stops at a page boundary with a resumable cursor.
func (l *Loader) outOfTime(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	if !ok {
		return false
	}
	return time.Until(deadline) < l.budget
}

// resolve maps the job symbol onto the catalog row and provider mapping,
// creating the catalog row when the exchange serves the symbol but the catalog
// has no mapping yet.
func (l *Loader) resolve(ctx context.Context, symbol string) (Instrument, error) {
	provider := l.source.Provider()
	instrument, ok, err := l.store.Instrument(ctx, provider, symbol)
	if err != nil {
		return Instrument{}, err
	}
	if ok {
		return instrument, nil
	}
	resolved, err := l.source.Resolve(ctx, symbol)
	if err != nil {
		return Instrument{}, err
	}
	ensured, err := l.store.EnsureInstruments(ctx, provider, []Instrument{resolved})
	if err != nil {
		return Instrument{}, err
	}
	if len(ensured) == 0 {
		return Instrument{}, fmt.Errorf("%w: символ %s не попал в каталог", ErrRefused, symbol)
	}
	return ensured[0], nil
}

// closedCandles keeps the candles a load may store: on the timeframe grid,
// closed, and not newer than the ceiling. The exchange's newest candle is still
// forming, so storing it would freeze a partial bar forever. A minute candle is
// snapped to its minute; a daily candle keeps the instant the exchange reports,
// because exchanges open their daily bars on their own midnight, not the UTC one.
func closedCandles(candles []Candle, tf Timeframe, ceiling time.Time) []Candle {
	closed := make([]Candle, 0, len(candles))
	for _, candle := range candles {
		if !validCandle(candle) {
			continue
		}
		if tf != Daily {
			candle.Time = truncate(candle.Time, tf.Step())
		}
		if candle.Time.After(ceiling) {
			continue
		}
		closed = append(closed, candle)
	}
	return closed
}

// newestClosed is the instant of the newest candle the timeframe can have closed:
// the candle of the current minute or day is still forming and belongs to a later
// load.
func newestClosed(now time.Time, step time.Duration) time.Time {
	return truncate(now, step).Add(-step)
}

// truncate cuts an instant down to the candle grid of the timeframe. Daily bars
// open at UTC midnight, minute bars at the minute.
func truncate(at time.Time, step time.Duration) time.Time {
	if step >= 24*time.Hour {
		return at.UTC().Truncate(24 * time.Hour)
	}
	return at.UTC().Truncate(step)
}
