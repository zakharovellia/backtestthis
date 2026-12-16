package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// page through report. A non-nil cursor means the instrument has more to
	// load; nil means it finished.
	Load(ctx context.Context, instrument string, params scheduler.QuoteParams,
		checkpoint json.RawMessage, report PageReporter) (*quoteload.Cursor, error)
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
		cursor:      decodeQuoteCursor(job.Checkpoint),
		started:     time.Now(),
	}
	state.cursor.clamp(len(instruments))
	if !state.publish() {
		return nil, context.Canceled
	}

	for index := state.cursor.Processed; index < len(instruments); index++ {
		if report.Cancelled() {
			return nil, context.Canceled
		}
		state.symbol = instruments[index]
		state.cursor.Symbol = state.symbol
		if !state.publish() {
			return nil, context.Canceled
		}
		next, err := h.loader.Load(ctx, state.symbol, params,
			quoteload.EncodeCursor(state.cursor.Bars), state)
		switch {
		case err == nil:
		case errors.Is(err, context.Canceled), errors.Is(err, quoteload.ErrCancelled):
			// The executor classifies a context error as an interrupted run and
			// leaves the checkpoint in place, so the next attempt resumes here.
			return nil, context.Canceled
		case errors.Is(err, context.DeadlineExceeded), isFatal(err):
			return nil, fmt.Errorf("%s: %w", state.symbol, err)
		default:
			state.fail(state.symbol, err)
			state.cursor.Processed = index + 1
			state.cursor.Bars = nil
			state.cursor.Symbol = ""
			if !state.publish() {
				return nil, context.Canceled
			}
			continue
		}
		state.cursor.Bars = next
		if next != nil {
			// The loader handed the instrument back unfinished: the run ends
			// here and the next one resumes from exactly this cursor.
			state.message = "продолжение загрузки " + state.symbol + " в следующем прогоне"
			state.publish()
			return state.result(), nil
		}
		state.cursor.Processed = index + 1
		state.cursor.Symbol = ""
		if !state.publish() {
			return nil, context.Canceled
		}
	}

	if len(state.failed) == len(instruments) && len(instruments) > 0 {
		return nil, fmt.Errorf("%w: ни один инструмент не загружен (%d)", ErrAllInstrumentsFailed, len(instruments))
	}
	// A completed pass rewinds the checkpoint: the next run starts from the head
	// of the list, where the per-instrument stored bounds make the walk cheap
	// and the instruments that failed here get another try. The final progress
	// still reports what this run stored.
	state.message = ""
	if !state.report.Report(state.progress(), json.RawMessage(`{}`)) {
		return nil, context.Canceled
	}
	return state.result(), nil
}

// ErrAllInstrumentsFailed reports a run in which nothing loaded at all: the
// exchange is down or every requested symbol is gone, and the operator should
// see a failed run instead of a green one with zero candles.
var ErrAllInstrumentsFailed = errors.New("ни один инструмент не загружен")

// Report records one stored page and keeps the run alive.
func (s *quoteRun) Report(candles int, symbol string, cursor *quoteload.Cursor) bool {
	s.cursor.Candles += candles
	if cursor != nil {
		s.cursor.Bars = cursor
	}
	s.cursor.Symbol = symbol
	return s.publish()
}

// Cancelled reports whether the run must stop.
func (s *quoteRun) Cancelled() bool { return s.report.Cancelled() }

// isFatal reports whether the error stops the whole run: a missing credential
// or endpoint fails every remaining instrument the same way.
func isFatal(err error) bool {
	var runWide interface{ Fatal() bool }
	return errors.As(err, &runWide) && runWide.Fatal()
}

// quoteRun is the handler's live state of one run.
type quoteRun struct {
	provider    string
	params      scheduler.QuoteParams
	report      Reporter
	instruments []string
	cursor      quoteCursor
	symbol      string
	message     string
	started     time.Time
	failed      []failedInstrument
}

// fail records one instrument the run could not load.
func (s *quoteRun) fail(symbol string, err error) {
	s.failed = append(s.failed, failedInstrument{Symbol: symbol, Error: err.Error()})
}

// publish writes the live counters and the checkpoint to the run row. It
// reports whether the handler may continue.
func (s *quoteRun) publish() bool {
	return s.report.Report(s.progress(), encodeQuoteCursor(s.cursor))
}

// progress renders the live counters.
func (s *quoteRun) progress() Progress {
	return Progress{
		TotalInstruments:     len(s.instruments),
		ProcessedInstruments: s.cursor.Processed,
		CandlesLoaded:        s.cursor.Candles,
		CurrentSymbol:        s.cursor.Symbol,
		Message:              s.message,
	}
}

// result renders the run metrics.
func (s *quoteRun) result() json.RawMessage {
	raw, err := json.Marshal(map[string]any{
		"provider":           s.provider,
		"instruments":        len(s.instruments),
		"candles_loaded":     s.cursor.Candles,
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

// quoteCursor is the checkpoint shape a quote load resumes from: how many
// instruments are done, the candles counted so far, the in-flight symbol, and
// its loader cursor.
type quoteCursor struct {
	Processed int               `json:"processed"`
	Candles   int               `json:"candles"`
	Symbol    string            `json:"symbol,omitempty"`
	Bars      *quoteload.Cursor `json:"bars,omitempty"`
}

// clamp keeps the resume index inside the instrument list.
func (c *quoteCursor) clamp(total int) {
	if c.Processed < 0 {
		c.Processed = 0
	}
	if c.Processed > total {
		c.Processed = total
	}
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
