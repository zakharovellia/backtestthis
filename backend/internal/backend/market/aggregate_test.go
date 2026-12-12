package market_test

import (
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
)

// minuteBars builds one bar per minute: minute i gets open=close=i,
// high=i+0.5, low=i-0.5, volume=1.
func minuteBars(from string, count int) []market.Bar {
	start, err := time.Parse(time.RFC3339, from)
	if err != nil {
		panic(err)
	}
	bars := make([]market.Bar, 0, count)
	for i := range count {
		bars = append(bars, market.Bar{
			Datetime: start.Add(time.Duration(i) * time.Minute),
			Open:     float64(i),
			High:     float64(i) + 0.5,
			Low:      float64(i) - 0.5,
			Close:    float64(i),
			Volume:   1,
		})
	}
	return bars
}

func sameBar(a, b market.Bar) bool {
	return a.Datetime.Equal(b.Datetime) &&
		a.Open == b.Open && a.High == b.High && a.Low == b.Low && a.Close == b.Close && a.Volume == b.Volume
}

func assertBars(t *testing.T, got []market.Bar, want []market.Bar) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%d bars, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if !sameBar(got[i], want[i]) {
			t.Errorf("bar %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestAggregateFiveMinutes(t *testing.T) {
	// 07:00..07:14 fold into three 5-minute buckets.
	got := market.Aggregate(minuteBars("2026-12-04T07:00:00Z", 15), 5*time.Minute)
	assertBars(t, got, []market.Bar{
		{Datetime: time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC), Open: 0, High: 4.5, Low: -0.5, Close: 4, Volume: 5},
		{Datetime: time.Date(2026, 12, 4, 7, 5, 0, 0, time.UTC), Open: 5, High: 9.5, Low: 4.5, Close: 9, Volume: 5},
		{Datetime: time.Date(2026, 12, 4, 7, 10, 0, 0, time.UTC), Open: 10, High: 14.5, Low: 9.5, Close: 14, Volume: 5},
	})
}

func TestAggregateOneHour(t *testing.T) {
	got := market.Aggregate(minuteBars("2026-12-04T07:00:00Z", 15), time.Hour)
	assertBars(t, got, []market.Bar{
		{Datetime: time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC), Open: 0, High: 14.5, Low: -0.5, Close: 14, Volume: 15},
	})
}

func TestAggregatePartialBucket(t *testing.T) {
	// 07:02..07:04 fold into the 07:00 bucket that started before the
	// requested range.
	got := market.Aggregate(minuteBars("2026-12-04T07:02:00Z", 3), 5*time.Minute)
	assertBars(t, got, []market.Bar{
		{Datetime: time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC), Open: 0, High: 2.5, Low: -0.5, Close: 2, Volume: 3},
	})
}

func TestAggregateUnsortedInput(t *testing.T) {
	bars := minuteBars("2026-12-04T07:00:00Z", 3)
	bars[0], bars[2] = bars[2], bars[0]
	got := market.Aggregate(bars, 5*time.Minute)
	if len(got) != 1 || !got[0].Datetime.Equal(time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC)) || got[0].Close != 2 {
		t.Errorf("unsorted input folded to %+v", got)
	}
}

func TestAggregateEmpty(t *testing.T) {
	if got := market.Aggregate(nil, 5*time.Minute); len(got) != 0 {
		t.Errorf("empty input gave %+v", got)
	}
}

func TestAggregateDuplicateMinute(t *testing.T) {
	bars := minuteBars("2026-12-04T07:00:00Z", 1)
	bars = append(bars, market.Bar{
		Datetime: bars[0].Datetime,
		Open:     9, High: 11, Low: 8, Close: 10, Volume: 2,
	})
	got := market.Aggregate(bars, 5*time.Minute)
	assertBars(t, got, []market.Bar{
		{Datetime: time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC), Open: 0, High: 11, Low: -0.5, Close: 10, Volume: 3},
	})
}

func TestKnownIntervals(t *testing.T) {
	for _, interval := range []string{"1min", "3min", "5min", "15min", "30min", "1h", "2h", "4h", "1D"} {
		if !market.KnownInterval(interval) {
			t.Errorf("interval %q rejected", interval)
		}
	}
	for _, interval := range []string{"7min", "1w", "", "1MIN"} {
		if market.KnownInterval(interval) {
			t.Errorf("interval %q accepted", interval)
		}
	}
	if _, ok := market.IntervalStep("5min"); !ok {
		t.Error("5min has no step")
	}
	if _, ok := market.IntervalStep("1D"); ok {
		t.Error("1D must aggregate from stored rows, not a step")
	}
}
