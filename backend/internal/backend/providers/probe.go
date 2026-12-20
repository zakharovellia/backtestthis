package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Probe errors separate the outcomes the HTTP layer maps to statuses:
// a provider refusal answers 422, an unreachable provider or a missing
// endpoint answers 503.
var (
	ErrRefused       = errors.New("provider refused the probe")
	ErrUnreachable   = errors.New("provider unreachable")
	ErrNotConfigured = errors.New("provider endpoint not configured")
)

// probeTimeout bounds every live probe call.
const probeTimeout = 5 * time.Second

// DetailLimit caps every provider error detail handed to an API caller.
const DetailLimit = 200

// Endpoints resolves provider endpoint URLs from provider_endpoints.
type Endpoints interface {
	ActiveEndpoint(ctx context.Context, providerCode, channel string) (string, bool, error)
}

// Prober runs the live provider probes.
type Prober struct {
	Endpoints Endpoints
	HTTP      *http.Client
}

// NewProber wires a prober over an endpoint source.
func NewProber(endpoints Endpoints) *Prober {
	return &Prober{
		Endpoints: endpoints,
		HTTP:      &http.Client{Timeout: probeTimeout},
	}
}

// Trading probes one provider's trading auth with the given draft or
// saved settings and secrets, returning the summary and discovered
// accounts.
func (p *Prober) Trading(ctx context.Context, spec Spec, settings, secrets map[string]string) (ProbeResult, error) {
	if !spec.TradingAuth {
		return ProbeResult{}, ErrRefused
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	base, ok, err := p.Endpoints.ActiveEndpoint(ctx, spec.Code, "trading")
	if err != nil {
		return ProbeResult{}, err
	}
	if !ok {
		return ProbeResult{}, ErrNotConfigured
	}

	var result ProbeResult
	switch spec.Code {
	case "finam":
		result, err = probeFinam(ctx, p.HTTP, base, secrets)
	case "t-invest":
		result, err = probeTInvest(ctx, p.HTTP, base, spec, secrets)
	case "hyperliquid":
		result, err = probeHyperliquid(ctx, p.HTTP, base, settings)
	default:
		return ProbeResult{}, ErrRefused
	}
	if err != nil {
		return ProbeResult{}, sanitizeErr(err, settings, secrets)
	}
	return result, nil
}

// QuoteSource probes the quote source of one provider: a TCP connect,
// or an HTTP GET for http(s) endpoints. The result is meant for the
// provider:last_check record.
func (p *Prober) QuoteSource(ctx context.Context, providerCode string) (ProbeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	base, ok, err := p.Endpoints.ActiveEndpoint(ctx, providerCode, "quotes")
	if err != nil {
		return ProbeResult{}, err
	}
	if !ok {
		return ProbeResult{}, ErrNotConfigured
	}

	parsed, err := url.Parse(base)
	if err != nil {
		return ProbeResult{}, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	switch parsed.Scheme {
	case "http", "https":
		if err := httpProbe(ctx, p.HTTP, base); err != nil {
			return ProbeResult{}, sanitizeErr(err)
		}
	default:
		if err := tcpProbe(ctx, probeAddress(parsed)); err != nil {
			return ProbeResult{}, sanitizeErr(err)
		}
	}
	return ProbeResult{
		OK:      true,
		Summary: "Источник котировок доступен",
	}, nil
}

// finamSession is the token answer of POST /v1/sessions.
type finamSession struct {
	Token string `json:"token"`
}

// openFinamSession exchanges the secret token for a session JWT. The
// session shape follows the streamer's Finam adapter
// (backend/docs/streamer-contract.md section 5).
func openFinamSession(ctx context.Context, client *http.Client, base, token string) (string, error) {
	body, err := json.Marshal(map[string]string{"secret": token})
	if err != nil {
		return "", err
	}
	raw, err := callJSON(ctx, client, http.MethodPost, joinURL(base, "/v1/sessions"), "", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	var session finamSession
	if err := json.Unmarshal(raw, &session); err != nil || session.Token == "" {
		return "", fmt.Errorf("%w: сессия не открыта", ErrRefused)
	}
	return session.Token, nil
}

// finamTokenDetails is the answer of POST /v1/sessions/details
// (api.finam.ru/docs/rest): the session's account ids.
type finamTokenDetails struct {
	AccountIDs []string `json:"account_ids"`
}

// probeFinam opens a session and lists the account ids it grants.
func probeFinam(ctx context.Context, client *http.Client, base string, secrets map[string]string) (ProbeResult, error) {
	sessionToken, err := openFinamSession(ctx, client, base, secrets["token"])
	if err != nil {
		return ProbeResult{}, err
	}

	body, err := json.Marshal(map[string]string{"token": sessionToken})
	if err != nil {
		return ProbeResult{}, err
	}
	raw, err := callJSON(ctx, client, http.MethodPost, joinURL(base, "/v1/sessions/details"), "", bytes.NewReader(body))
	if err != nil {
		return ProbeResult{}, err
	}
	var details finamTokenDetails
	if err := json.Unmarshal(raw, &details); err != nil {
		return ProbeResult{}, fmt.Errorf("%w: неожиданный ответ со счетами", ErrRefused)
	}
	accounts := make([]DiscoveredAccount, 0, len(details.AccountIDs))
	for _, id := range details.AccountIDs {
		if id == "" {
			continue
		}
		accounts = append(accounts, DiscoveredAccount{
			ExternalAccountID: id,
			Label:             id,
			Currency:          "RUB",
		})
	}
	return ProbeResult{
		OK:       true,
		Summary:  fmt.Sprintf("Сессия открыта, счетов: %d", len(accounts)),
		Accounts: accounts,
	}, nil
}

// tinvestAccount is one account row of POST /v1/accounts. The real
// T-Invest API shape is unverified; the call stays isolated here.
type tinvestAccount struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Currency *string `json:"currency"`
}

type tinvestAccounts struct {
	Accounts []tinvestAccount `json:"accounts"`
}

// probeTInvest lists the accounts of a bearer-authenticated T-Invest
// session. Accounts without a currency carry the provider default.
func probeTInvest(ctx context.Context, client *http.Client, base string, spec Spec, secrets map[string]string) (ProbeResult, error) {
	raw, err := callJSON(ctx, client, http.MethodPost, joinURL(base, "/v1/accounts"), "Bearer "+secrets["token"], nil)
	if err != nil {
		return ProbeResult{}, err
	}
	var listing tinvestAccounts
	if err := json.Unmarshal(raw, &listing); err != nil {
		return ProbeResult{}, fmt.Errorf("%w: неожиданный ответ со счетами", ErrRefused)
	}
	accounts := make([]DiscoveredAccount, 0, len(listing.Accounts))
	for _, row := range listing.Accounts {
		currency := spec.DefaultCurrency
		if row.Currency != nil && *row.Currency != "" {
			currency = *row.Currency
		}
		label := row.Name
		if label == "" {
			label = row.ID
		}
		accounts = append(accounts, DiscoveredAccount{
			ExternalAccountID: row.ID,
			Label:             label,
			Currency:          currency,
		})
	}
	return ProbeResult{
		OK:       true,
		Summary:  fmt.Sprintf("Счетов: %d", len(accounts)),
		Accounts: accounts,
	}, nil
}

// probeHyperliquid queries the clearinghouse state of the account
// address and reports the address itself as the discovered account with
// the provider default currency.
func probeHyperliquid(ctx context.Context, client *http.Client, base string, settings map[string]string) (ProbeResult, error) {
	body, err := json.Marshal(map[string]string{
		"type": "clearinghouseState",
		"user": settings["account_address"],
	})
	if err != nil {
		return ProbeResult{}, err
	}
	raw, err := callJSON(ctx, client, http.MethodPost, joinURL(base, "/info"), "", bytes.NewReader(body))
	if err != nil {
		return ProbeResult{}, err
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(raw, &state); err != nil {
		return ProbeResult{}, fmt.Errorf("%w: неожиданный ответ провайдера", ErrRefused)
	}
	if errText, hasErr := state["err"]; hasErr {
		return ProbeResult{}, fmt.Errorf("%w: %s", ErrRefused, strings.TrimSpace(string(errText)))
	}
	if _, ok := state["marginSummary"]; !ok {
		return ProbeResult{}, fmt.Errorf("%w: состояние счёта не получено", ErrRefused)
	}
	address := settings["account_address"]
	return ProbeResult{
		OK:      true,
		Summary: "Состояние счёта получено",
		Accounts: []DiscoveredAccount{{
			ExternalAccountID: address,
			Label:             address,
			Currency:          "USDC",
		}},
	}, nil
}

// callJSON performs one JSON HTTP call against a provider and returns
// the response body. Non-2xx answers and transport failures map to
// ErrRefused and ErrUnreachable.
func callJSON(ctx context.Context, client *http.Client, method, urlText, bearer string, body io.Reader) ([]byte, error) {
	return callJSONRequest(ctx, client, method, urlText, bearer, body, false)
}

// callJSONClosing is callJSON with Connection: close. The Finam gateway drops a
// reused keep-alive connection after about fifteen requests, and the asset
// walk spans dozens of pages, so each page takes a fresh connection instead of
// losing one to unexpected EOF.
func callJSONClosing(ctx context.Context, client *http.Client, method, urlText, bearer string, body io.Reader) ([]byte, error) {
	return callJSONRequest(ctx, client, method, urlText, bearer, body, true)
}

func callJSONRequest(ctx context.Context, client *http.Client, method, urlText, bearer string, body io.Reader, closeConn bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, urlText, body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	req.Close = closeConn
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	// Листинг инструментов у брокера занимает мегабайты, поэтому лимит с запасом.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("%w: провайдер ответил %d: %s", ErrRefused, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

// httpProbe GETs an http(s) quote endpoint; any answer proves
// reachability.
func httpProbe(ctx context.Context, client *http.Client, urlText string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlText, nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	resp.Body.Close()
	return nil
}

// probeAddress is the host:port to dial for a non-HTTP endpoint. Addresses
// like wss://api.hyperliquid.xyz/ws carry no port, so the default comes
// from the scheme.
func probeAddress(u *url.URL) string {
	if u.Port() != "" {
		return u.Host
	}
	port := "80"
	if u.Scheme == "wss" || u.Scheme == "https" {
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// tcpProbe dials the host:port of a non-HTTP quote endpoint.
func tcpProbe(ctx context.Context, hostPort string) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", hostPort)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	return conn.Close()
}

// joinURL appends a path to a base URL, keeping single slashes.
func joinURL(base, path string) string {
	return strings.TrimSuffix(base, "/") + path
}

// sanitizedError rewrites an error's text while keeping its cause, so
// errors.Is still matches the sentinel the HTTP layer maps to a status.
type sanitizedError struct {
	text  string
	cause error
}

func (e sanitizedError) Error() string { return e.text }

func (e sanitizedError) Unwrap() error { return e.cause }

// sanitizeErr strips every occurrence of the given secret and settings
// values from an error message and cuts the text to detailLimit runes.
func sanitizeErr(err error, hide ...map[string]string) error {
	text := err.Error()
	for _, values := range hide {
		for _, value := range values {
			if value != "" {
				text = strings.ReplaceAll(text, value, "…")
			}
		}
	}
	if utf8.RuneCountInString(text) > DetailLimit {
		text = string([]rune(text)[:DetailLimit])
	}
	return sanitizedError{text: text, cause: err}
}
