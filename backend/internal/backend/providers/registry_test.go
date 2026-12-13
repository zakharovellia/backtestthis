package providers

import "testing"

// TestSpecsMatchCapabilityTable pins the spec 4.3 capability table: the
// five providers, their flags, default currencies, and instrument
// exchanges. Bybit publishes a public linear-perpetual catalog, so it
// syncs like Hyperliquid and needs no stored connection.
func TestSpecsMatchCapabilityTable(t *testing.T) {
	want := []struct {
		code                string
		quoteLoad           bool
		tradingAuth         bool
		serviceRequired     bool
		sync                bool
		publicCatalog       bool
		instrumentExchanges []string
		defaultCurrency     string
	}{
		{"finam", true, true, true, true, false, []string{"MOEX"}, "RUB"},
		{"t-invest", true, true, true, true, false, []string{}, "RUB"},
		{"hyperliquid", true, true, false, true, true, []string{"HYPERLIQUID"}, "USDC"},
		{"bybit", true, false, false, true, true, []string{"BYBIT"}, ""},
		{"tradingview", false, false, false, false, false, []string{}, ""},
	}

	codes := []string{}
	for _, spec := range Specs() {
		codes = append(codes, spec.Code)
	}
	if len(codes) != len(want) {
		t.Fatalf("registered %d specs, want %d", len(codes), len(want))
	}

	for _, row := range want {
		spec, ok := SpecByCode(row.code)
		if !ok {
			t.Fatalf("provider %q missing from the registry", row.code)
		}
		if spec.QuoteLoad != row.quoteLoad {
			t.Errorf("%s quote_load = %v", row.code, spec.QuoteLoad)
		}
		if spec.TradingAuth != row.tradingAuth {
			t.Errorf("%s trading_auth = %v", row.code, spec.TradingAuth)
		}
		if spec.ServiceRequired != row.serviceRequired {
			t.Errorf("%s service_required = %v", row.code, spec.ServiceRequired)
		}
		if spec.Sync != row.sync {
			t.Errorf("%s sync = %v", row.code, spec.Sync)
		}
		if spec.PublicCatalog != row.publicCatalog {
			t.Errorf("%s public_catalog = %v", row.code, spec.PublicCatalog)
		}
		if spec.QuoteProbeSupported != row.quoteLoad {
			t.Errorf("%s quote_probe_supported = %v, want quote_load value %v", row.code, spec.QuoteProbeSupported, row.quoteLoad)
		}
		if spec.DefaultCurrency != row.defaultCurrency {
			t.Errorf("%s default_currency = %q", row.code, spec.DefaultCurrency)
		}
		if len(spec.InstrumentExchanges) != len(row.instrumentExchanges) {
			t.Errorf("%s instrument_exchanges = %v, want %v", row.code, spec.InstrumentExchanges, row.instrumentExchanges)
			continue
		}
		for i, exchange := range row.instrumentExchanges {
			if spec.InstrumentExchanges[i] != exchange {
				t.Errorf("%s instrument_exchanges[%d] = %q, want %q", row.code, i, spec.InstrumentExchanges[i], exchange)
			}
		}
	}

	sorted := Specs()
	if sorted[0].Code != "bybit" || sorted[len(sorted)-1].Code != "tradingview" {
		t.Fatalf("Specs() is not sorted by code: %v", codes)
	}
}

// TestPublicCatalogProvidersAreSyncable pins the auto-sync source of
// truth: only providers that sync and need no secret, and never finam.
func TestPublicCatalogProvidersAreSyncable(t *testing.T) {
	public := publicCatalogProviders()
	codes := []string{}
	for _, spec := range public {
		codes = append(codes, spec.Code)
		if !spec.Sync || len(spec.InstrumentExchanges) == 0 {
			t.Errorf("%s is public but not syncable: %+v", spec.Code, spec)
		}
		if spec.ServiceRequired {
			t.Errorf("%s is public but needs a service connection", spec.Code)
		}
	}
	if len(codes) != 2 || codes[0] != "bybit" || codes[1] != "hyperliquid" {
		t.Fatalf("public catalogs = %v, want [bybit hyperliquid]", codes)
	}
}

// TestFieldsAreDashboardParseable pins the field kinds and shapes the
// dashboard parser (dashboard/src/settings/providerForms.ts) accepts: a
// known kind on every field, non-empty keys and label keys, select fields
// carrying at least one option with a value.
func TestFieldsAreDashboardParseable(t *testing.T) {
	for _, spec := range Specs() {
		for _, field := range spec.Fields {
			switch field.Kind {
			case KindSecret, KindText:
			case KindSelect:
				if len(field.Options) == 0 {
					t.Errorf("%s/%s select field has no options", spec.Code, field.Key)
				}
				for _, option := range field.Options {
					if option.Value == "" {
						t.Errorf("%s/%s select option with empty value", spec.Code, field.Key)
					}
				}
			default:
				t.Errorf("%s/%s unknown field kind %q", spec.Code, field.Key, field.Kind)
			}
			if field.Key == "" {
				t.Errorf("%s has a field with an empty key", spec.Code)
			}
			if field.LabelKey == "" {
				t.Errorf("%s/%s has an empty label_key", spec.Code, field.Key)
			}
			if field.Kind == KindSecret != isSecretKey(spec, field.Key) {
				t.Errorf("%s/%s secret kind disagrees with SecretKeys", spec.Code, field.Key)
			}
		}
	}

	finam, _ := SpecByCode("finam")
	token, ok := finam.FieldByKey("token")
	if !ok || !token.Required || token.Kind != KindSecret {
		t.Fatalf("finam token field = %+v", token)
	}
	tinvest, _ := SpecByCode("t-invest")
	profile, ok := tinvest.FieldByKey("profile")
	if !ok || profile.Kind != KindSelect {
		t.Fatalf("t-invest profile field missing")
	}
	values := map[string]bool{}
	for _, option := range profile.Options {
		values[option.Value] = true
	}
	if !values["prod"] || !values["sandbox"] {
		t.Fatalf("t-invest profile options = %v", profile.Options)
	}
}

func isSecretKey(spec Spec, key string) bool {
	for _, secret := range spec.SecretKeys() {
		if secret == key {
			return true
		}
	}
	return false
}
