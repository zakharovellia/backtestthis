package finamcatalog_test

import (
	"testing"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/finamcatalog"
)

func TestKeepAcceptsOnlyMoscowStocksAndFutures(t *testing.T) {
	ptr := func(value string) *string { return &value }
	cases := []struct {
		name     string
		mic      string
		asset    *string
		wantOK   bool
		wantCode string
	}{
		{"moscow equities", finamcatalog.MICMoscow, ptr("EQUITIES"), true, finamcatalog.ExchangeMOEX},
		{"derivatives futures", finamcatalog.MICDerivatives, ptr("FUTURES"), true, finamcatalog.ExchangeMOEX},
		{"moscow futures", finamcatalog.MICMoscow, ptr("FUTURES"), false, ""},
		{"derivatives equities", finamcatalog.MICDerivatives, ptr("EQUITIES"), false, ""},
		{"moscow bonds", finamcatalog.MICMoscow, ptr("BONDS"), false, ""},
		{"derivatives indices", finamcatalog.MICDerivatives, ptr("INDICES"), false, ""},
		{"other venue", "RUSX", ptr("EQUITIES"), false, ""},
		{"foreign venue", "XNYS", ptr("EQUITIES"), false, ""},
		{"missing type", finamcatalog.MICMoscow, nil, false, ""},
		{"lowercase type", finamcatalog.MICMoscow, ptr("equities"), false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exchange, ok := finamcatalog.Keep(tc.mic, tc.asset)
			if ok != tc.wantOK || exchange != tc.wantCode {
				t.Fatalf("Keep(%q, %v) = %q, %v; want %q, %v", tc.mic, tc.asset, exchange, ok, tc.wantCode, tc.wantOK)
			}
		})
	}
}

func TestExchangeKnowsOnlyKeptMarkets(t *testing.T) {
	for _, mic := range []string{finamcatalog.MICMoscow, finamcatalog.MICDerivatives} {
		if exchange, ok := finamcatalog.Exchange(mic); !ok || exchange != finamcatalog.ExchangeMOEX {
			t.Fatalf("Exchange(%q) = %q, %v; want %q", mic, exchange, ok, finamcatalog.ExchangeMOEX)
		}
	}
	for _, mic := range []string{"RUSX", "XNAS", ""} {
		if exchange, ok := finamcatalog.Exchange(mic); ok || exchange != "" {
			t.Fatalf("Exchange(%q) = %q, %v; want refusal", mic, exchange, ok)
		}
	}
}
