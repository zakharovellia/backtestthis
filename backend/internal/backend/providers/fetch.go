package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/finamcatalog"
)

// Instrument fetches mirror the probe clients: one isolated function per
// provider, every URL resolved from provider_endpoints.

// finamAsset is one row of GET /v1/assets/all (api.finam.ru/docs/rest).
type finamAsset struct {
	Ticker     string  `json:"ticker"`
	MIC        string  `json:"mic"`
	Type       *string `json:"type"`
	IsArchived bool    `json:"is_archived"`
}

type finamAssets struct {
	Assets     []finamAsset `json:"assets"`
	NextCursor string       `json:"next_cursor"`
}

// finamMaxPages bounds the cursor walk of one listing: the live listing takes
// about fifty pages, so the cap only catches a cursor that never ends.
const finamMaxPages = 200

// fetchFinamInstruments opens a session with the platform connection's
// token and walks the provider's assets page by page. The catalog keeps only
// the asset classes the platform trades: Moscow stocks and futures (see
// finamcatalog). Archived assets are skipped and get deactivated by the sync.
func fetchFinamInstruments(ctx context.Context, client *http.Client, base, token string, spec Spec) ([]FetchedInstrument, error) {
	sessionToken, err := openFinamSession(ctx, client, base, token)
	if err != nil {
		return nil, err
	}

	instruments := []FetchedInstrument{}
	seen := map[string]bool{}
	cursor := ""
	for page := 1; ; page++ {
		query := url.Values{}
		query.Set("only_active", "true")
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		raw, err := callJSONClosing(ctx, client, http.MethodGet,
			joinURL(base, "/v1/assets/all?"+query.Encode()), "Bearer "+sessionToken, nil)
		if err != nil {
			return nil, err
		}
		var listing finamAssets
		if err := json.Unmarshal(raw, &listing); err != nil {
			return nil, fmt.Errorf("%w: неожиданный ответ с инструментами", ErrRefused)
		}
		for _, row := range listing.Assets {
			exchange, ok := finamcatalog.Keep(row.MIC, row.Type)
			if !ok || row.Ticker == "" || row.IsArchived || !slices.Contains(spec.InstrumentExchanges, exchange) {
				continue
			}
			market := row.MIC
			instruments = append(instruments, FetchedInstrument{
				Symbol:   row.Ticker,
				Exchange: exchange,
				Type:     row.Type,
				Market:   &market,
			})
		}
		next := strings.TrimSpace(listing.NextCursor)
		if next == "" || next == "0" {
			return instruments, nil
		}
		if seen[next] || page >= finamMaxPages {
			return nil, fmt.Errorf("%w: Finam не закончил список инструментов за %d страниц", ErrRefused, page)
		}
		seen[next] = true
		cursor = next
	}
}

// hyperliquidMeta is the universe answer of POST /info type=meta. The
// shape is checked against the live API: 235 coins, the delisted ones
// carrying "isDelisted": true.
type hyperliquidMeta struct {
	Universe []struct {
		Name       string `json:"name"`
		IsDelisted bool   `json:"isDelisted"`
	} `json:"universe"`
	Err *string `json:"err"`
}

// fetchHyperliquidInstruments lists the perpetual universe; every live
// coin lands on the HYPERLIQUID exchange with no external market
// qualifier. Delisted coins are skipped: the exchange keeps them in the
// universe for settlement only. The catalog symbol is the upper-cased
// coin, the one canonical form the instrument sync and the quote loader
// agree on; the exchange's own casing (kPEPE) rides along as the provider
// name, because candleSnapshot and the candle stream only answer it.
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
	// The API reports a refused request inside a 200 answer. An error
	// read as an empty universe would deactivate the whole catalog.
	if meta.Err != nil {
		return nil, fmt.Errorf("%w: %s", ErrRefused, strings.TrimSpace(*meta.Err))
	}
	instruments := []FetchedInstrument{}
	for _, coin := range meta.Universe {
		if coin.Name == "" || coin.IsDelisted {
			continue
		}
		instruments = append(instruments, FetchedInstrument{
			Symbol:         strings.ToUpper(coin.Name),
			ExternalSymbol: coin.Name,
			Exchange:       spec.InstrumentExchanges[0],
		})
	}
	return instruments, nil
}

// bybitPage is one page of GET /v5/market/instruments-info?category=linear.
// The exchange answers {"retCode":0,"result":{"list":[…],
// "nextPageCursor":"…"}}; a non-zero retCode carries the refusal text.
type bybitPage struct {
	RetCode int    `json:"retCode"`
	RetMsg  string `json:"retMsg"`
	Result  struct {
		List           []bybitInstrument `json:"list"`
		NextPageCursor string            `json:"nextPageCursor"`
	} `json:"result"`
}

// bybitInstrument is one row of the linear listing. Only the fields the
// sync reads are decoded: the row carries price and lot filters too.
type bybitInstrument struct {
	Symbol       string `json:"symbol"`
	ContractType string `json:"contractType"`
	Status       string `json:"status"`
}

// Bybit returns the whole linear listing on one page today (946 rows);
// the pager keeps its contract for a listing that grows past it.
const (
	bybitPageLimit = 1000
	bybitMaxPages  = 50
)

// fetchBybitInstruments lists the tradable linear perpetuals of the
// public market API. The listing is walked by nextPageCursor until the
// exchange reports no further page; a repeated cursor or a walk past
// bybitMaxPages is an error, so a truncated catalog never reaches the
// symbol sync.
func fetchBybitInstruments(ctx context.Context, client *http.Client, base string, spec Spec) ([]FetchedInstrument, error) {
	instruments := []FetchedInstrument{}
	seen := map[string]bool{}
	cursor := ""
	for page := 1; ; page++ {
		query := url.Values{}
		query.Set("category", "linear")
		query.Set("limit", strconv.Itoa(bybitPageLimit))
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		raw, err := callJSON(ctx, client, http.MethodGet,
			joinURL(base, "/v5/market/instruments-info?"+query.Encode()), "", nil)
		if err != nil {
			return nil, err
		}
		var listing bybitPage
		if err := json.Unmarshal(raw, &listing); err != nil {
			return nil, fmt.Errorf("%w: неожиданный ответ со инструментами", ErrRefused)
		}
		if listing.RetCode != 0 {
			return nil, fmt.Errorf("%w: Bybit ответил %d: %s",
				ErrRefused, listing.RetCode, strings.TrimSpace(listing.RetMsg))
		}
		for _, row := range listing.Result.List {
			if row.Symbol == "" || row.Status != "Trading" || row.ContractType != "LinearPerpetual" {
				continue
			}
			instruments = append(instruments, FetchedInstrument{
				Symbol:   row.Symbol,
				Exchange: spec.InstrumentExchanges[0],
			})
		}
		cursor = listing.Result.NextPageCursor
		if cursor == "" {
			return instruments, nil
		}
		if seen[cursor] || page >= bybitMaxPages {
			return nil, fmt.Errorf("%w: Bybit не закончил список инструментов за %d страниц", ErrRefused, page)
		}
		seen[cursor] = true
	}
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
	case "bybit":
		instruments, err := fetchBybitInstruments(ctx, s.http, base, spec)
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
