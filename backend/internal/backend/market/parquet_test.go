package market

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/quotefs"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/timeframe"
)

func TestScanTurnover7dSkipsCorruptSymbol(t *testing.T) {
	root := t.TempDir()
	fs, err := quotefs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	if _, err := fs.Write("BYBIT", string(timeframe.Daily), "BTCUSDT", []quotefs.Bar{
		{Datetime: day, Open: 100, High: 110, Low: 90, Close: 100, Volume: 5},
		{Datetime: day.AddDate(0, 0, 1), Open: 100, High: 110, Low: 90, Close: 200, Volume: 3},
	}); err != nil {
		t.Fatal(err)
	}

	// Write a corrupt Parquet file for another symbol; it must be skipped rather
	// than failing Turnover7d for every symbol.
	badDir := filepath.Join(root, "BYBIT", string(timeframe.Daily), "BROKEN")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "2026-12.parquet"), []byte("not parquet"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := &ParquetStore{fs: fs, turnoverTTL: 10 * time.Minute}
	got, err := store.scanTurnover7d(context.Background(), []turnoverCandidate{
		{exchange: "BYBIT", symbol: "BROKEN", newest: day.AddDate(0, 0, 1)},
		{exchange: "BYBIT", symbol: "BTCUSDT", newest: day.AddDate(0, 0, 1)},
	})
	if err != nil {
		t.Fatalf("scanTurnover7d returned error on single corrupt symbol: %v", err)
	}
	if _, ok := got["BYBIT:BROKEN"]; ok {
		t.Fatalf("corrupt symbol should be omitted, got %v", got)
	}
	if want := 100.0*5 + 200.0*3; got["BYBIT:BTCUSDT"] != want {
		t.Fatalf("BTCUSDT turnover = %v, want %v", got["BYBIT:BTCUSDT"], want)
	}
}

func TestTurnover7dCoalescesConcurrentColdCalls(t *testing.T) {
	store := &ParquetStore{turnoverTTL: 10 * time.Minute}

	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	loader := func(ctx context.Context) (map[string]float64, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return map[string]float64{"BYBIT:BTCUSDT": 42}, nil
	}

	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	vals := make(chan float64, n)

	// Start the leader first so all remaining callers hit the inflight path.
	wg.Add(1)
	go func() {
		defer wg.Done()
		m, err := store.turnover7dWithLoader(context.Background(), loader)
		if err != nil {
			errs <- err
			return
		}
		vals <- m["BYBIT:BTCUSDT"]
	}()
	<-started

	for i := 1; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, err := store.turnover7dWithLoader(context.Background(), loader)
			if err != nil {
				errs <- err
				return
			}
			vals <- m["BYBIT:BTCUSDT"]
		}()
	}

	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	close(vals)

	for err := range errs {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("loader invoked %d times for %d concurrent callers, want 1", got, n)
	}
	count := 0
	for v := range vals {
		if v != 42 {
			t.Fatalf("got turnover %v, want 42", v)
		}
		count++
	}
	if count != n {
		t.Fatalf("got %d results, want %d", count, n)
	}
}
