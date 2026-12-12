// Command providerstub serves stub provider APIs for the providers
// end-to-end proof: finam sessions, accounts, and instruments, the
// hyperliquid info endpoint, the t-invest accounts call, and a quote
// endpoint. One process, path-routed, driven by the e2e script.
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

type stub struct {
	mu          sync.Mutex
	finamToken  string
	hlAddress   string
	tinvestTok  string
	finam       []instrument
	hyperliquid []string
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
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sessions", s.finamSession)
	mux.HandleFunc("GET /v1/accounts", s.finamAccounts)
	mux.HandleFunc("GET /v1/instruments", s.finamInstruments)
	mux.HandleFunc("POST /info", s.hyperliquidInfo)
	mux.HandleFunc("POST /v1/accounts", s.tinvestAccounts)
	mux.HandleFunc("GET /stub/quotes", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("POST /stub/control/instruments", s.controlInstruments)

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

// bearer reports whether the request carries the given bearer token.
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
		writeJSON(w, map[string]any{
			"marginSummary":  map[string]string{"accountValue": "1000.0"},
			"assetPositions": []any{},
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

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
