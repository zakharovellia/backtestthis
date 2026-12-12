package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestGrid(t *testing.T) {
	at, err := time.Parse(time.RFC3339, "2026-12-03T10:17:43+03:00")
	if err != nil {
		t.Fatal(err)
	}
	if got := MinuteStart(at); !got.Equal(time.Date(2026, 12, 3, 7, 17, 0, 0, time.UTC)) {
		t.Fatalf("MinuteStart: %s", got)
	}
	if got := HourStart(at); !got.Equal(time.Date(2026, 12, 3, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("HourStart: %s", got)
	}
}

func TestDayStartUsesExchangeTimezone(t *testing.T) {
	moscow, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339, "2026-12-03T23:30:00Z")
	if err != nil {
		t.Fatal(err)
	}
	got := DayStart(at, moscow)
	want := time.Date(2026, 12, 3, 21, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("DayStart: %s, ожидалось %s", got, want)
	}
}

func TestStampMarshal(t *testing.T) {
	stamp := NewStamp(time.Date(2026, 12, 3, 10, 17, 43, 999000000, time.UTC))
	raw, err := json.Marshal(stamp)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `"2026-12-03T10:17:43Z"` {
		t.Fatalf("Marshal: %s", raw)
	}

	var parsed Stamp
	if err := json.Unmarshal([]byte(`"2026-12-03T13:17:43+03:00"`), &parsed); err != nil {
		t.Fatal(err)
	}
	if !parsed.Time().Equal(time.Date(2026, 12, 3, 10, 17, 43, 0, time.UTC)) {
		t.Fatalf("Unmarshal: %s", parsed.Time())
	}
}

func TestOpenSnapshotWireFormat(t *testing.T) {
	snapshot := OpenSnapshot{
		Bar: Bar{
			Datetime: NewStamp(time.Date(2026, 12, 3, 10, 17, 0, 0, time.UTC)),
			Open:     10,
			High:     12,
			Low:      9,
			Close:    11,
			Volume:   10,
		},
		UpdatedAt: NewStamp(time.Date(2026, 12, 3, 10, 17, 43, 0, time.UTC)),
		Closed:    true,
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"bar":{"datetime":"2026-12-03T10:17:00Z","open":10,"high":12,"low":9,"close":11,"volume":10},` +
		`"updated_at":"2026-12-03T10:17:43Z","closed":true}`
	if string(raw) != want {
		t.Fatalf("snapshot:\n%s\nожидалось:\n%s", raw, want)
	}
}

func TestKeys(t *testing.T) {
	if OpenKey("SBER") != "live:open:SBER" {
		t.Fatalf("OpenKey: %s", OpenKey("SBER"))
	}
	if BarsKey("SBER") != "live:bars:SBER:1min" {
		t.Fatalf("BarsKey: %s", BarsKey("SBER"))
	}
}
