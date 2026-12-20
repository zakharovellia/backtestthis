package scheduler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// The three quote-load job types, one per provider. The maintenance
// executor maps each code onto its handler.
const (
	QuoteFinam       = "quotes.finam"
	QuoteBybit       = "quotes.bybit"
	QuoteHyperliquid = "quotes.hyperliquid"
)

// Limits shared by the quote-load types: a minute of interval is enough to
// notice a stalled job, and one hour covers the slowest full backfill.
const (
	QuoteMinIntervalSeconds = 60
	QuoteTimeoutSeconds     = 3600
)

// Depth modes of a quote load. Days takes the last quote_depth_days of
// history, max asks the exchange for everything it serves.
const (
	DepthDays = "days"
	DepthMax  = "max"
)

// DefaultQuoteDepthDays is the lookback a quote load uses when the job
// params do not set one.
const DefaultQuoteDepthDays = 30

// MaxQuoteDepthDays caps the lookback a quote load may request: a hundred
// years of daily history, far past anything the exchanges serve, so the cap
// only catches a bad request before it reaches a handler.
const MaxQuoteDepthDays = 36500

// QuoteParams is the decoded params object of a quote-load job.
// Symbols empty means every instrument of the provider's exchanges.
type QuoteParams struct {
	Symbols   []string `json:"symbols"`
	DepthMode string   `json:"depth_mode"`
	DepthDays int      `json:"depth_days"`
}

// defaultQuoteParams is the params value a freshly seeded or newly created
// quote job carries.
var defaultQuoteParams = json.RawMessage(`{"symbols":[],"depth_mode":"days","depth_days":30}`)

// QuoteParamsSchema declares the params fields the dashboard renders.
func QuoteParamsSchema() []ParamField {
	return []ParamField{
		{Key: "symbols", Kind: "string_array"},
		{Key: "depth_mode", Kind: "string"},
		{Key: "depth_days", Kind: "int"},
	}
}

// DecodeQuoteParams decodes and normalizes quote-load params: fields are
// optional, an unknown field is an error, symbols are trimmed, de-duplicated,
// upper-cased, and empty entries dropped, and the defaults fill what is
// absent.
func DecodeQuoteParams(raw json.RawMessage) (QuoteParams, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte(`{}`)
	}
	if trimmed[0] != '{' {
		return QuoteParams{}, errors.New("params должен быть JSON-объектом")
	}
	params := QuoteParams{DepthMode: DepthDays, DepthDays: DefaultQuoteDepthDays}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return QuoteParams{}, err
	}
	params.Symbols = normalizeSymbols(params.Symbols)
	if params.DepthMode == "" {
		params.DepthMode = DepthDays
	}
	if params.DepthMode != DepthDays && params.DepthMode != DepthMax {
		return QuoteParams{}, fmt.Errorf("неизвестный режим глубины: %s", params.DepthMode)
	}
	if params.DepthDays <= 0 {
		params.DepthDays = DefaultQuoteDepthDays
	}
	if params.DepthDays > MaxQuoteDepthDays {
		return QuoteParams{}, fmt.Errorf("depth_days не может превышать %d", MaxQuoteDepthDays)
	}
	return params, nil
}

// normalizeSymbols trims, drops empties, upper-cases, and de-duplicates
// symbols while keeping their order.
func normalizeSymbols(symbols []string) []string {
	seen := map[string]bool{}
	normalized := []string{}
	for _, symbol := range symbols {
		trimmed := strings.ToUpper(strings.TrimSpace(symbol))
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		normalized = append(normalized, trimmed)
	}
	return normalized
}

// validateQuoteParams is the registry validator of the quote-load types.
func validateQuoteParams(raw json.RawMessage) error {
	_, err := DecodeQuoteParams(raw)
	return err
}

// normalizeQuoteParams writes the normalized params back, so a stored job
// carries the same shape its handler decodes.
func normalizeQuoteParams(raw json.RawMessage) (json.RawMessage, error) {
	params, err := DecodeQuoteParams(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(params)
}

// IsMaintenanceJobType reports whether the type is executed by the
// maintenance container.
func IsMaintenanceJobType(code string) bool {
	t, ok := JobTypeByCode(code)
	return ok && t.Maintenance
}
