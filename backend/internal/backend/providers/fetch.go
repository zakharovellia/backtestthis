package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"
)

// Instrument fetches mirror the probe clients: one isolated function per
// provider, every URL resolved from provider_endpoints.

// finamInstrument is one row of the finam instrument listing.
type finamInstrument struct {
	Symbol   string  `json:"symbol"`
	Exchange string  `json:"exchange"`
	Type     *string `json:"type"`
	Country  *string `json:"country"`
}

type finamInstruments struct {
	Instruments []finamInstrument `json:"instruments"`
}

// fetchFinamInstruments opens a session with the platform connection's
// token and lists the instruments of the provider's exchanges. The
// listing shape is unverified against the real API and stays isolated
// here.
func fetchFinamInstruments(ctx context.Context, client *http.Client, base, token string, spec Spec) ([]FetchedInstrument, error) {
	body, err := json.Marshal(map[string]string{"secret": token})
	if err != nil {
		return nil, err
	}
	raw, err := callJSON(ctx, client, http.MethodPost, joinURL(base, "/v1/sessions"), "", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var session finamSession
	if err := json.Unmarshal(raw, &session); err != nil || session.Token == "" {
		return nil, fmt.Errorf("%w: сессия не открыта", ErrRefused)
	}

	raw, err = callJSON(ctx, client, http.MethodGet, joinURL(base, "/v1/instruments"), "Bearer "+session.Token, nil)
	if err != nil {
		return nil, err
	}
	var listing finamInstruments
	if err := json.Unmarshal(raw, &listing); err != nil {
		return nil, fmt.Errorf("%w: неожиданный ответ со инструментами", ErrRefused)
	}
	instruments := []FetchedInstrument{}
	for _, row := range listing.Instruments {
		if !slices.Contains(spec.InstrumentExchanges, row.Exchange) {
			continue
		}
		market := row.Exchange
		instruments = append(instruments, FetchedInstrument{
			Symbol:   row.Symbol,
			Exchange: row.Exchange,
			Type:     row.Type,
			Country:  row.Country,
			Market:   &market,
		})
	}
	return instruments, nil
}

// hyperliquidMeta is the universe answer of POST /info type=meta. The
// shape is unverified against the real API and stays isolated here.
type hyperliquidMeta struct {
	Universe []struct {
		Name string `json:"name"`
	} `json:"universe"`
}

// fetchHyperliquidInstruments lists the perpetual universe; every coin
// lands on the HYPERLIQUID exchange with no external market qualifier.
func fetchHyperliquidInstruments(ctx context.Context, client *http.Client, base string, spec Spec) ([]FetchedInstrument, error) {
	body, err := json.Marshal(map[string]string{"type": "meta"})
	if err != nil {
		return nil, err
	}
	raw, err := callJSON(ctx, client, http.MethodPost, joinURL(base, "/info"), "", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var meta hyperliquidMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("%w: неожиданный ответ со инструментами", ErrRefused)
	}
	instruments := []FetchedInstrument{}
	for _, coin := range meta.Universe {
		if coin.Name == "" {
			continue
		}
		instruments = append(instruments, FetchedInstrument{
			Symbol:   coin.Name,
			Exchange: spec.InstrumentExchanges[0],
		})
	}
	return instruments, nil
}

// fetchInstruments resolves the trading endpoint and dispatches to the
// per-provider fetch client.
func (s *Service) fetchInstruments(ctx context.Context, spec Spec) ([]FetchedInstrument, error) {
	base, ok, err := s.store.ActiveEndpoint(ctx, spec.Code, "trading")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotConfigured
	}
	switch spec.Code {
	case "finam":
		connection, sealed, err := s.store.ServiceConnection(ctx, spec.Code)
		if err != nil {
			return nil, err
		}
		token, err := s.secretValue(connection.ID, sealed, "token")
		if err != nil {
			return nil, err
		}
		instruments, err := fetchFinamInstruments(ctx, s.http, base, token, spec)
		if err != nil {
			return nil, sanitizeErr(err, map[string]string{"token": token})
		}
		return instruments, nil
	case "hyperliquid":
		instruments, err := fetchHyperliquidInstruments(ctx, s.http, base, spec)
		if err != nil {
			return nil, sanitizeErr(err)
		}
		return instruments, nil
	default:
		return nil, &ValidationError{Detail: "Провайдер не поддерживает синхронизацию инструментов"}
	}
}

// secretValue decrypts one sealed secret field of the connection.
func (s *Service) secretValue(connectionID uuid.UUID, sealed []SealedSecret, key string) (string, error) {
	for _, secret := range sealed {
		if secret.FieldKey != key {
			continue
		}
		return s.vault.Open(connectionID, key, secret.KeyVersion, secret.Nonce, secret.Ciphertext)
	}
	return "", fmt.Errorf("%w: у служебного подключения нет секрета %s", ErrNotConfigured, key)
}

// SyncInput is the body of POST /api/SyncProviderInstruments.
type SyncInput struct {
	Provider string `json:"provider"`
}

// SyncInstruments fetches the provider instrument list and applies it
// to the symbol catalog and the provider mappings.
func (s *Service) SyncInstruments(ctx context.Context, code string) (SyncCounters, error) {
	spec, ok := SpecByCode(code)
	if !ok {
		return SyncCounters{}, &ValidationError{Detail: "Неизвестный провайдер: " + code}
	}
	if !spec.Sync || len(spec.InstrumentExchanges) == 0 {
		return SyncCounters{}, &ValidationError{Detail: "Провайдер не поддерживает синхронизацию инструментов"}
	}
	instruments, err := s.fetchInstruments(ctx, spec)
	if err != nil {
		return SyncCounters{}, err
	}
	return s.store.SyncInstruments(ctx, code, instruments)
}
