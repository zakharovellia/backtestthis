package maintenance

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

// QuoteLoader loads candles for one provider. The three exchange handlers
// share their whole shape and differ only in which provider code they serve,
// so the full backfill lands here in T-42 without touching the executor.
//
// Until then NewStubQuoteLoaders registers one stub per type: it validates
// the job params the way the handler will, reports the instrument set it
// would walk, and finishes green. A real loader replaces the stub value; the
// handler code, the registry wiring, and every test stay as they are.
type QuoteLoader interface {
	// Provider is the provider code, matching the job type's provider.
	Provider() string
	// Instruments lists the symbols the load covers: the requested ones, or
	// the provider's whole catalog when none were requested.
	Instruments(ctx context.Context, params scheduler.QuoteParams) ([]string, error)
	// Load stores the candles of one instrument and returns how many bars it
	// wrote. It resumes from checkpoint when the run is a retry.
	Load(ctx context.Context, instrument string, params scheduler.QuoteParams,
		checkpoint json.RawMessage, report Reporter) (LoadedInstrument, error)
}

// LoadedInstrument is what one instrument's load reports back.
type LoadedInstrument struct {
	// Candles is how many bars the load stored for this instrument.
	Candles int
	// Checkpoint is the cursor to resume from, or nil when the load finished.
	Checkpoint json.RawMessage
}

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
// time, reports progress after each, and returns the counters as the result.
// Progress and the checkpoint are reported together, so a resumed run skips
// the instruments its checkpoint says are done.
func (h *QuoteHandler) Run(ctx context.Context, job JobContext, report Reporter) (json.RawMessage, error) {
	params, err := scheduler.DecodeQuoteParams(job.Params)
	if err != nil {
		return nil, fmt.Errorf("params: %w", err)
	}
	instruments, err := h.loader.Instruments(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("инструменты %s: %w", h.loader.Provider(), err)
	}
	cursor := decodeCursor(job.Checkpoint)
	progress := Progress{TotalInstruments: len(instruments), CurrentSymbol: cursor.Symbol}
	if cursor.Processed > len(instruments) {
		cursor.Processed = len(instruments)
	}
	progress.ProcessedInstruments = cursor.Processed
	progress.CandlesLoaded = cursor.Candles
	if !report.Report(progress, encodeCursor(cursor)) {
		return nil, context.Canceled
	}

	for i := cursor.Processed; i < len(instruments); i++ {
		if report.Cancelled() {
			return nil, context.Canceled
		}
		instrument := instruments[i]
		progress.CurrentSymbol = instrument
		loaded, err := h.loader.Load(ctx, instrument, params, cursor.Bars, report)
		if err != nil {
			// The counters of everything already loaded still go to the row,
			// so a failed run says how far it got.
			progress.Message = fmt.Sprintf("%s: %v", instrument, err)
			report.Report(progress, encodeCursor(cursor))
			return nil, fmt.Errorf("%s: %w", instrument, err)
		}
		cursor.Processed = i + 1
		cursor.Candles += loaded.Candles
		cursor.Bars = loaded.Checkpoint
		progress.ProcessedInstruments = cursor.Processed
		progress.CandlesLoaded = cursor.Candles
		if !report.Report(progress, encodeCursor(cursor)) {
			return nil, context.Canceled
		}
	}

	return json.Marshal(map[string]any{
		"provider":              h.loader.Provider(),
		"instruments":           len(instruments),
		"candles_loaded":        cursor.Candles,
		"depth_mode":            params.DepthMode,
		"depth_days":            params.DepthDays,
		"requested_symbols":     len(params.Symbols),
		"loader":                "stub",
		"loader_task":           "T-42",
		"skipped_by_checkpoint": len(instruments) - cursor.Processed,
	})
}

// quoteCursor is the checkpoint shape a quote load resumes from: how many
// instruments are done, the candles counted so far, and the in-flight
// instrument's own cursor from the loader.
type quoteCursor struct {
	Processed int             `json:"processed"`
	Candles   int             `json:"candles"`
	Symbol    string          `json:"symbol,omitempty"`
	Bars      json.RawMessage `json:"bars,omitempty"`
}

// decodeCursor reads a checkpoint written by encodeCursor. An empty or
// foreign checkpoint starts a fresh run: that is the safe direction, since a
// loader treats its own missing cursor as "load everything".
func decodeCursor(raw json.RawMessage) quoteCursor {
	var cursor quoteCursor
	if len(raw) == 0 {
		return cursor
	}
	if err := json.Unmarshal(raw, &cursor); err != nil {
		return quoteCursor{}
	}
	return cursor
}

// encodeCursor renders a cursor as the checkpoint column.
func encodeCursor(cursor quoteCursor) json.RawMessage {
	raw, err := json.Marshal(cursor)
	if err != nil {
		return nil
	}
	return raw
}

// StubQuoteLoader stands in for the exchange loader until the backfill lands
// in T-42. It resolves the requested symbols and reports zero candles: it
// never invents data, and a run that reports success with zero candles is
// visibly a stub in the run result.
type StubQuoteLoader struct {
	provider      string
	exchanges     []string
	instrumentSet []string
}

// NewStubQuoteLoader builds a stub over the exchange codes its provider
// serves. The catalog listing is the follow-up task's job, so the stub
// returns the requested symbols when the job names some, and the exchange
// placeholder when it does not.
func NewStubQuoteLoader(provider string, exchanges ...string) *StubQuoteLoader {
	instruments := []string{}
	for _, exchange := range exchanges {
		instruments = append(instruments, exchange+"/*")
	}
	return &StubQuoteLoader{provider: provider, exchanges: exchanges, instrumentSet: instruments}
}

// Provider returns the provider code.
func (l *StubQuoteLoader) Provider() string { return l.provider }

// Instruments returns the requested symbols, or the exchange placeholder the
// real catalog walk will replace.
func (l *StubQuoteLoader) Instruments(_ context.Context, params scheduler.QuoteParams) ([]string, error) {
	if len(params.Symbols) > 0 {
		return params.Symbols, nil
	}
	return l.instrumentSet, nil
}

// Load returns no candles: the stub stores nothing.
func (l *StubQuoteLoader) Load(_ context.Context, _ string, _ scheduler.QuoteParams,
	_ json.RawMessage, _ Reporter) (LoadedInstrument, error) {
	return LoadedInstrument{}, nil
}

// NewStubQuoteLoaders registers one stub handler per quote job type.
func NewStubQuoteLoaders() []Handler {
	return []Handler{
		NewQuoteHandler(scheduler.QuoteFinam, NewStubQuoteLoader("finam", "MOEX", "NASDAQ", "NYSE")),
		NewQuoteHandler(scheduler.QuoteBybit, NewStubQuoteLoader("bybit", "BYBIT")),
		NewQuoteHandler(scheduler.QuoteHyperliquid, NewStubQuoteLoader("hyperliquid", "HYPERLIQUID")),
	}
}
