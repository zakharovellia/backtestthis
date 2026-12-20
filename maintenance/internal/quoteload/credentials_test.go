package quoteload

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestParseFloatRejectsNonPrices(t *testing.T) {
	for _, raw := range []string{"", "NaN", "Inf", "+Inf", "-Inf", "-1", "-0.5", "abc"} {
		if value, ok := parseFloat(raw); ok {
			t.Errorf("parseFloat(%q) = %v, want the field rejected", raw, value)
		}
	}
	for raw, want := range map[string]float64{"0": 0, "1.5": 1.5, " 42 ": 42, "1e3": 1000} {
		value, ok := parseFloat(raw)
		if !ok || value != want {
			t.Errorf("parseFloat(%q) = %v %v, want %v", raw, value, ok, want)
		}
	}
}

func TestSanitizeStripsSecretsAndKeepsTheChain(t *testing.T) {
	if sanitize(nil) != nil {
		t.Error("sanitize(nil) is not nil")
	}
	inner := fmt.Errorf("%w: токен super-secret отклонён", ErrNotConfigured)
	if got := sanitize(inner); got != inner {
		t.Errorf("sanitize without secrets returned %v, want the original", got)
	}
	scrubbed := sanitize(inner, "super-secret")
	if scrubbed.Error() == inner.Error() {
		t.Error("sanitize left the error text unchanged")
	}
	if strings.Contains(scrubbed.Error(), "super-secret") {
		t.Errorf("error %q still carries the secret", scrubbed)
	}
	if !errors.Is(scrubbed, ErrNotConfigured) {
		t.Errorf("errors.Is(%v, ErrNotConfigured) = false, want the chain kept", scrubbed)
	}
}
