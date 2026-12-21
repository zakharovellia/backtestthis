package live

import (
	"encoding/json"
	"testing"
)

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

func TestSplitLiveParams(t *testing.T) {
	flatStrat, flatInd := splitLiveParams(json.RawMessage(`{"window":3,"min_trend_pct":0.02}`))
	if flatStrat["window"] != float64(3) || len(flatInd) != 0 {
		t.Fatalf("flat params = %#v / %#v", flatStrat, flatInd)
	}

	nestedStrat, nestedInd := splitLiveParams(json.RawMessage(`{"strategy":{"use_stop":true},"indicators":{"swings":{"window":4}}}`))
	if nestedStrat["use_stop"] != true {
		t.Fatalf("nested strategy params = %#v", nestedStrat)
	}
	swings, ok := nestedInd["swings"].(map[string]any)
	if !ok || swings["window"] != float64(4) {
		t.Fatalf("nested indicator params = %#v", nestedInd)
	}
}
