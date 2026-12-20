package maintenance_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/maintenance"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// recordReporter is an in-memory maintenance.Reporter: it records every
// progress and checkpoint the handler publishes and can stop the run.
type recordReporter struct {
	progresses  []maintenance.Progress
	checkpoints []string
	stopAt      int
	cancelled   bool
	calls       int
}

func (r *recordReporter) Report(progress maintenance.Progress, checkpoint json.RawMessage) bool {
	r.calls++
	r.progresses = append(r.progresses, progress)
	r.checkpoints = append(r.checkpoints, string(checkpoint))
	if r.stopAt > 0 && r.calls >= r.stopAt {
		r.cancelled = true
	}
	return !r.cancelled
}

func (r *recordReporter) Cancelled() bool { return r.cancelled }

// lastProgress is the newest progress the handler published.
func (r *recordReporter) lastProgress() maintenance.Progress {
	return r.progresses[len(r.progresses)-1]
}

// lastCheckpoint decodes the newest checkpoint the handler published.
func (r *recordReporter) lastCheckpoint(t *testing.T) map[string]any {
	t.Helper()
	var checkpoint map[string]any
	if err := json.Unmarshal([]byte(r.checkpoints[len(r.checkpoints)-1]), &checkpoint); err != nil {
		t.Fatalf("checkpoint %q: %v", r.checkpoints[len(r.checkpoints)-1], err)
	}
	return checkpoint
}

func quoteJobContext(t *testing.T, code string, params string) maintenance.JobContext {
	t.Helper()
	return maintenance.JobContext{
		JobID: uuid.New(), RunID: uuid.New(), Name: code, JobType: code,
		Params: json.RawMessage(params),
	}
}

func TestQuoteHandlerSkipsAFailedInstrumentAndKeepsGoing(t *testing.T) {
	loader := newFakeQuoteLoader("bybit", "AAA", "BAD", "CCC")
	loader.loadErr = map[string]error{"BAD": errors.New("delisted instrument")}
	handler := maintenance.NewQuoteHandler(scheduler.QuoteBybit, loader)
	reporter := &recordReporter{}

	result, err := handler.Run(t.Context(),
		quoteJobContext(t, scheduler.QuoteBybit, `{"symbols":[],"depth_mode":"days","depth_days":7}`),
		reporter)
	if err != nil {
		t.Fatalf("error %v, want the run to survive one failing instrument", err)
	}
	var view map[string]any
	if err := json.Unmarshal(result, &view); err != nil {
		t.Fatalf("result %s: %v", result, err)
	}
	if view["failed_instruments"] != float64(1) {
		t.Errorf("failed_instruments %v, want the one failure", view["failed_instruments"])
	}
	if view["instruments"] != float64(3) {
		t.Errorf("instruments %v", view["instruments"])
	}
	failures, ok := view["failures"].([]any)
	if !ok || len(failures) != 1 {
		t.Fatalf("failures %v, want the instrument and its cause", view["failures"])
	}
	if cause, ok := failures[0].(map[string]any); !ok || cause["symbol"] != "BAD" {
		t.Errorf("failure %v, want it named", failures[0])
	}
	// The walk skipped the failing instrument and loaded the one after it.
	loaded := loader.loadedSymbols()
	if len(loaded) != 3 || loaded[0] != "AAA" || loaded[1] != "BAD" || loaded[2] != "CCC" {
		t.Errorf("loaded %v, want the whole list attempted", loaded)
	}
	if got := reporter.lastProgress(); got.ProcessedInstruments != 3 || got.CandlesLoaded != 6 {
		t.Errorf("progress %+v, want the three instruments and their pages", got)
	}
}

func TestQuoteHandlerFailsTheRunWhenNothingLoaded(t *testing.T) {
	loader := newFakeQuoteLoader("bybit", "AAA")
	loader.loadErr = map[string]error{"AAA": errors.New("delisted instrument")}
	handler := maintenance.NewQuoteHandler(scheduler.QuoteBybit, loader)
	_, err := handler.Run(t.Context(),
		quoteJobContext(t, scheduler.QuoteBybit, `{"symbols":[],"depth_mode":"days","depth_days":7}`),
		&recordReporter{})
	if !errors.Is(err, maintenance.ErrAllInstrumentsFailed) {
		t.Fatalf("error %v, want the whole run failed", err)
	}
}

func TestQuoteHandlerStopsOnAFatalError(t *testing.T) {
	loader := newFakeQuoteLoader("finam", "AAA", "BBB")
	loader.fatalErr = fmt.Errorf("%w: нет секрета token", quoteload.ErrNotConfigured)
	handler := maintenance.NewQuoteHandler(scheduler.QuoteFinam, loader)
	_, err := handler.Run(t.Context(),
		quoteJobContext(t, scheduler.QuoteFinam, `{"symbols":[],"depth_mode":"days","depth_days":7}`),
		&recordReporter{})
	if !errors.Is(err, quoteload.ErrNotConfigured) {
		t.Fatalf("error %v, want the configuration error to end the run", err)
	}
	// The first instrument failed and the walk stopped there: a missing
	// credential fails every remaining instrument the same way.
	if loaded := loader.loadedSymbols(); len(loaded) != 1 {
		t.Errorf("loaded %v, want the walk to stop at the first instrument", loaded)
	}
}

func TestQuoteHandlerResumesFromTheCheckpoint(t *testing.T) {
	loader := newFakeQuoteLoader("bybit", "AAA", "BBB", "CCC")
	handler := maintenance.NewQuoteHandler(scheduler.QuoteBybit, loader)
	reporter := &recordReporter{}
	job := quoteJobContext(t, scheduler.QuoteBybit, `{"symbols":[],"depth_mode":"days","depth_days":7}`)
	// The checkpoint of a run that finished two instruments of three: the
	// cursor names the next instrument, not a position in a list.
	job.Checkpoint = json.RawMessage(`{"symbol":"CCC"}`)

	if _, err := handler.Run(t.Context(), job, reporter); err != nil {
		t.Fatal(err)
	}
	loaded := loader.loadedSymbols()
	if len(loaded) != 1 || loaded[0] != "CCC" {
		t.Fatalf("loaded %v, want only the remaining instrument", loaded)
	}
	if got := reporter.progresses[0]; got.ProcessedInstruments != 2 || got.CandlesLoaded != 0 || got.CurrentSymbol != "CCC" {
		t.Errorf("first progress %+v, want the resolved position and this run's counters", got)
	}
	if got := reporter.lastProgress(); got.ProcessedInstruments != 3 || got.CandlesLoaded != 3 {
		t.Errorf("last progress %+v, want the carried position plus the new page", got)
	}
}

func TestQuoteHandlerResumesBySymbolWhenTheCatalogShifts(t *testing.T) {
	// "NEW" was listed after the checkpoint was written. An index into the
	// old catalog would now name the wrong instrument, so the resume must
	// find "BBB" by name.
	loader := newFakeQuoteLoader("bybit", "AAA", "NEW", "BBB", "CCC")
	handler := maintenance.NewQuoteHandler(scheduler.QuoteBybit, loader)
	reporter := &recordReporter{}
	job := quoteJobContext(t, scheduler.QuoteBybit, `{"symbols":[],"depth_mode":"days","depth_days":7}`)
	job.Checkpoint = json.RawMessage(`{"symbol":"BBB","bars":{"tf":"1min","to":42}}`)

	if _, err := handler.Run(t.Context(), job, reporter); err != nil {
		t.Fatal(err)
	}
	loaded := loader.loadedSymbols()
	if len(loaded) != 2 || loaded[0] != "BBB" || loaded[1] != "CCC" {
		t.Fatalf("loaded %v, want BBB resumed at its new position and CCC after it", loaded)
	}
	// The saved Bars cursor was handed to the loader, which finished BBB
	// without relisting it, and only CCC stored candles in this run.
	if got := reporter.progresses[0]; got.ProcessedInstruments != 2 || got.CurrentSymbol != "BBB" {
		t.Errorf("first progress %+v, want BBB resolved by name at index 2", got)
	}
	if got := reporter.lastProgress(); got.CandlesLoaded != 3 {
		t.Errorf("last progress %+v, want only the candles of CCC", got)
	}
}

func TestQuoteHandlerRewindsWhenTheSavedSymbolIsDelisted(t *testing.T) {
	loader := newFakeQuoteLoader("bybit", "AAA", "BBB")
	handler := maintenance.NewQuoteHandler(scheduler.QuoteBybit, loader)
	reporter := &recordReporter{}
	job := quoteJobContext(t, scheduler.QuoteBybit, `{"symbols":[],"depth_mode":"days","depth_days":7}`)
	// The saved symbol left the catalog. Its cursor must not go to another
	// instrument: a reopened symbol is not the symbol that was being loaded.
	job.Checkpoint = json.RawMessage(`{"symbol":"OLD","bars":{"tf":"1D","to":99}}`)

	if _, err := handler.Run(t.Context(), job, reporter); err != nil {
		t.Fatal(err)
	}
	loaded := loader.loadedSymbols()
	if len(loaded) != 2 || loaded[0] != "AAA" || loaded[1] != "BBB" {
		t.Fatalf("loaded %v, want the whole list from the head", loaded)
	}
	if got := reporter.progresses[0]; got.ProcessedInstruments != 0 || got.CurrentSymbol != "AAA" {
		t.Errorf("first progress %+v, want the rewind to the head", got)
	}
	// Both instruments loaded their pages: the foreign Daily cursor was not
	// reused, which would have finished AAA without storing anything.
	if got := reporter.lastProgress(); got.CandlesLoaded != 6 {
		t.Errorf("last progress %+v, want every instrument loaded from the head", got)
	}
}

func TestQuoteHandlerPublishesThePageCursor(t *testing.T) {
	loader := newFakeQuoteLoader("bybit", "AAA")
	loader.perLoad = 10
	handler := maintenance.NewQuoteHandler(scheduler.QuoteBybit, loader)
	reporter := &recordReporter{}
	if _, err := handler.Run(t.Context(),
		quoteJobContext(t, scheduler.QuoteBybit, `{"symbols":[],"depth_mode":"days","depth_days":7}`),
		reporter); err != nil {
		t.Fatal(err)
	}
	// One page per instrument, then the final report: every intermediate
	// checkpoint carries the loader cursor so a crash resumes mid-instrument.
	var sawBars bool
	for _, raw := range reporter.checkpoints {
		var checkpoint map[string]any
		if err := json.Unmarshal([]byte(raw), &checkpoint); err != nil {
			t.Fatalf("checkpoint %q: %v", raw, err)
		}
		if bars, ok := checkpoint["bars"].(map[string]any); ok {
			sawBars = true
			if bars["tf"] != "1min" {
				t.Errorf("bars %v, want the timeframe named", bars)
			}
		}
	}
	if !sawBars {
		t.Error("no published checkpoint carried the loader cursor")
	}
}

func TestQuoteHandlerReturnsTheCursorOfAnUnfinishedInstrument(t *testing.T) {
	loader := newFakeQuoteLoader("bybit", "AAA", "BBB")
	loader.unfinished = 1
	handler := maintenance.NewQuoteHandler(scheduler.QuoteBybit, loader)
	reporter := &recordReporter{}
	result, err := handler.Run(t.Context(),
		quoteJobContext(t, scheduler.QuoteBybit, `{"symbols":[],"depth_mode":"max"}`), reporter)
	if err != nil {
		t.Fatal(err)
	}
	// The unfinished instrument ends the run after its cursor is published, so
	// the next run resumes inside it instead of starting the exchange over.
	checkpoint := reporter.lastCheckpoint(t)
	if checkpoint["symbol"] != "AAA" {
		t.Errorf("checkpoint %s, want the unfinished symbol", checkpoint)
	}
	bars, ok := checkpoint["bars"].(map[string]any)
	if !ok || bars["to"] == nil {
		t.Errorf("checkpoint %s, want the loader cursor kept", checkpoint)
	}
	var view map[string]any
	if err := json.Unmarshal(result, &view); err != nil {
		t.Fatalf("result %s: %v", result, err)
	}
	if view["instruments"] != float64(2) {
		t.Errorf("result %v, want the whole instrument count", view)
	}
	if loaded := loader.loadedSymbols(); len(loaded) != 1 {
		t.Errorf("loaded %v, want the walk to stop at the unfinished instrument", loaded)
	}
}

func TestQuoteHandlerStopsOnCancellation(t *testing.T) {
	loader := newFakeQuoteLoader("bybit", "AAA", "BBB")
	handler := maintenance.NewQuoteHandler(scheduler.QuoteBybit, loader)
	// The second report ends the run: the page of the first instrument already
	// landed, and the handler must stop before asking for the second.
	reporter := &recordReporter{stopAt: 3}
	_, err := handler.Run(t.Context(),
		quoteJobContext(t, scheduler.QuoteBybit, `{"symbols":[],"depth_mode":"days","depth_days":7}`),
		reporter)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want the cancellation reported", err)
	}
	if loaded := loader.loadedSymbols(); len(loaded) != 1 {
		t.Errorf("loaded %v, want the walk stopped after the first instrument", loaded)
	}
}

func TestQuoteHandlerRejectsUnknownParams(t *testing.T) {
	handler := maintenance.NewQuoteHandler(scheduler.QuoteBybit, newFakeQuoteLoader("bybit"))
	_, err := handler.Run(t.Context(),
		quoteJobContext(t, scheduler.QuoteBybit, `{"symbols":[],"depth_mode":"forever"}`),
		&recordReporter{})
	if err == nil {
		t.Fatal("the handler accepted an unknown depth mode")
	}
}

func TestQuoteHandlerClearsTheCheckpointAfterAPass(t *testing.T) {
	handler := maintenance.NewQuoteHandler(scheduler.QuoteBybit, newFakeQuoteLoader("bybit", "AAA"))
	reporter := &recordReporter{}
	if _, err := handler.Run(t.Context(),
		quoteJobContext(t, scheduler.QuoteBybit, `{"symbols":[],"depth_mode":"days","depth_days":7}`),
		reporter); err != nil {
		t.Fatal(err)
	}
	// The finished pass rewinds the cursor so the next run starts from the head
	// of the list, where the per-instrument bounds make the walk cheap.
	checkpoint := reporter.lastCheckpoint(t)
	if len(checkpoint) != 0 {
		t.Errorf("checkpoint %s, want it cleared after a full pass", checkpoint)
	}
	if got := reporter.lastProgress(); got.CandlesLoaded != 3 {
		t.Errorf("progress %+v, want the candles of the finished pass kept", got)
	}
}
