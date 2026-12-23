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

func TestNormalizeTimeframe(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"1min", "1min", true},
		{"M5", "5min", true},
		{"H1", "1h", true},
		{"60min", "1h", true},
		{"1d", "1D", true},
		{"D1", "1D", true},
		{"7min", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := normalizeTimeframe(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("normalizeTimeframe(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
