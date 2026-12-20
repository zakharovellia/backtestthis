package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// QuoteLoader loads candles for one provider. The exchange clients, the window
// chunking, and the candle upsert live in the quoteload package; the interface
// here is the run-level seam the executor tests drive.
type QuoteLoader interface {
	// Provider is the provider code, matching the job type's provider.
	Provider() string
	// Instruments lists the symbols the load covers: the requested ones, or
	// the provider's whole catalog when none were requested.
	Instruments(ctx context.Context, params scheduler.QuoteParams) ([]string, error)
	// Load stores what one instrument is missing and publishes every stored
	// page through report. A non-nil resume continues inside the timeframe it
	// names; the returned cursor is nil once the instrument finished.
	Load(ctx context.Context, instrument string, params scheduler.QuoteParams,
		resume *quoteload.Cursor, report PageReporter) (*quoteload.Cursor, error)
}

// PageReporter is what a loader publishes into: every stored page names the
// candles it wrote and the instrument's resume cursor. It is the quoteload
// reporter itself, aliased here so an exchange loader implements one interface
// rather than two identical ones.
type PageReporter = quoteload.Reporter

// QuoteHandler executes one quote-load job type over a loader.
type QuoteHandler struct {
	loader QuoteLoader
	code   string
}

// NewQuoteHandler wires one loader to its job type code.
func NewQuoteHandler(code string, loader QuoteLoader) *QuoteHandler {
	return &QuoteHandler{loader: loader, code: code}
}

// Type returns the job type code.
func (h *QuoteHandler) Type() string { return h.code }

// Run executes the quote load: it lists the instruments, walks them one at a
// time, and reports progress and the checkpoint after every stored page. A
// failing instrument is recorded and the walk moves on: one delisted symbol
// must not abandon the other thousands. The run fails only on a cancellation, on
// a run-wide configuration error, or when every instrument failed.
func (h *QuoteHandler) Run(ctx context.Context, job JobContext, report Reporter) (json.RawMessage, error) {
	params, err := scheduler.DecodeQuoteParams(job.Params)
	if err != nil {
		return nil, fmt.Errorf("params: %w", err)
	}
	instruments, err := h.loader.Instruments(ctx, params)
	if err != nil {
		if report.Cancelled() {
			return nil, context.Canceled
		}
		return nil, fmt.Errorf("инструменты %s: %w", h.loader.Provider(), err)
	}

	state := &quoteRun{
		provider:    h.loader.Provider(),
		params:      params,
		report:      report,
		instruments: instruments,
		started:     time.Now(),
	}
	// Resolve the resume point by symbol, not by index: the catalog changes
	// between runs, so a saved position would name a different instrument.
	// An unknown symbol rewinds to the head, the safe direction.
	if saved := decodeQuoteCursor(job.Checkpoint); saved.Symbol != "" {
		if index := slices.Index(instruments, saved.Symbol); index >= 0 {
			state.processed = index
			state.symbol = saved.Symbol
			state.bars = saved.Bars
		}
	}
	if state.symbol == "" && len(instruments) > 0 {
		state.symbol = instruments[0]
	}
	if !state.publish() {
		return nil, context.Canceled
	}

	for index := state.processed; index < len(instruments); index++ {
		if report.Cancelled() {
			return nil, context.Canceled
		}
		state.symbol = instruments[index]
		next, err := h.loader.Load(ctx, state.symbol, params, state.bars, state)
		switch {
		case err == nil:
		case errors.Is(err, context.Canceled), errors.Is(err, quoteload.ErrCancelled):
			// The executor classifies a context error as an interrupted run and
			// leaves the checkpoint in place, so the next attempt resumes here.
			return nil, context.Canceled
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, quoteload.ErrNotConfigured):
			return nil, fmt.Errorf("%s: %w", state.symbol, err)
		default:
			state.fail(state.symbol, err)
			state.advance(index)
			if !state.publish() {
				return nil, context.Canceled
			}
			continue
		}
		if next != nil {
			// The loader handed the instrument back unfinished: the run ends
			// here and the next one resumes from exactly this cursor.
			state.bars = next
			state.message = "продолжение загрузки " + state.symbol + " в следующем прогоне"
			if !state.publish() {
				return nil, context.Canceled
			}
			return state.result(), nil
		}
		state.advance(index)
		if !state.publish() {
			return nil, context.Canceled
		}
	}

	if len(state.failed) == len(instruments) && len(instruments) > 0 {
		return nil, fmt.Errorf("%w: ни один инструмент не загружен (%d)", ErrAllInstrumentsFailed, len(instruments))
	}
	return state.result(), nil
}

// ErrAllInstrumentsFailed reports a run in which nothing loaded at all: the
// exchange is down or every requested symbol is gone, and the operator should
// see a failed run instead of a green one with zero candles.
var ErrAllInstrumentsFailed = errors.New("ни один инструмент не загружен")

// Report records one stored page and keeps the run alive. It never touches
// the current symbol: the walk owns it, so a loader cannot move the resume
// point to a name the instrument list does not contain.
func (s *quoteRun) Report(candles int, _ string, cursor *quoteload.Cursor) bool {
	s.candles += candles
	s.bars = cursor
	return s.publish()
}

// Cancelled reports whether the run must stop.
func (s *quoteRun) Cancelled() bool { return s.report.Cancelled() }

// quoteRun is the handler's live state of one run. The counters are
// per-run: they describe what this attempt has done, not what the job has
// stored in total.
type quoteRun struct {
	provider    string
	params      scheduler.QuoteParams
	report      Reporter
	instruments []string
	processed   int
	candles     int
	symbol      string
	bars        *quoteload.Cursor
	message     string
	started     time.Time
	failed      []failedInstrument
}

// advance moves the run past the instrument at index: it is done either way,
// and the checkpoint names the next instrument so a crash from here on
// resumes at the right place.
func (s *quoteRun) advance(index int) {
	s.processed++
	s.bars = nil
	if index+1 < len(s.instruments) {
		s.symbol = s.instruments[index+1]
	} else {
		s.symbol = ""
	}
}

// fail records one instrument the run could not load.
func (s *quoteRun) fail(symbol string, err error) {
	s.failed = append(s.failed, failedInstrument{Symbol: symbol, Error: err.Error()})
}

// publish writes the live counters and the checkpoint to the run row. It
// reports whether the handler may continue.
func (s *quoteRun) publish() bool {
	return s.report.Report(s.progress(), encodeQuoteCursor(quoteCursor{Symbol: s.symbol, Bars: s.bars}))
}

// progress renders the live counters.
func (s *quoteRun) progress() Progress {
	return Progress{
		TotalInstruments:     len(s.instruments),
		ProcessedInstruments: s.processed,
		CandlesLoaded:        s.candles,
		CurrentSymbol:        s.symbol,
		Message:              s.message,
	}
}

// result renders the run metrics.
func (s *quoteRun) result() json.RawMessage {
	raw, err := json.Marshal(map[string]any{
		"provider":           s.provider,
		"instruments":        len(s.instruments),
		"candles_loaded":     s.candles,
		"failed_instruments": len(s.failed),
		"failures":           s.failed,
		"depth_mode":         s.params.DepthMode,
		"depth_days":         s.params.DepthDays,
		"elapsed_seconds":    int(time.Since(s.started).Seconds()),
	})
	if err != nil {
		return nil
	}
	return raw
}

// failedInstrument is one instrument a run could not load.
type failedInstrument struct {
	Symbol string `json:"symbol"`
	Error  string `json:"error"`
}

// NamedLoader pairs a quote loader with the job type code it serves.
type NamedLoader struct {
	Code   string
	Loader QuoteLoader
}

// NewQuoteHandlers builds one handler per loader, so the container registers the
// three exchange handlers from one list.
func NewQuoteHandlers(loaders ...NamedLoader) []Handler {
	handlers := make([]Handler, 0, len(loaders))
	for _, loader := range loaders {
		handlers = append(handlers, NewQuoteHandler(loader.Code, loader.Loader))
	}
	return handlers
}

// quoteCursor is the checkpoint a quote load resumes from: the instrument to
// load next and the loader cursor inside it. Both fields are optional, so a
// finished pass encodes {} and the next run starts from the head, where the
// per-instrument stored bounds make the walk cheap and the instruments that
// failed get another try.
type quoteCursor struct {
	Symbol string            `json:"symbol,omitempty"`
	Bars   *quoteload.Cursor `json:"bars,omitempty"`
}

// decodeQuoteCursor reads a checkpoint written by encodeQuoteCursor. An empty
// or foreign checkpoint starts a fresh run: the safe direction, since a loader
// treats a missing cursor as "load everything".
func decodeQuoteCursor(raw json.RawMessage) quoteCursor {
	var cursor quoteCursor
	if len(raw) == 0 {
		return cursor
	}
	if err := json.Unmarshal(raw, &cursor); err != nil {
		return quoteCursor{}
	}
	return cursor
}

// encodeQuoteCursor renders a cursor as the checkpoint column.
func encodeQuoteCursor(cursor quoteCursor) json.RawMessage {
	raw, err := json.Marshal(cursor)
	if err != nil {
		return nil
	}
	return raw
}
