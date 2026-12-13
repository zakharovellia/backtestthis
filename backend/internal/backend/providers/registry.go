// Package providers implements the provider registry, connection and
// account management, live probes, and instrument synchronization.
package providers

import (
	"sort"
)

// FieldKind names the input kind the dashboard renders for a field.
type FieldKind string

// The field kinds the dashboard parser accepts.
const (
	KindSecret FieldKind = "secret"
	KindText   FieldKind = "text"
	KindSelect FieldKind = "select"
)

// FieldOption is one choice of a select field.
type FieldOption struct {
	Value    string
	LabelKey string
}

// Field declares one connection setting or secret the provider takes.
type Field struct {
	Key         string
	Required    bool
	LabelKey    string
	Placeholder string
	Kind        FieldKind
	Options     []FieldOption
}

// Spec describes one provider: its capabilities and connection fields.
type Spec struct {
	Code                string
	Name                string
	QuoteProbeSupported bool
	TradingAuth         bool
	ServiceRequired     bool
	QuoteLoad           bool
	Sync                bool
	// PublicCatalog marks a provider whose instrument catalog comes from
	// a public API without a stored connection or secret, so the backend
	// refreshes it unattended at startup and on the periodic tick.
	PublicCatalog       bool
	InstrumentExchanges []string
	DefaultCurrency     string
	Fields              []Field
}

// RequiredFields returns the fields the dashboard marks required.
func (s Spec) RequiredFields() []Field {
	var result []Field
	for _, field := range s.Fields {
		if field.Required {
			result = append(result, field)
		}
	}
	return result
}

// FieldByKey finds one declared field.
func (s Spec) FieldByKey(key string) (Field, bool) {
	for _, field := range s.Fields {
		if field.Key == key {
			return field, true
		}
	}
	return Field{}, false
}

// SecretKeys lists the declared secret field keys in declaration order.
func (s Spec) SecretKeys() []string {
	var keys []string
	for _, field := range s.Fields {
		if field.Kind == KindSecret {
			keys = append(keys, field.Key)
		}
	}
	return keys
}

// specs is the registry, one row per provider of the spec 4.3 capability table.
var specs = []Spec{
	{
		Code:                "finam",
		Name:                "Finam",
		QuoteProbeSupported: true,
		TradingAuth:         true,
		ServiceRequired:     true,
		QuoteLoad:           true,
		Sync:                true,
		InstrumentExchanges: []string{"MOEX"},
		DefaultCurrency:     "RUB",
		Fields: []Field{
			{Key: "token", Required: true, LabelKey: "set.prov.finam.token", Kind: KindSecret},
		},
	},
	{
		Code:                "t-invest",
		Name:                "T-Invest",
		QuoteProbeSupported: true,
		TradingAuth:         true,
		ServiceRequired:     true,
		QuoteLoad:           true,
		Sync:                true,
		InstrumentExchanges: []string{},
		DefaultCurrency:     "RUB",
		Fields: []Field{
			{Key: "token", Required: true, LabelKey: "set.prov.tinvest.token", Kind: KindSecret},
			{
				Key:      "profile",
				Required: true,
				LabelKey: "set.prov.tinvest.profile",
				Kind:     KindSelect,
				Options: []FieldOption{
					{Value: "prod", LabelKey: "set.prov.tinvest.profile.prod"},
					{Value: "sandbox", LabelKey: "set.prov.tinvest.profile.sandbox"},
				},
			},
		},
	},
	{
		Code:                "hyperliquid",
		Name:                "Hyperliquid",
		QuoteProbeSupported: true,
		TradingAuth:         true,
		ServiceRequired:     false,
		QuoteLoad:           true,
		Sync:                true,
		PublicCatalog:       true,
		InstrumentExchanges: []string{"HYPERLIQUID"},
		DefaultCurrency:     "USDC",
		Fields: []Field{
			{Key: "account_address", Required: true, LabelKey: "set.prov.hyperliquid.account_address",
				Placeholder: "0x…", Kind: KindText},
			{Key: "agent_private_key", Required: true, LabelKey: "set.prov.hyperliquid.agent_private_key", Kind: KindSecret},
		},
	},
	{
		Code:                "bybit",
		Name:                "Bybit",
		QuoteProbeSupported: true,
		TradingAuth:         false,
		ServiceRequired:     false,
		QuoteLoad:           true,
		Sync:                true,
		PublicCatalog:       true,
		InstrumentExchanges: []string{"BYBIT"},
		DefaultCurrency:     "",
		Fields:              []Field{},
	},
	{
		Code:                "tradingview",
		Name:                "TradingView",
		QuoteProbeSupported: false,
		TradingAuth:         false,
		ServiceRequired:     false,
		QuoteLoad:           false,
		Sync:                false,
		InstrumentExchanges: []string{},
		DefaultCurrency:     "",
		Fields:              []Field{},
	},
}

var specIndex = func() map[string]Spec {
	index := make(map[string]Spec, len(specs))
	for _, spec := range specs {
		index[spec.Code] = spec
	}
	return index
}()

// SpecByCode looks one provider spec up by code.
func SpecByCode(code string) (Spec, bool) {
	spec, ok := specIndex[code]
	return spec, ok
}

// SpecByCodeOrEmpty returns the spec of a code, or the zero spec when
// the code is unknown.
func SpecByCodeOrEmpty(code string) Spec {
	spec, _ := SpecByCode(code)
	return spec
}

// Specs returns every registered provider spec sorted by code.
func Specs() []Spec {
	result := append([]Spec(nil), specs...)
	sort.Slice(result, func(i, j int) bool { return result[i].Code < result[j].Code })
	return result
}
