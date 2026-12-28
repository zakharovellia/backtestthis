// Package quotefs stores OHLCV bars as Parquet partitions on a local
// filesystem: <root>/<exchange>/<interval>/<symbol>/<YYYY-MM>.parquet.
//
// A partition is an immutable-by-convention file: Write merges the bars it is
// given into the month file it replaces (read, dedupe by instant with the new
// row winning, write a temporary file, atomic rename). Files are read whole
// and filtered in memory: a month of one-minute bars of one symbol is about
// 43k rows and a fraction of a megabyte compressed, small enough that the
// filesystem itself is the index and no manifest is needed.
package quotefs

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Bar is one OHLCV candle. Datetime is the bar's opening instant in UTC.
type Bar struct {
	Datetime time.Time
	Open     float64
	High     float64
	Low      float64
	Close    float64
	Volume   float64
}

// Store reads and writes quote partitions under one root directory.
type Store struct {
	root string
}

// New opens (creating it if needed) the store rooted at root.
func New(root string) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("quotefs: пустой каталог котировок")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("quotefs: каталог %s: %w", root, err)
	}
	return &Store{root: root}, nil
}

// Root returns the store's root directory.
func (s *Store) Root() string { return s.root }

// monthLayout is the partition file name of one UTC month.
const monthLayout = "2006-01"

// pathOf builds the partition file path of one month of one series.
func (s *Store) pathOf(exchange, interval, symbol string, month time.Time) string {
	name := month.UTC().Format(monthLayout) + ".parquet"
	return filepath.Join(s.root, safeName(exchange), safeName(interval), safeName(symbol), name)
}

// lockPathOf builds the lock file path for one month partition under .locks/.
func (s *Store) lockPathOf(exchange, interval, symbol string, month time.Time) string {
	name := month.UTC().Format(monthLayout) + ".lock"
	return filepath.Join(s.root, ".locks", safeName(exchange), safeName(interval), safeName(symbol), name)
}

// seriesDir is the directory holding every partition of one series.
func (s *Store) seriesDir(exchange, interval, symbol string) string {
	return filepath.Join(s.root, safeName(exchange), safeName(interval), safeName(symbol))
}

// safeName turns an exchange, interval or symbol into one filesystem path
// element: characters outside [A-Za-z0-9._-] become '_'. The catalog symbols
// are plain tickers; the guard keeps a future odd symbol from escaping the
// root or making a nested directory.
func safeName(value string) string {
	if value == "" {
		return "_"
	}
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.TrimSpace(b.String())
	if name == "" || name == "." || name == ".." {
		return "_"
	}
	return name
}

// Write upserts bars of one series, merging them into the month partitions
// they belong to. A bar at an instant already stored replaces it, so a
// re-read page refreshes the OHLCV the way the SQL upsert did. It returns the
// number of bars written.
func (s *Store) Write(exchange, interval, symbol string, bars []Bar) (int, error) {
	if len(bars) == 0 {
		return 0, nil
	}
	byMonth := map[string][]Bar{}
	for _, bar := range bars {
		if bar.Datetime.IsZero() {
			continue
		}
		if !finite(rowOf(bar)) {
			continue
		}
		key := bar.Datetime.UTC().Format(monthLayout)
		byMonth[key] = append(byMonth[key], bar)
	}
	keys := make([]string, 0, len(byMonth))
	for key := range byMonth {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	written := 0
	for _, key := range keys {
		monthBars := byMonth[key]
		month, err := time.Parse(monthLayout, key)
		if err != nil {
			return written, fmt.Errorf("quotefs: месяц %q: %w", key, err)
		}
		if err := s.writeMonth(exchange, interval, symbol, month, monthBars); err != nil {
			return written, err
		}
		written += len(monthBars)
	}
	return written, nil
}

// writeMonth merges one month's bars into its partition file.
func (s *Store) writeMonth(exchange, interval, symbol string, month time.Time, bars []Bar) error {
	unlock, err := lockPartition(s.lockPathOf(exchange, interval, symbol, month))
	if err != nil {
		return err
	}
	defer unlock()

	path := s.pathOf(exchange, interval, symbol, month)
	merged := map[int64]row{}
	existing, err := readRows(path)
	switch {
	case err == nil:
		for _, r := range existing {
			merged[r.Time] = r
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return err
	}
	for _, bar := range bars {
		merged[bar.Datetime.UTC().UnixMilli()] = rowOf(bar)
	}
	rows := make([]row, 0, len(merged))
	for _, r := range merged {
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Time < rows[j].Time })
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("quotefs: каталог %s: %w", dir, err)
	}
	if err := writeFileAtomic(path, rows); err != nil {
		return err
	}
	return nil
}

// Bounds returns the oldest and newest stored bar of one series. A series
// with no partitions reports ok=false.
func (s *Store) Bounds(exchange, interval, symbol string) (oldest, newest time.Time, ok bool, err error) {
	files, err := s.monthFiles(exchange, interval, symbol)
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	if len(files) == 0 {
		return time.Time{}, time.Time{}, false, nil
	}
	first, err := readRows(files[0])
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	last, err := readRows(files[len(files)-1])
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	if len(first) == 0 || len(last) == 0 {
		return time.Time{}, time.Time{}, false, nil
	}
	return time.UnixMilli(first[0].Time).UTC(), time.UnixMilli(last[len(last)-1].Time).UTC(), true, nil
}

// Last returns the newest bar of one series.
func (s *Store) Last(exchange, interval, symbol string) (Bar, bool, error) {
	files, err := s.monthFiles(exchange, interval, symbol)
	if err != nil {
		return Bar{}, false, err
	}
	for i := len(files) - 1; i >= 0; i-- {
		rows, err := readRows(files[i])
		if err != nil {
			return Bar{}, false, err
		}
		if len(rows) > 0 {
			return barOf(rows[len(rows)-1]), true, nil
		}
	}
	return Bar{}, false, nil
}

// Read returns the bars of one series within the inclusive bounds, ascending.
// Missing months are skipped: a series may legitimately start later.
func (s *Store) Read(exchange, interval, symbol string, from, to time.Time) ([]Bar, error) {
	if to.Before(from) {
		return []Bar{}, nil
	}
	files, err := s.monthFiles(exchange, interval, symbol)
	if err != nil {
		return nil, err
	}
	fromMS, toMS := from.UTC().UnixMilli(), to.UTC().UnixMilli()
	bars := []Bar{}
	for _, file := range files {
		month, err := monthOfFile(file)
		if err != nil {
			return nil, err
		}
		// The partition covers [month, next month): skip it when it cannot
		// overlap the requested range.
		next := month.AddDate(0, 1, 0)
		if !next.After(from) || month.After(to) {
			continue
		}
		rows, err := readRows(file)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.Time < fromMS || r.Time > toMS {
				continue
			}
			bars = append(bars, barOf(r))
		}
	}
	return bars, nil
}

// monthFiles lists the partition files of one series, ascending by month.
func (s *Store) monthFiles(exchange, interval, symbol string) ([]string, error) {
	entries, err := os.ReadDir(s.seriesDir(exchange, interval, symbol))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("quotefs: список %s: %w", s.seriesDir(exchange, interval, symbol), err)
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".parquet") {
			continue
		}
		if _, err := time.Parse(monthLayout, strings.TrimSuffix(entry.Name(), ".parquet")); err != nil {
			continue
		}
		files = append(files, filepath.Join(s.seriesDir(exchange, interval, symbol), entry.Name()))
	}
	sort.Strings(files)
	return files, nil
}

// monthOfFile parses the UTC month a partition file covers.
func monthOfFile(path string) (time.Time, error) {
	name := strings.TrimSuffix(filepath.Base(path), ".parquet")
	month, err := time.Parse(monthLayout, name)
	if err != nil {
		return time.Time{}, fmt.Errorf("quotefs: файл %s: %w", path, err)
	}
	return month.UTC(), nil
}

// row is the on-disk shape of one bar: the instant is unix milliseconds in
// UTC so the schema stays a plain int64 and does not depend on any timezone
// convention of the reader.
type row struct {
	Time   int64   `parquet:"time"`
	Open   float64 `parquet:"open"`
	High   float64 `parquet:"high"`
	Low    float64 `parquet:"low"`
	Close  float64 `parquet:"close"`
	Volume float64 `parquet:"volume"`
}

func rowOf(bar Bar) row {
	return row{
		Time:   bar.Datetime.UTC().UnixMilli(),
		Open:   bar.Open,
		High:   bar.High,
		Low:    bar.Low,
		Close:  bar.Close,
		Volume: bar.Volume,
	}
}

func barOf(r row) Bar {
	return Bar{
		Datetime: time.UnixMilli(r.Time).UTC(),
		Open:     r.Open,
		High:     r.High,
		Low:      r.Low,
		Close:    r.Close,
		Volume:   r.Volume,
	}
}

// finite reports whether every price is a finite number; a NaN or an
// infinity would poison a backtest silently, so Write refuses it.
func finite(r row) bool {
	for _, value := range []float64{r.Open, r.High, r.Low, r.Close, r.Volume} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	return true
}
