// Package quoteload fills the stored candle history from the exchanges the
// platform follows: Finam, Bybit, and Hyperliquid. It owns the three exchange
// clients, their request pacing and retry policy, the window chunking, and the
// idempotent PostgreSQL upsert. The maintenance executor drives it through the
// quote handler: the loader publishes every stored page with the instrument's
// resume cursor, so a crash, a lease recovery, or a cancellation resumes from
// where the load stopped instead of starting the exchange over.
package quoteload

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrNotConfigured marks a missing credential or endpoint: the run cannot work
// at all until the platform is configured, so the whole run stops instead of
// failing every instrument the same way.
var ErrNotConfigured = errors.New("загрузчик котировок не настроен")

// ErrRefused marks an answer the exchange sent but the loader cannot use, and
// an instrument the exchange does not serve.
var ErrRefused = errors.New("exchange refused the request")

// ErrStatus marks a non-2xx answer.
var ErrStatus = errors.New("exchange answered with an error status")

// ErrCancelled marks work the loader stopped because the run was cancelled or
// its lease was lost. It never wraps a context error: an interrupted run must
// not be reported as a timeout.
var ErrCancelled = errors.New("загрузка отменена")

// fatalError marks an error the whole run must stop on. The quote handler
// checks for it and ends the run instead of recording it against one
// instrument: a missing credential fails every remaining instrument the same
// way.
type fatalError struct{ err error }

func (e fatalError) Error() string { return e.err.Error() }

func (e fatalError) Unwrap() error { return e.err }

// Fatal reports that the run must stop.
func (e fatalError) Fatal() bool { return true }

// fatal marks the error as run-wide, keeping the original for errors.Is.
func fatal(err error) error {
	if err == nil {
		return nil
	}
	return fatalError{err: err}
}

// Timeframe is one interval the quotes table stores. The DB constraint of
// backtestthis.quotes allows exactly these two values; every other interval
// the API serves is aggregated from minute bars.
type Timeframe string

// The stored timeframes, in load order.
const (
	Minute Timeframe = "1min"
	Daily  Timeframe = "1D"
)

// Timeframes lists the stored intervals in load order.
var Timeframes = []Timeframe{Minute, Daily}

// Step returns the width of one candle of the timeframe.
func (t Timeframe) Step() time.Duration {
	if t == Daily {
		return 24 * time.Hour
	}
	return time.Minute
}

// Candle is one closed OHLCV bar. Time is the bar's opening instant in UTC.
type Candle struct {
	Time   time.Time
	Open   float64
	High   float64
	Low    float64
	Close  float64
	Volume float64
}

// Instrument is the catalog identity of one instrument: the symbols row plus
// the provider mapping that names it at the exchange.
type Instrument struct {
	ID       uuid.UUID
	Exchange string
	Symbol   string
	// ExternalSymbol and ExternalMarket are the names the provider uses: the
	// Bybit ticker, the Hyperliquid coin, the Finam ticker and its MIC.
	ExternalSymbol string
	ExternalMarket string
	// Kind is the instrument type the provider reports, stored for the catalog
	// when the symbol row is new. A job-named symbol has no reported type.
	Kind *string
}

// Bounds is the stored range of one instrument and timeframe.
type Bounds struct {
	Oldest time.Time
	Newest time.Time
	Exists bool
}

// IntervalSpec is how one exchange serves one stored timeframe: the API name of
// the interval, the most candles one request may return, and the deepest history
// the exchange publishes. A zero Depth means the exchange publishes none and the
// loader walks back until the exchange runs out.
type IntervalSpec struct {
	Name  string
	Limit int
	Depth time.Duration
}

// Span is the wall time one full response of the interval covers.
func (s IntervalSpec) Span(step time.Duration) time.Duration {
	return time.Duration(s.Limit) * step
}

// CandlesRequest asks one exchange for the candles of one instrument within
// the inclusive window [From, To]. Limit is never above the interval's own
// limit.
type CandlesRequest struct {
	Instrument Instrument
	Timeframe  Timeframe
	From       time.Time
	To         time.Time
	Limit      int
}

// Source is one exchange's public API: instrument discovery and candle
// history. A source paces its own requests, so it is safe for concurrent use
// even though the executor drives one loader at a time.
type Source interface {
	// Provider is the provider code the platform catalog stores.
	Provider() string
	// Resolve builds the catalog identity of a symbol a job names, used when
	// the catalog has no mapping for it yet. A symbol the exchange cannot serve
	// is an error naming the accepted form.
	Resolve(symbol string) (Instrument, error)
	// Instruments lists the tradable instruments the exchange serves now.
	Instruments(ctx context.Context) ([]Instrument, error)
	// Interval describes how the exchange serves one stored timeframe.
	Interval(tf Timeframe) IntervalSpec
	// Candles reads the closed candles of the inclusive window. It never asks
	// for more than the interval's limit and returns them ascending.
	Candles(ctx context.Context, req CandlesRequest) ([]Candle, error)
}

// Store is the PostgreSQL surface the loader needs: the provider endpoint and
// connection rows, the symbol catalog, and the quotes table.
type Store interface {
	// Endpoint resolves the active endpoint URL of a provider channel.
	Endpoint(ctx context.Context, provider, channel string) (string, bool, error)
	// ServiceSecret resolves a secret field of the provider's platform
	// connection, or reports that the provider has none configured.
	ServiceSecret(ctx context.Context, provider, field string) (string, bool, error)
	// Instrument reads the catalog mapping of a provider symbol.
	Instrument(ctx context.Context, provider, symbol string) (Instrument, bool, error)
	// EnsureInstruments creates or refreshes the catalog rows and mappings of
	// the instruments and returns them with their ids.
	EnsureInstruments(ctx context.Context, provider string, instruments []Instrument) ([]Instrument, error)
	// Bounds reads the stored range of one instrument and timeframe.
	Bounds(ctx context.Context, symbolID uuid.UUID, tf Timeframe) (Bounds, error)
	// UpsertCandles writes the candles idempotently and reports how many rows
	// the statement stored.
	UpsertCandles(ctx context.Context, symbolID uuid.UUID, tf Timeframe, candles []Candle) (int, error)
}
