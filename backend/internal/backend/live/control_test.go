package live

import "testing"

func TestTimeframeSecsAliases(t *testing.T) {
	cases := map[string]int64{"M1": 60, "M5": 300, "H1": 3600, "D1": 86400, "5min": 300, "1h": 3600}
	for tf, want := range cases {
		got, err := timeframeSecs(tf)
		if err != nil || got != want {
			t.Fatalf("timeframeSecs(%q) = %d, %v; want %d", tf, got, err, want)
		}
	}
	if _, err := timeframeSecs("bogus"); err == nil {
		t.Fatal("unknown timeframe accepted")
	}
}

func TestNormalizeMode(t *testing.T) {
	if mode, err := normalizeMode(""); err != nil || mode != "confirm" {
		t.Fatalf("default mode = %q, %v", mode, err)
	}
	if _, err := normalizeMode("chaos"); err == nil {
		t.Fatal("invalid mode accepted")
	}
}

// TestNewControlWithoutCatalog proves fix 4: a nil catalog is not wrapped into
// a non-nil store, so the resolver stays nil and StartLive answers a validation
// error instead of panicking on the first symbol lookup.
func TestNewControlWithoutCatalog(t *testing.T) {
	svc := NewControl(ControlConfig{Tick: 0})
	if svc.resolver.Store != nil {
		t.Fatalf("resolver store %#v, want nil for a nil catalog", svc.resolver.Store)
	}
}
