package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// StateResult is the fresh trading state one provider reports for an
// account. A nil field means the provider gave no value for it.
type StateResult struct {
	Equity    *float64
	DayPnl    *float64
	OpenPnl   *float64
	MarginPct *float64
}

// ErrStateUnsupported reports a provider whose trading state cannot be read.
var ErrStateUnsupported = errors.New("provider does not support account state")

var stateProviders = map[string]bool{"finam": true, "t-invest": true, "hyperliquid": true}

// AccountState reads the fresh trading state of one account from its
// provider. The account's own connection supplies the credentials and
// the trading endpoint comes from provider_endpoints. Every error that
// passed a provider call is sanitized, so no secret can reach an API
// caller.
func (s *Service) AccountState(ctx context.Context, account Account) (StateResult, error) {
	spec, ok := SpecByCode(account.ProviderCode)
	if !ok || !stateProviders[spec.Code] {
		return StateResult{}, ErrStateUnsupported
	}
	connection, sealed, err := s.store.GetConnection(ctx, account.ConnectionID)
	if err != nil {
		return StateResult{}, err
	}
	base, ok, err := s.store.ActiveEndpoint(ctx, spec.Code, "trading")
	if err != nil {
		return StateResult{}, err
	}
	if !ok {
		return StateResult{}, ErrNotConfigured
	}

	var state StateResult
	switch spec.Code {
	case "finam":
		token, err := s.secretValue(connection.ID, sealed, "token")
		if err != nil {
			return StateResult{}, err
		}
		state, err = stateFinam(ctx, s.http, base, token, account.ExternalAccountID)
		if err != nil {
			return StateResult{}, sanitizeErr(err, map[string]string{"token": token})
		}
	case "t-invest":
		token, err := s.secretValue(connection.ID, sealed, "token")
		if err != nil {
			return StateResult{}, err
		}
		state, err = stateTInvest(ctx, s.http, base, token, account.ExternalAccountID)
		if err != nil {
			return StateResult{}, sanitizeErr(err, map[string]string{"token": token})
		}
	default:
		state, err = stateHyperliquid(ctx, s.http, base, account.ExternalAccountID)
		if err != nil {
			return StateResult{}, sanitizeErr(err)
		}
	}
	return state, nil
}

// hyperliquidMarginSummary is the marginSummary object of the
// clearinghouseState answer.
type hyperliquidMarginSummary struct {
	AccountValue    json.RawMessage `json:"accountValue"`
	TotalMarginUsed json.RawMessage `json:"totalMarginUsed"`
}

// hyperliquidPosition is one open position inside assetPositions.
type hyperliquidPosition struct {
	Position struct {
		UnrealizedPnl json.RawMessage `json:"unrealizedPnl"`
	} `json:"position"`
}

// stateHyperliquid reads the clearinghouse state of one address, the
// same POST /info call the probe makes. Day PnL has no source in the
// clearinghouse state and stays nil. A malformed position entry is
// skipped; the container itself being unusable is a refusal. The real
// API serves these numbers as decimal strings and the stub may serve
// numbers; the shape beyond the probe's keys is unverified against the
// real API and stays isolated here.
func stateHyperliquid(ctx context.Context, client *http.Client, base, externalAccountID string) (StateResult, error) {
	body, err := json.Marshal(map[string]string{"type": "clearinghouseState", "user": externalAccountID})
	if err != nil {
		return StateResult{}, err
	}
	raw, err := callJSON(ctx, client, http.MethodPost, joinURL(base, "/info"), "", bytes.NewReader(body))
	if err != nil {
		return StateResult{}, err
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(raw, &state); err != nil {
		return StateResult{}, fmt.Errorf("%w: неожиданный ответ провайдера", ErrRefused)
	}
	if errText, hasErr := state["err"]; hasErr {
		return StateResult{}, fmt.Errorf("%w: %s", ErrRefused, strings.TrimSpace(string(errText)))
	}
	marginRaw, ok := state["marginSummary"]
	if !ok {
		return StateResult{}, fmt.Errorf("%w: состояние счёта не получено", ErrRefused)
	}
	var margin hyperliquidMarginSummary
	if err := json.Unmarshal(marginRaw, &margin); err != nil {
		return StateResult{}, fmt.Errorf("%w: состояние счёта не получено", ErrRefused)
	}
	result := StateResult{}
	equity, err := stateNumber(margin.AccountValue)
	if err != nil {
		return StateResult{}, err
	}
	result.Equity = equity
	if equity != nil && *equity != 0 {
		used, err := stateNumber(margin.TotalMarginUsed)
		if err != nil {
			return StateResult{}, err
		}
		if used != nil {
			pct := *used / *equity * 100
			result.MarginPct = &pct
		}
	}
	var positions []hyperliquidPosition
	if rawPositions, hasPositions := state["assetPositions"]; hasPositions && string(rawPositions) != "null" {
		if err := json.Unmarshal(rawPositions, &positions); err != nil {
			return StateResult{}, fmt.Errorf("%w: некорректный список позиций", ErrRefused)
		}
	}
	open := 0.0
	for _, position := range positions {
		pnl, err := stateNumber(position.Position.UnrealizedPnl)
		if err != nil {
			continue
		}
		if pnl != nil {
			open += *pnl
		}
	}
	result.OpenPnl = &open
	return result, nil
}

// finamAccount is the GET /v1/accounts/{account_id} answer
// (api.finam.ru/docs/rest). Decimal values arrive as {"value":"123.45"}.
type finamAccount struct {
	Equity           finamDecimal `json:"equity"`
	UnrealizedProfit finamDecimal `json:"unrealized_profit"`
	Positions        []struct {
		DailyPnl finamDecimal `json:"daily_pnl"`
	} `json:"positions"`
	PortfolioMC struct {
		MaintenanceMargin finamDecimal `json:"maintenance_margin"`
	} `json:"portfolio_mc"`
}

// finamDecimal is the provider's decimal wrapper.
type finamDecimal struct {
	Value string `json:"value"`
}

func stateFinam(ctx context.Context, client *http.Client, base, token, externalAccountID string) (StateResult, error) {
	sessionToken, err := openFinamSession(ctx, client, base, token)
	if err != nil {
		return StateResult{}, err
	}
	raw, err := callJSON(ctx, client, http.MethodGet,
		joinURL(base, "/v1/accounts/"+url.PathEscape(externalAccountID)), "Bearer "+sessionToken, nil)
	if err != nil {
		return StateResult{}, err
	}
	var account finamAccount
	if err := json.Unmarshal(raw, &account); err != nil {
		return StateResult{}, fmt.Errorf("%w: неожиданный ответ со счётом", ErrRefused)
	}
	result := StateResult{}
	equity, err := finamNumber(account.Equity.Value)
	if err != nil {
		return StateResult{}, err
	}
	result.Equity = equity
	open, err := finamNumber(account.UnrealizedProfit.Value)
	if err != nil {
		return StateResult{}, err
	}
	result.OpenPnl = open
	day := 0.0
	for _, position := range account.Positions {
		pnl, err := finamNumber(position.DailyPnl.Value)
		if err != nil {
			return StateResult{}, err
		}
		if pnl != nil {
			day += *pnl
		}
	}
	result.DayPnl = &day
	if equity != nil && *equity > 0 {
		margin, err := finamNumber(account.PortfolioMC.MaintenanceMargin.Value)
		if err != nil {
			return StateResult{}, err
		}
		if margin != nil {
			pct := *margin / *equity * 100
			result.MarginPct = &pct
		}
	}
	return result, nil
}

// finamNumber parses the provider's decimal string; empty means no value.
func finamNumber(raw string) (*float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: некорректное число в ответе провайдера", ErrRefused)
	}
	return &value, nil
}

// tinvestPortfolio is the answer of POST /v1/portfolio. Each scalar
// arrives as a JSON number or a decimal string and is absent or null
// when the provider has no value. THIS SHAPE IS UNVERIFIED against the
// real API and stays isolated here.
type tinvestPortfolio struct {
	Equity    json.RawMessage `json:"equity"`
	DayPnl    json.RawMessage `json:"day_pnl"`
	OpenPnl   json.RawMessage `json:"open_pnl"`
	MarginPct json.RawMessage `json:"margin_pct"`
}

func stateTInvest(ctx context.Context, client *http.Client, base, token, externalAccountID string) (StateResult, error) {
	body, err := json.Marshal(map[string]string{"account_id": externalAccountID})
	if err != nil {
		return StateResult{}, err
	}
	raw, err := callJSON(ctx, client, http.MethodPost, joinURL(base, "/v1/portfolio"), "Bearer "+token, bytes.NewReader(body))
	if err != nil {
		return StateResult{}, err
	}
	var portfolio tinvestPortfolio
	if err := json.Unmarshal(raw, &portfolio); err != nil {
		return StateResult{}, fmt.Errorf("%w: неожиданный ответ со сводкой счёта", ErrRefused)
	}
	result := StateResult{}
	fields := []struct {
		raw    json.RawMessage
		target **float64
	}{
		{portfolio.Equity, &result.Equity},
		{portfolio.DayPnl, &result.DayPnl},
		{portfolio.OpenPnl, &result.OpenPnl},
		{portfolio.MarginPct, &result.MarginPct},
	}
	for _, field := range fields {
		value, err := stateNumber(field.raw)
		if err != nil {
			return StateResult{}, err
		}
		*field.target = value
	}
	return result, nil
}

// stateNumber reads one provider scalar served as a JSON number or a
// decimal string; absent and null report nil, anything else is a shape
// error mapped to ErrRefused.
func stateNumber(raw json.RawMessage) (*float64, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	shape := fmt.Errorf("%w: некорректное число в ответе провайдера", ErrRefused)
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, shape
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil {
			return nil, shape
		}
		return &value, nil
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, shape
	}
	return &value, nil
}
