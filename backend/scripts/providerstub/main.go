// Command providerstub serves stub provider APIs for the providers
// end-to-end proof: finam sessions, accounts, instruments, and account
// summaries, the hyperliquid info endpoint, the t-invest accounts and
// portfolio calls, and a quote endpoint. One process, path-routed,
// driven by the e2e scripts.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
)

type instrument struct {
	Symbol   string  `json:"symbol"`
	Exchange string  `json:"exchange"`
	Type     *string `json:"type"`
	Country  *string `json:"country"`
}

// summaryScalars carries the four served summary scalars verbatim, so
// the stub can serve JSON numbers or decimal strings.
type summaryScalars struct {
	Equity    json.RawMessage `json:"equity"`
	DayPnl    json.RawMessage `json:"day_pnl"`
	OpenPnl   json.RawMessage `json:"open_pnl"`
	MarginPct json.RawMessage `json:"margin_pct"`
}

// hyperliquidScalars carries the clearinghouseState numbers the
// account module derives its metrics from.
type hyperliquidScalars struct {
	AccountValue    json.RawMessage `json:"account_value"`
	TotalMarginUsed json.RawMessage `json:"total_margin_used"`
	UnrealizedPnl   json.RawMessage `json:"unrealized_pnl"`
}

// accountState carries the served state values; control/state
// overwrites groups at runtime.
type accountState struct {
	Finam       summaryScalars     `json:"finam"`
	TInvest     summaryScalars     `json:"t_invest"`
	Hyperliquid hyperliquidScalars `json:"hyperliquid"`
}

type stub struct {
	mu          sync.Mutex
	finamToken  string
	hlAddress   string
	tinvestTok  string
	finam       []instrument
	hyperliquid []string
	state       accountState
}

func main() {
	s := &stub{
		finamToken: env("STUB_FINAM_TOKEN", "finam-token"),
		hlAddress:  env("STUB_HL_ADDRESS", "0xabc0000000000000000000000000000000000000"),
		tinvestTok: env("STUB_TINVEST_TOKEN", "tinvest-token"),
		finam: []instrument{
			{Symbol: "SBER", Exchange: "MOEX", Type: strPtr("stock"), Country: strPtr("RU")},
			{Symbol: "GAZP", Exchange: "MOEX", Type: strPtr("stock"), Country: strPtr("RU")},
			{Symbol: "VTBR", Exchange: "MOEX", Type: strPtr("stock"), Country: strPtr("RU")},
		},
		hyperliquid: []string{"BTC", "ETH", "SOL"},
		state: accountState{
			Finam: summaryScalars{
				Equity:    json.RawMessage(`"1250000.50"`),
				DayPnl:    json.RawMessage(`"-1500.25"`),
				OpenPnl:   json.RawMessage(`"3200.75"`),
				MarginPct: json.RawMessage(`"12.5"`),
			},
			TInvest: summaryScalars{
				Equity:    json.RawMessage(`240000.5`),
				DayPnl:    json.RawMessage(`-1200.25`),
				OpenPnl:   json.RawMessage(`8100.75`),
				MarginPct: json.RawMessage(`18.4`),
			},
			Hyperliquid: hyperliquidScalars{
				AccountValue:    json.RawMessage(`"1000.0"`),
				TotalMarginUsed: json.RawMessage(`"250.0"`),
				UnrealizedPnl:   json.RawMessage(`"12.5"`),
			},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sessions", s.finamSession)
	mux.HandleFunc("GET /v1/accounts", s.finamAccounts)
	mux.HandleFunc("GET /v1/accounts/{id}/summary", s.finamSummary)
	mux.HandleFunc("GET /v1/instruments", s.finamInstruments)
	mux.HandleFunc("POST /info", s.hyperliquidInfo)
	mux.HandleFunc("POST /v1/accounts", s.tinvestAccounts)
	mux.HandleFunc("POST /v1/portfolio", s.tinvestPortfolio)
	mux.HandleFunc("GET /stub/quotes", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("POST /stub/control/instruments", s.controlInstruments)
	mux.HandleFunc("POST /stub/control/state", s.controlState)

	addr := env("STUB_ADDR", ":8082")
	log.Printf("providerstub listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func strPtr(value string) *string { return &value }

func bearer(r *http.Request, want string) bool {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") == want
}

func (s *stub) finamSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Secret string `json:"secret"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Secret != s.finamToken {
		http.Error(w, `{"detail":"bad secret"}`, http.StatusUnauthorized)
		return
	}
	writeJSON(w, map[string]string{"token": "stub-jwt"})
}

func (s *stub) finamAccounts(w http.ResponseWriter, r *http.Request) {
	if !bearer(r, "stub-jwt") {
		http.Error(w, `{"detail":"no session"}`, http.StatusUnauthorized)
		return
	}
	writeJSON(w, map[string]any{"accounts": []map[string]string{
		{"id": "FIN-1", "name": "Основной", "currency": "RUB"},
		{"id": "FIN-2", "name": "Резерв", "currency": "USD"},
	}})
}

// finamSummary serves the summary of any account id behind the stub
// session.
func (s *stub) finamSummary(w http.ResponseWriter, r *http.Request) {
	if !bearer(r, "stub-jwt") {
		http.Error(w, `{"detail":"no session"}`, http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	scalars := s.state.Finam
	s.mu.Unlock()
	writeJSON(w, scalars)
}

func (s *stub) finamInstruments(w http.ResponseWriter, r *http.Request) {
	if !bearer(r, "stub-jwt") {
		http.Error(w, `{"detail":"no session"}`, http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	instruments := s.finam
	s.mu.Unlock()
	writeJSON(w, map[string]any{"instruments": instruments})
}

func (s *stub) hyperliquidInfo(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Type string `json:"type"`
		User string `json:"user"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"err":"bad body"}`, http.StatusBadRequest)
		return
	}
	switch body.Type {
	case "clearinghouseState":
		if body.User != s.hlAddress {
			writeJSON(w, map[string]string{"err": "unknown user"})
			return
		}
		s.mu.Lock()
		scalars := s.state.Hyperliquid
		s.mu.Unlock()
		writeJSON(w, map[string]any{
			"marginSummary": map[string]any{
				"accountValue":    scalars.AccountValue,
				"totalMarginUsed": scalars.TotalMarginUsed,
			},
			"assetPositions": []any{map[string]any{
				"position": map[string]any{"unrealizedPnl": scalars.UnrealizedPnl},
			}},
		})
	case "meta":
		s.mu.Lock()
		coins := s.hyperliquid
		s.mu.Unlock()
		universe := []map[string]any{}
		for _, coin := range coins {
			universe = append(universe, map[string]any{"name": coin, "maxLeverage": 50})
		}
		writeJSON(w, map[string]any{"universe": universe})
	default:
		http.Error(w, `{"err":"unknown type"}`, http.StatusBadRequest)
	}
}

func (s *stub) tinvestAccounts(w http.ResponseWriter, r *http.Request) {
	if !bearer(r, s.tinvestTok) {
		http.Error(w, `{"detail":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	writeJSON(w, map[string]any{"accounts": []map[string]any{
		{"id": "TI-1", "name": "Инвест", "currency": "RUB"},
		{"id": "TI-2", "name": "Песочница"},
	}})
}

// tinvestPortfolio serves the summary of the account_id the account
// module names.
func (s *stub) tinvestPortfolio(w http.ResponseWriter, r *http.Request) {
	if !bearer(r, s.tinvestTok) {
		http.Error(w, `{"detail":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	var body struct {
		AccountID string `json:"account_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.AccountID == "" {
		http.Error(w, `{"detail":"account_id required"}`, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	scalars := s.state.TInvest
	s.mu.Unlock()
	writeJSON(w, scalars)
}

// controlInstruments replaces the stub instrument lists, so the e2e
// proof can re-run the sync against a shortened list.
func (s *stub) controlInstruments(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Finam       []instrument `json:"finam"`
		Hyperliquid []string     `json:"hyperliquid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	if body.Finam != nil {
		s.finam = body.Finam
	}
	if body.Hyperliquid != nil {
		s.hyperliquid = body.Hyperliquid
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// controlState is the partial update body of POST /stub/control/state;
// a nil group keeps the current values and a nil field keeps the
// current scalar.
type controlState struct {
	Finam       *summaryScalars     `json:"finam"`
	TInvest     *summaryScalars     `json:"t_invest"`
	Hyperliquid *hyperliquidScalars `json:"hyperliquid"`
}

// controlState overwrites the served state values at runtime, so the
// e2e proof can change a value between two account reads.
func (s *stub) controlState(w http.ResponseWriter, r *http.Request) {
	var body controlState
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	for name, group := range map[string]summaryScalars{
		"finam":    derefScalars(body.Finam),
		"t_invest": derefScalars(body.TInvest),
	} {
		if message := checkScalars(group); message != "" {
			http.Error(w, name+" "+message, http.StatusBadRequest)
			return
		}
	}
	if body.Hyperliquid != nil {
		if message := checkScalar(body.Hyperliquid.AccountValue); message != "" {
			http.Error(w, "hyperliquid.account_value "+message, http.StatusBadRequest)
			return
		}
		if message := checkScalar(body.Hyperliquid.TotalMarginUsed); message != "" {
			http.Error(w, "hyperliquid.total_margin_used "+message, http.StatusBadRequest)
			return
		}
		if message := checkScalar(body.Hyperliquid.UnrealizedPnl); message != "" {
			http.Error(w, "hyperliquid.unrealized_pnl "+message, http.StatusBadRequest)
			return
		}
	}
	s.mu.Lock()
	if body.Finam != nil {
		s.state.Finam = *body.Finam
	}
	if body.TInvest != nil {
		s.state.TInvest = *body.TInvest
	}
	if body.Hyperliquid != nil {
		s.state.Hyperliquid = *body.Hyperliquid
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func derefScalars(s *summaryScalars) summaryScalars {
	if s == nil {
		return summaryScalars{}
	}
	return *s
}

// checkScalars reports the first scalar that is neither absent, null,
// a JSON string, nor a JSON number.
func checkScalars(s summaryScalars) string {
	for _, raw := range []json.RawMessage{s.Equity, s.DayPnl, s.OpenPnl, s.MarginPct} {
		if message := checkScalar(raw); message != "" {
			return message
		}
	}
	return ""
}

// checkScalar reports an empty string when the raw scalar is absent,
// null, a JSON string, or a JSON number.
func checkScalar(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] == '"' {
		return ""
	}
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return "must be a number or a decimal string"
	}
	return ""
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
