package quotefs

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func barAt(t time.Time, close float64) Bar {
	return Bar{Datetime: t, Open: 10, High: 12, Low: 9, Close: close, Volume: 100}
}

func TestWriteReadRoundTrip(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	jan := time.Date(2026, 1, 31, 23, 59, 0, 0, time.UTC)
	feb := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	bars := []Bar{
		barAt(jan.Add(-2*time.Minute), 1),
		barAt(jan.Add(-time.Minute), 2),
		barAt(jan, 3),
		barAt(feb, 4),
	}
	written, err := store.Write("BYBIT", "1min", "BTCUSDT", bars)
	if err != nil {
		t.Fatal(err)
	}
	if written != len(bars) {
		t.Fatalf("written %d, want %d", written, len(bars))
	}
	oldest, newest, ok, err := store.Bounds("BYBIT", "1min", "BTCUSDT")
	if err != nil || !ok {
		t.Fatalf("bounds ok=%v err=%v", ok, err)
	}
	if !oldest.Equal(jan.Add(-2*time.Minute)) || !newest.Equal(feb) {
		t.Fatalf("bounds %s..%s", oldest, newest)
	}
	last, ok, err := store.Last("BYBIT", "1min", "BTCUSDT")
	if err != nil || !ok || !last.Datetime.Equal(feb) || last.Close != 4 {
		t.Fatalf("last %+v ok=%v err=%v", last, ok, err)
	}
	read, err := store.Read("BYBIT", "1min", "BTCUSDT", jan.Add(-time.Minute), feb)
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 3 {
		t.Fatalf("read %d bars, want 3: %+v", len(read), read)
	}
	if !read[0].Datetime.Equal(jan.Add(-time.Minute)) || read[2].Close != 4 {
		t.Fatalf("read range %+v", read)
	}
	// The month files are named after the UTC month, compressed, and the
	// series directory holds one file per touched month.
	dir := filepath.Join(store.Root(), "BYBIT", "1min", "BTCUSDT")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("month files %d, want 2", len(entries))
	}
}

func TestWriteReplacesExistingInstant(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 3, 5, 10, 0, 0, 0, time.UTC)
	if _, err := store.Write("BYBIT", "1min", "BTCUSDT", []Bar{barAt(at, 100)}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Write("BYBIT", "1min", "BTCUSDT", []Bar{barAt(at, 101), barAt(at.Add(time.Minute), 102)}); err != nil {
		t.Fatal(err)
	}
	bars, err := store.Read("BYBIT", "1min", "BTCUSDT", at.Add(-time.Hour), at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 2 || bars[0].Close != 101 || bars[1].Close != 102 {
		t.Fatalf("bars %+v, want the corrected close and the new minute", bars)
	}
}

func TestReadSkipsMissingMonths(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	oct := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	dec := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	if _, err := store.Write("MOEX", "1min", "SBER", []Bar{barAt(oct, 1), barAt(dec, 2)}); err != nil {
		t.Fatal(err)
	}
	bars, err := store.Read("MOEX", "1min", "SBER", oct.Add(-time.Hour), dec.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 2 {
		t.Fatalf("bars %d, want 2", len(bars))
	}
	// Outside the stored range nothing is returned and Bounds on an unknown
	// series reports ok=false without an error.
	empty, err := store.Read("MOEX", "1min", "SBER", dec.Add(48*time.Hour), dec.Add(72*time.Hour))
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty read %v err=%v", empty, err)
	}
	if _, _, ok, err := store.Bounds("MOEX", "1min", "NOPE"); err != nil || ok {
		t.Fatalf("unknown series bounds ok=%v err=%v", ok, err)
	}
}

func TestOddSymbolStaysInsideRoot(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	if _, err := store.Write("MOEX", "1min", "BR@MISX/..", []Bar{barAt(at, 1)}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(store.Root(), "MOEX", "1min")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "BR_MISX_.." {
		t.Fatalf("series dir %v", entries)
	}
	bars, err := store.Read("MOEX", "1min", "BR@MISX/..", at, at)
	if err != nil || len(bars) != 1 {
		t.Fatalf("bars %v err=%v", bars, err)
	}
}

func TestWriteRefusesNonFiniteBars(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	bad := barAt(at, 1)
	bad.High = math.NaN()
	written, err := store.Write("BYBIT", "1min", "ETHUSDT", []Bar{bad, barAt(at.Add(time.Minute), 2)})
	if err != nil {
		t.Fatal(err)
	}
	if written != 1 {
		t.Fatalf("written %d, want only the finite bar", written)
	}
}

func TestWriteConcurrentSameMonth(t *testing.T) {
	root := t.TempDir()
	storeA, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	storeB, err := New(root)
	if err != nil {
		t.Fatal(err)
	}

	const workers = 16
	const barsPerWorker = 10
	base := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			st := storeA
			if worker%2 == 1 {
				st = storeB
			}
			bars := make([]Bar, 0, barsPerWorker)
			for i := 0; i < barsPerWorker; i++ {
				offset := time.Duration(worker*barsPerWorker+i) * time.Minute
				bars = append(bars, barAt(base.Add(offset), float64(worker*barsPerWorker+i)))
			}
			if _, err := st.Write("BYBIT", "1min", "BTCUSDT", bars); err != nil {
				errs <- fmt.Errorf("worker %d: %w", worker, err)
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	got, err := storeA.Read("BYBIT", "1min", "BTCUSDT", base, base.Add(workers*barsPerWorker*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want := workers * barsPerWorker
	if len(got) != want {
		t.Fatalf("read %d bars after concurrent writes, want %d (lost update!)", len(got), want)
	}
}

func TestReadCorruptParquetReturnsErrorWithoutPanic(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(store.Root(), "BYBIT", "1D", "BROKEN")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-12.parquet"), []byte("not parquet"), 0o644); err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if _, err := store.Read("BYBIT", "1D", "BROKEN", from, to); err == nil {
		t.Fatalf("expected error reading corrupt parquet file, got nil")
	}
}
