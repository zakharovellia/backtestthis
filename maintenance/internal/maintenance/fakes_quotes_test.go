package maintenance_test

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/maintenance"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// fakeQuoteLoader stands in for an exchange loader: it resolves the requested
// symbols (or a fixed catalog when none were named) and stores a configurable
// number of candles per instrument, reporting them page by page the way a real
// loader does.
type fakeQuoteLoader struct {
	provider string
	catalog  []string
	perLoad  int
	pages    int
	loadErr  map[string]error
	fatalErr error
	// unfinished is how many instruments hand a resume cursor back, the way a
	// loader whose run budget ended does.
	unfinished int
	mu         sync.Mutex
	loads      []string
}

func newFakeQuoteLoader(provider string, catalog ...string) *fakeQuoteLoader {
	if len(catalog) == 0 {
		catalog = []string{"AAA", "BBB"}
	}
	return &fakeQuoteLoader{provider: provider, catalog: catalog, perLoad: 3, pages: 1}
}

func (l *fakeQuoteLoader) Provider() string { return l.provider }

func (l *fakeQuoteLoader) Instruments(_ context.Context, params scheduler.QuoteParams) ([]string, error) {
	if len(params.Symbols) > 0 {
		return params.Symbols, nil
	}
	return l.catalog, nil
}

func (l *fakeQuoteLoader) Load(_ context.Context, instrument string, _ scheduler.QuoteParams,
	checkpoint json.RawMessage, report maintenance.PageReporter) (*quoteload.Cursor, error) {
	l.mu.Lock()
	l.loads = append(l.loads, instrument)
	l.mu.Unlock()
	if err := l.loadErr[instrument]; err != nil {
		return nil, err
	}
	if l.fatalErr != nil {
		return nil, l.fatalErr
	}
	if l.unfinished > 0 {
		l.unfinished--
		if !report.Report(1, instrument, &quoteload.Cursor{Timeframe: quoteload.Minute, To: 42}) {
			return nil, quoteload.ErrCancelled
		}
		return &quoteload.Cursor{Timeframe: quoteload.Minute, To: 42}, nil
	}
	if quoteload.DecodeCursor(checkpoint) != nil {
		// A resumed instrument finishes without storing anything new: the
		// cursor said the walk already reached its end.
		return nil, nil
	}
	for page := 0; page < l.pages; page++ {
		if !report.Report(l.perLoad, instrument, &quoteload.Cursor{Timeframe: quoteload.Minute}) {
			return &quoteload.Cursor{Timeframe: quoteload.Minute}, quoteload.ErrCancelled
		}
	}
	return nil, nil
}

// loadedSymbols lists the instruments the loader was asked for, in order.
func (l *fakeQuoteLoader) loadedSymbols() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.loads...)
}

// fakeQuoteLoaders builds one loader per quote job type, the way the container
// registers them.
func fakeQuoteLoaders() []maintenance.Handler {
	return maintenance.NewQuoteHandlers(
		maintenance.NamedLoader{Code: scheduler.QuoteFinam,
			Loader: newFakeQuoteLoader("finam", "SBER", "GAZP")},
		maintenance.NamedLoader{Code: scheduler.QuoteBybit,
			Loader: newFakeQuoteLoader("bybit", "BTCUSDT", "ETHUSDT")},
		maintenance.NamedLoader{Code: scheduler.QuoteHyperliquid,
			Loader: newFakeQuoteLoader("hyperliquid", "BTC", "ETH")},
	)
}
