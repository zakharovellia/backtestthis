package providers

import (
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// SpecView is the JSON shape of one provider spec.
type SpecView struct {
	Code                      string           `json:"code"`
	Name                      string           `json:"name"`
	QuoteProbeSupported       bool             `json:"quote_probe_supported"`
	TradingAuthSupported      bool             `json:"trading_auth_supported"`
	ServiceConnectionRequired bool             `json:"service_connection_required"`
	Fields                    []FieldView      `json:"fields"`
	InstrumentExchanges       []string         `json:"instrument_exchanges"`
	QuoteLoad                 bool             `json:"quote_load"`
	InstrumentsCount          int              `json:"instruments_count"`
	LastCheck                 *CheckRecordView `json:"last_check"`
}

// FieldView is the JSON shape of one declared field.
type FieldView struct {
	Key         string       `json:"key"`
	Required    bool         `json:"required"`
	LabelKey    string       `json:"label_key"`
	Placeholder *string      `json:"placeholder"`
	Kind        FieldKind    `json:"kind"`
	Options     []OptionView `json:"options"`
}

// OptionView is one select option.
type OptionView struct {
	Value    string  `json:"value"`
	LabelKey *string `json:"label_key"`
}

// CheckRecordView is the JSON shape of a stored check record.
type CheckRecordView struct {
	OK        bool    `json:"ok"`
	LatencyMS *int    `json:"latency_ms"`
	CheckedAt *string `json:"checked_at"`
	Summary   *string `json:"summary"`
	Error     *string `json:"error"`
}

// ConnectionView is the JSON shape of one connection. Secrets appear
// only as field states, never as values.
type ConnectionView struct {
	ID        uuid.UUID         `json:"id"`
	Provider  string            `json:"provider"`
	Owner     *string           `json:"owner"`
	Label     string            `json:"label"`
	IsActive  bool              `json:"is_active"`
	Settings  map[string]string `json:"settings"`
	Secrets   []SecretStateView `json:"secrets"`
	CreatedAt web.Timestamp     `json:"created_at"`
	UpdatedAt web.Timestamp     `json:"updated_at"`
}

// SecretStateView is the non-secret state of one secret field.
type SecretStateView struct {
	FieldKey  string         `json:"field_key"`
	HasValue  bool           `json:"has_value"`
	UpdatedAt *web.Timestamp `json:"updated_at"`
}

// AccountView is the JSON shape of one trading account.
type AccountView struct {
	ID                uuid.UUID `json:"id"`
	Provider          string    `json:"provider"`
	ConnectionID      uuid.UUID `json:"connection_id"`
	Owner             *string   `json:"owner"`
	ExternalAccountID string    `json:"external_account_id"`
	Label             string    `json:"label"`
	Currency          string    `json:"currency"`
	IsActive          bool      `json:"is_active"`
	RiskPct           float64   `json:"risk_pct"`
	MaxDailyLossPct   *float64  `json:"max_daily_loss_pct"`
	MaxPositions      *int      `json:"max_positions"`
}

// TestResultView is the JSON shape of a successful probe.
type TestResultView struct {
	OK        bool                    `json:"ok"`
	LatencyMS int                     `json:"latency_ms"`
	CheckedAt web.Timestamp           `json:"checked_at"`
	Summary   string                  `json:"summary"`
	Error     *string                 `json:"error"`
	Accounts  []DiscoveredAccountView `json:"accounts"`
}

// DiscoveredAccountView is one account a probe discovered.
type DiscoveredAccountView struct {
	ExternalAccountID string `json:"external_account_id"`
	Label             string `json:"label"`
	Currency          string `json:"currency"`
}

// SpecViewOf projects a registry spec onto its JSON view.
func SpecViewOf(spec Spec) SpecView {
	fields := []FieldView{}
	for _, field := range spec.Fields {
		view := FieldView{
			Key:      field.Key,
			Required: field.Required,
			LabelKey: field.LabelKey,
			Kind:     field.Kind,
			Options:  []OptionView{},
		}
		if field.Placeholder != "" {
			placeholder := field.Placeholder
			view.Placeholder = &placeholder
		}
		for _, option := range field.Options {
			optionView := OptionView{Value: option.Value}
			if option.LabelKey != "" {
				labelKey := option.LabelKey
				optionView.LabelKey = &labelKey
			}
			view.Options = append(view.Options, optionView)
		}
		fields = append(fields, view)
	}
	exchanges := []string{}
	exchanges = append(exchanges, spec.InstrumentExchanges...)
	return SpecView{
		Code:                      spec.Code,
		Name:                      spec.Name,
		QuoteProbeSupported:       spec.QuoteProbeSupported,
		TradingAuthSupported:      spec.TradingAuth,
		ServiceConnectionRequired: spec.ServiceRequired,
		Fields:                    fields,
		InstrumentExchanges:       exchanges,
		QuoteLoad:                 spec.QuoteLoad,
	}
}

// ConnectionViewOf projects a connection and its secret states onto the
// JSON view.
func ConnectionViewOf(c Connection, secrets []SecretStateView) ConnectionView {
	var owner *string
	if c.OwnerLogin != "" {
		login := c.OwnerLogin
		owner = &login
	}
	return ConnectionView{
		ID:        c.ID,
		Provider:  c.ProviderCode,
		Owner:     owner,
		Label:     c.Label,
		IsActive:  c.IsActive,
		Settings:  c.Settings,
		Secrets:   secrets,
		CreatedAt: web.Timestamp(c.CreatedAt),
		UpdatedAt: web.Timestamp(c.UpdatedAt),
	}
}

// SecretViewStatesOf projects a connection's model secret states onto
// the JSON view.
func SecretViewStatesOf(c Connection) []SecretStateView {
	states := []SecretStateView{}
	for _, state := range c.Secrets {
		view := SecretStateView{FieldKey: state.FieldKey, HasValue: state.HasValue}
		if state.UpdatedAt != nil {
			updatedAt := web.Timestamp(*state.UpdatedAt)
			view.UpdatedAt = &updatedAt
		}
		states = append(states, view)
	}
	return states
}

// AccountViewOf projects an account onto its JSON view.
func AccountViewOf(a Account) AccountView {
	var owner *string
	if a.OwnerLogin != "" {
		login := a.OwnerLogin
		owner = &login
	}
	return AccountView{
		ID:                a.ID,
		Provider:          a.ProviderCode,
		ConnectionID:      a.ConnectionID,
		Owner:             owner,
		ExternalAccountID: a.ExternalAccountID,
		Label:             a.Label,
		Currency:          a.Currency,
		IsActive:          a.IsActive,
		RiskPct:           a.RiskPct,
		MaxDailyLossPct:   a.MaxDailyLossPct,
		MaxPositions:      a.MaxPositions,
	}
}

// TestResultViewOf projects a probe outcome onto its JSON view.
func TestResultViewOf(result TestResult) TestResultView {
	accounts := []DiscoveredAccountView{}
	for _, account := range result.Accounts {
		accounts = append(accounts, DiscoveredAccountView{
			ExternalAccountID: account.ExternalAccountID,
			Label:             account.Label,
			Currency:          account.Currency,
		})
	}
	return TestResultView{
		OK:        result.OK,
		LatencyMS: result.LatencyMS,
		CheckedAt: web.Timestamp(result.CheckedAt),
		Summary:   result.Summary,
		Accounts:  accounts,
	}
}

// checkRecordViewOf projects a stored record onto its JSON view.
func checkRecordViewOf(record CheckRecord) *CheckRecordView {
	view := &CheckRecordView{
		OK:        record.OK,
		LatencyMS: record.LatencyMS,
	}
	if record.CheckedAt != nil {
		checked := record.CheckedAt.UTC().Format(time.RFC3339)
		view.CheckedAt = &checked
	}
	view.Summary = record.Summary
	view.Error = record.Error
	return view
}
