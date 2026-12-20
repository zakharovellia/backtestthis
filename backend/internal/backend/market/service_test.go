package market_test

import (
	"sort"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
)

// barAt builds one bar at a platform timestamp.
func barAt(stamp string, open, high, low, closePrice, volume float64) market.Bar {
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		panic(err)
	}
	return market.Bar{Datetime: at, Open: open, High: high, Low: low, Close: closePrice, Volume: volume}
}

// storedMinuteBars is the PostgreSQL side of the derived-interval fixture:
// five closed minutes 07:00..07:04.
func storedMinuteBars() []market.Bar {
	return []market.Bar{
		barAt("2026-12-04T07:00:00Z", 10, 11, 9, 10.5, 1),
		barAt("2026-12-04T07:01:00Z", 10.5, 12, 10, 11, 2),
		barAt("2026-12-04T07:02:00Z", 11, 13, 10.5, 12, 3),
		barAt("2026-12-04T07:03:00Z", 12, 12.5, 11, 11.5, 4),
		barAt("2026-12-04T07:04:00Z", 11.5, 12, 11, 11.8, 5),
	}
}

// hotMinuteBars is the streamer's side of the fixture: the fresh tail
// 07:05..07:09, a conflicting 07:02 the stored row must win, and the two
// minutes 07:20/07:22 whose buckets exist only in Redis.
func hotMinuteBars() []market.Bar {
	return []market.Bar{
		barAt("2026-12-04T07:02:00Z", 11, 99, 0.1, 50, 30),
		barAt("2026-12-04T07:05:00Z", 11.8, 12.5, 11.5, 12.2, 6),
		barAt("2026-12-04T07:06:00Z", 12.2, 13, 12, 12.8, 7),
		barAt("2026-12-04T07:07:00Z", 12.8, 13.5, 12.5, 13, 8),
		barAt("2026-12-04T07:08:00Z", 13, 13.2, 12.8, 13.1, 9),
		barAt("2026-12-04T07:09:00Z", 13.1, 14, 13, 13.9, 10),
		barAt("2026-12-04T07:20:00Z", 20, 21, 19, 20.5, 11),
		barAt("2026-12-04T07:22:00Z", 20.5, 22, 20, 21.5, 12),
	}
}

// mergedMinuteBars is the minute series both stores hold together: stored
// rows win a conflict on the same minute, and the hot layer contributes
// every minute the stored history does not hold.
func mergedMinuteBars() []market.Bar {
	byTime := map[int64]market.Bar{}
	for _, bar := range storedMinuteBars() {
		byTime[bar.Datetime.Unix()] = bar
	}
	for _, bar := range hotMinuteBars() {
		if _, exists := byTime[bar.Datetime.Unix()]; !exists {
			byTime[bar.Datetime.Unix()] = bar
		}
	}
	merged := make([]market.Bar, 0, len(byTime))
	for _, bar := range byTime {
		merged = append(merged, bar)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Datetime.Before(merged[j].Datetime) })
	return merged
}

// derivedWorld is one symbol whose minute history is split between
// PostgreSQL and the Redis hot layer.
type derivedWorld struct {
	service *market.Service
	store   *fakeStore
	hot     *fakeHot
	from    time.Time
	to      time.Time
}

func newDerivedWorld(t *testing.T) *derivedWorld {
	t.Helper()
	store := newFakeStore()
	store.calendars["MOEX"] = moexCalendar()
	sber := store.addSymbol("MOEX", "SBER", true)
	for _, bar := range storedMinuteBars() {
		store.addMinute(sber.ID, bar.Datetime, bar.Open, bar.High, bar.Low, bar.Close, bar.Volume)
	}
	hot := newFakeHot()
	hot.bars["SBER"] = hotMinuteBars()
	hot.last["SBER"] = hotMinuteBars()[len(hotMinuteBars())-1]
	return &derivedWorld{
		service: market.NewService(store, hot),
		store:   store,
		hot:     hot,
		from:    barAt("2026-12-04T07:00:00Z", 0, 0, 0, 0, 0).Datetime,
		to:      barAt("2026-12-04T07:30:00Z", 0, 0, 0, 0, 0).Datetime,
	}
}

// TestQuotesDerivedIntervalsMergeHotLayer proves every derived interval
// aggregates the stored minutes and the Redis tail together, so a bucket
// holding both keeps one open, one close, the true extremes, and the
// volume of each minute exactly once.
func TestQuotesDerivedIntervalsMergeHotLayer(t *testing.T) {
	world := newDerivedWorld(t)
	merged := mergedMinuteBars()

	for _, interval := range []string{"3min", "5min", "15min", "30min", "1h", "2h", "4h"} {
		t.Run(interval, func(t *testing.T) {
			step, ok := market.IntervalStep(interval)
			if !ok {
				t.Fatalf("IntervalStep(%q) is unknown", interval)
			}
			series, err := world.service.Quotes(t.Context(), "SBER", "MOEX", world.from, world.to, interval)
			if err != nil {
				t.Fatalf("quotes %s: %v", interval, err)
			}
			assertBars(t, series.Bars, market.Aggregate(merged, step))
		})
	}
}

// TestQuotesDerivedBucketSpansStoredAndHot pins the exact OHLCV of a bucket
// split across the two stores and of a trailing bucket only Redis holds.
func TestQuotesDerivedBucketSpansStoredAndHot(t *testing.T) {
	world := newDerivedWorld(t)
	series, err := world.service.Quotes(t.Context(), "SBER", "MOEX", world.from, world.to, "15min")
	if err != nil {
		t.Fatalf("quotes 15min: %v", err)
	}
	assertBars(t, series.Bars, []market.Bar{
		// 07:00 opens with the stored 07:00 bar, closes with the hot 07:09
		// bar, and its high/low ignore the losing hot 07:02 conflict.
		barAt("2026-12-04T07:00:00Z", 10, 14, 9, 13.9, 55),
		// 07:15 holds only the hot minutes 07:20 and 07:22.
		barAt("2026-12-04T07:15:00Z", 20, 22, 19, 21.5, 23),
	})
}

// TestQuotesDerivedIntervalsSurviveRedisFailure keeps the stored history
// answering every derived interval when the hot layer is down.
func TestQuotesDerivedIntervalsSurviveRedisFailure(t *testing.T) {
	world := newDerivedWorld(t)
	world.hot.fail = true

	series, err := world.service.Quotes(t.Context(), "SBER", "MOEX", world.from, world.to, "5min")
	if err != nil {
		t.Fatalf("quotes 5min: %v", err)
	}
	assertBars(t, series.Bars, []market.Bar{
		barAt("2026-12-04T07:00:00Z", 10, 13, 9, 11.8, 15),
	})
}

// TestLastQuoteDerivedIntervalReadsHotLayer proves the newest bucket of a
// derived interval comes from the same minute series Quotes reads: the
// trailing buckets only Redis holds, and a bucket spanning both stores.
func TestLastQuoteDerivedIntervalReadsHotLayer(t *testing.T) {
	world := newDerivedWorld(t)
	merged := mergedMinuteBars()

	for _, interval := range []string{"3min", "5min", "15min", "30min", "1h", "2h", "4h"} {
		t.Run(interval, func(t *testing.T) {
			step, ok := market.IntervalStep(interval)
			if !ok {
				t.Fatalf("IntervalStep(%q) is unknown", interval)
			}
			want := market.Aggregate(merged, step)
			last, err := world.service.LastQuote(t.Context(), "SBER", "MOEX", interval, true)
			if err != nil {
				t.Fatalf("last quote %s: %v", interval, err)
			}
			if !last.Found {
				t.Fatalf("last quote %s not found", interval)
			}
			if want := want[len(want)-1]; !sameBar(last.Bar, want) {
				t.Errorf("last quote %s = %+v, want %+v", interval, last.Bar, want)
			}
			if last.Forming {
				t.Errorf("last quote %s reported forming", interval)
			}
		})
	}

	// A bucket only Redis holds: the 07:20 minute opens the 5min bucket
	// 07:20 that PostgreSQL never saw.
	last, err := world.service.LastQuote(t.Context(), "SBER", "MOEX", "5min", false)
	if err != nil {
		t.Fatalf("last quote 5min: %v", err)
	}
	if !sameBar(last.Bar, barAt("2026-12-04T07:20:00Z", 20, 22, 19, 21.5, 23)) {
		t.Errorf("5min tail = %+v, want the hot-only 07:20 bucket", last.Bar)
	}

	// A bucket spanning both stores: the hour 07:00 opens with the stored
	// bar 07:00 and closes with the hot bar 07:22.
	last, err = world.service.LastQuote(t.Context(), "SBER", "MOEX", "1h", false)
	if err != nil {
		t.Fatalf("last quote 1h: %v", err)
	}
	if !sameBar(last.Bar, barAt("2026-12-04T07:00:00Z", 10, 22, 9, 21.5, 78)) {
		t.Errorf("1h tail = %+v, want the bucket 07:00 spanning both stores", last.Bar)
	}
}

// TestLastQuoteDerivedIntervalWithoutStoredHistory answers from the hot
// layer alone, the way Quotes does for a symbol the loader has not caught
// up with yet.
func TestLastQuoteDerivedIntervalWithoutStoredHistory(t *testing.T) {
	store := newFakeStore()
	store.calendars["MOEX"] = moexCalendar()
	store.addSymbol("MOEX", "GAZP", true)
	hot := newFakeHot()
	hot.bars["GAZP"] = []market.Bar{
		barAt("2026-12-04T07:01:00Z", 1, 2, 0.5, 1.5, 3),
		barAt("2026-12-04T07:02:00Z", 1.5, 3, 1, 2.5, 4),
	}
	hot.last["GAZP"] = hot.bars["GAZP"][1]
	service := market.NewService(store, hot)

	last, err := service.LastQuote(t.Context(), "GAZP", "MOEX", "5min", false)
	if err != nil {
		t.Fatalf("last quote 5min: %v", err)
	}
	if !last.Found || !sameBar(last.Bar, barAt("2026-12-04T07:00:00Z", 1, 3, 0.5, 2.5, 7)) {
		t.Errorf("hot-only last quote = %+v found=%v", last.Bar, last.Found)
	}
}

// TestLastQuoteDerivedIntervalSurvivesRedisFailure keeps the stored
// history answering the last derived bucket when the hot layer is down.
func TestLastQuoteDerivedIntervalSurvivesRedisFailure(t *testing.T) {
	world := newDerivedWorld(t)
	world.hot.fail = true

	last, err := world.service.LastQuote(t.Context(), "SBER", "MOEX", "5min", true)
	if err != nil {
		t.Fatalf("last quote 5min: %v", err)
	}
	if !last.Found || last.Forming || !sameBar(last.Bar, barAt("2026-12-04T07:00:00Z", 10, 13, 9, 11.8, 15)) {
		t.Errorf("stored-only last quote = %+v found=%v forming=%v", last.Bar, last.Found, last.Forming)
	}
}
