package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/finamcatalog"
)

// MOEX ISS public metadata is served over plain HTTP too; HTTPS uses the
// Russian Trusted Root CA which is absent from standard Linux/Alpine bundles.
const moexISSDefaultBase = "http://iss.moex.com"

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
		SzDecimals *int   `json:"szDecimals"`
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
		var lotSize *float64
		if coin.SzDecimals != nil && *coin.SzDecimals >= 0 && *coin.SzDecimals <= 18 {
			step := math.Pow10(-*coin.SzDecimals)
			lotSize = &step
		}
		instruments = append(instruments, FetchedInstrument{
			Symbol:         strings.ToUpper(coin.Name),
			ExternalSymbol: coin.Name,
			Exchange:       spec.InstrumentExchanges[0],
			LotSize:        lotSize,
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

// bybitInstrument is one row of the linear listing with its price and lot
// precision filters.
type bybitInstrument struct {
	Symbol       string `json:"symbol"`
	ContractType string `json:"contractType"`
	Status       string `json:"status"`
	PriceFilter  struct {
		TickSize string `json:"tickSize"`
	} `json:"priceFilter"`
	LotSizeFilter struct {
		QtyStep string `json:"qtyStep"`
	} `json:"lotSizeFilter"`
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
				TickSize: parsePositiveFloat(row.PriceFilter.TickSize),
				LotSize:  parsePositiveFloat(row.LotSizeFilter.QtyStep),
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

type moexISSSecurities struct {
	Securities struct {
		Columns []string `json:"columns"`
		Data    [][]any  `json:"data"`
	} `json:"securities"`
}

type moexInstrumentSpec struct {
	TickSize   *float64
	PointValue *float64
	LotSize    *float64
}

// enrichFinamMOEXSpecs attaches tick_size, point_value, and lot_size from
// the public MOEX ISS boards (FORTS futures and TQBR equities). Failures are
// non-fatal so Finam catalog sync never breaks when ISS is unavailable, and
// already stored specs stay intact via upsertSymbol's nil-preserving merge.
func enrichFinamMOEXSpecs(ctx context.Context, client *http.Client, issBase string, instruments []FetchedInstrument) {
	if strings.TrimSpace(issBase) == "" || len(instruments) == 0 {
		return
	}
	hasFutures, hasEquities := false, false
	for _, inst := range instruments {
		if inst.Type == nil {
			continue
		}
		switch *inst.Type {
		case "FUTURES":
			hasFutures = true
		case "EQUITIES":
			hasEquities = true
		}
	}
	futuresSpecs := map[string]moexInstrumentSpec{}
	if hasFutures {
		specs, err := fetchMOEXISSSpecs(ctx, client, joinURL(issBase,
			"/iss/engines/futures/markets/forts/securities.json?iss.meta=off&iss.only=securities&securities.columns=SECID,MINSTEP,STEPPRICE,LOTVOLUME"),
			"STEPPRICE", "LOTVOLUME")
		if err != nil {
			slog.Warn("providers: MOEX ISS FORTS specs unavailable", "error", err)
		} else {
			futuresSpecs = specs
		}
	}
	equitiesSpecs := map[string]moexInstrumentSpec{}
	if hasEquities {
		specs, err := fetchMOEXISSSpecs(ctx, client, joinURL(issBase,
			"/iss/engines/stock/markets/shares/boards/TQBR/securities.json?iss.meta=off&iss.only=securities&securities.columns=SECID,MINSTEP,LOTSIZE"),
			"", "LOTSIZE")
		if err != nil {
			slog.Warn("providers: MOEX ISS TQBR specs unavailable", "error", err)
		} else {
			equitiesSpecs = specs
		}
	}
	for i := range instruments {
		inst := &instruments[i]
		if inst.Type == nil {
			continue
		}
		key := strings.ToUpper(inst.Symbol)
		switch *inst.Type {
		case "FUTURES":
			if spec, ok := futuresSpecs[key]; ok {
				inst.TickSize = spec.TickSize
				inst.PointValue = spec.PointValue
				inst.LotSize = spec.LotSize
			}
			if inst.LotSize == nil {
				one := 1.0
				inst.LotSize = &one
			}
		case "EQUITIES":
			if spec, ok := equitiesSpecs[key]; ok {
				inst.TickSize = spec.TickSize
				inst.LotSize = spec.LotSize
			}
		}
	}
}

func fetchMOEXISSSpecs(ctx context.Context, client *http.Client, endpoint, pointCol, lotCol string) (map[string]moexInstrumentSpec, error) {
	raw, err := callJSON(ctx, client, http.MethodGet, endpoint, "", nil)
	if err != nil {
		return nil, err
	}
	var payload moexISSSecurities
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	cols := make(map[string]int, len(payload.Securities.Columns))
	for idx, name := range payload.Securities.Columns {
		cols[strings.ToUpper(name)] = idx
	}
	secIdx, ok := cols["SECID"]
	if !ok {
		return nil, fmt.Errorf("MOEX ISS response missing SECID column")
	}
	minStepIdx, hasMinStep := cols["MINSTEP"]
	pointIdx, hasPoint := cols[pointCol]
	lotIdx, hasLot := cols[lotCol]

	out := make(map[string]moexInstrumentSpec, len(payload.Securities.Data))
	for _, row := range payload.Securities.Data {
		if secIdx >= len(row) {
			continue
		}
		secID, _ := row[secIdx].(string)
		secID = strings.ToUpper(strings.TrimSpace(secID))
		if secID == "" {
			continue
		}
		var spec moexInstrumentSpec
		if hasMinStep && minStepIdx < len(row) {
			spec.TickSize = parsePositiveFloat(row[minStepIdx])
		}
		if pointCol != "" && hasPoint && pointIdx < len(row) {
			spec.PointValue = parsePositiveFloat(row[pointIdx])
		}
		if lotCol != "" && hasLot && lotIdx < len(row) {
			spec.LotSize = parsePositiveFloat(row[lotIdx])
		}
		out[secID] = spec
	}
	return out, nil
}

func parsePositiveFloat(raw any) *float64 {
	var v float64
	switch x := raw.(type) {
	case float64:
		v = x
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return nil
		}
		v = parsed
	default:
		return nil
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return nil
	}
	return &v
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
		enrichFinamMOEXSpecs(ctx, s.http, s.moexISSBase, instruments)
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
