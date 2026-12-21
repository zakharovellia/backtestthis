package backtests

import "testing"

func TestParseBoundDateOnly(t *testing.T) {
	start, err := parseBound("2026-12-20", false)
	if err != nil {
		t.Fatal(err)
	}
	end, err := parseBound("2026-12-20", true)
	if err != nil {
		t.Fatal(err)
	}
	if start.Format("2006-01-02") != "2026-12-20" || end.Sub(start).Hours() < 23.9 {
		t.Fatalf("unexpected bounds %v %v", start, end)
	}
}
