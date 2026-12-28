package quoteload

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	bybitProvider = "bybit"
	bybitExchange = "BYBIT"
)

// Bybit pacing. The public market endpoints share a per-IP budget of 600
// requests per 5 seconds; the loader stays far below it because every answer
// carries a thousand candles. 20 requests per second is the documented
// per-endpoint rate for market data, so 60 ms between calls keeps one backfill
// inside the per-endpoint budget.
const (
	bybitRequestInterval     = 100 * time.Millisecond
	bybitCategory            = "linear"
	bybitInstrumentPageLimit = 1000
	bybitMaxInstrumentPages  = 50
)

// Bybit kline facts, verified against the live API:
//   - one response carries at most 1000 rows, newest first;
//   - the window is half-open on the upper bound in practice, so a backward
//     page ends one millisecond before the previous page's oldest bar;
//   - the API publishes no depth limit: walking back stops at the contract's
//     listing date, where the answers come empty.
const (
	bybitKlineLimit = 1000
)

// Bybit intervals the stored timeframes map onto.
var bybitIntervals = map[Timeframe]string{
	Minute: "1",
	Daily:  "D",
}

// bybitCryptoAssetTypes are the Bybit symbolType values that mark crypto
// instruments: empty for regular listings, "innovation" for Innovation Zone
// tokens. Stocks, ETFs, commodities and forex share the linear category but
// are not crypto, so they stay out of the quote catalog.
var bybitCryptoAssetTypes = map[string]bool{"": true, "innovation": true}

// bybitInstrumentsPage is one page of GET /v5/market/instruments-info.
type bybitInstrumentsPage struct {
	RetCode int    `json:"retCode"`
	RetMsg  string `json:"retMsg"`
	Result  struct {
		List []struct {
			Symbol       string `json:"symbol"`
			ContractType string `json:"contractType"`
			Status       string `json:"status"`
			QuoteCoin    string `json:"quoteCoin"`
			SymbolType   string `json:"symbolType"`
			LaunchTime   string `json:"launchTime"`
		} `json:"list"`
		NextPageCursor string `json:"nextPageCursor"`
	} `json:"result"`
}

// bybitKline is the answer of GET /v5/market/kline: the rows are string arrays
// of [start, open, high, low, close, volume, turnover], newest first.
type bybitKline struct {
	RetCode int    `json:"retCode"`
	RetMsg  string `json:"retMsg"`
	Result  struct {
		Symbol string     `json:"symbol"`
		List   [][]string `json:"list"`
	} `json:"result"`
}

// Bybit is the client of the Bybit V5 public market API.
type Bybit struct {
	client *client
	creds  Credentials
}

// NewBybit builds the Bybit client.
func NewBybit(creds Credentials, httpClient *http.Client) *Bybit {
	return &Bybit{
		client: newClient(bybitProvider, bybitRequestInterval, httpClient),
		creds:  creds,
	}
}

// Provider returns the provider code.
func (*Bybit) Provider() string { return bybitProvider }

// WithRetry replaces the client's retry and timeout policy.
func (b *Bybit) WithRetry(policy RetryPolicy) *Bybit {
	b.client.retry = policy.withDefaults()
	return b
}

// Resolve builds the catalog identity of a job symbol: the Bybit ticker is the
// catalog symbol, upper-cased.
func (*Bybit) Resolve(_ context.Context, symbol string) (Instrument, error) {
	ticker := strings.ToUpper(strings.TrimSpace(symbol))
	if ticker == "" {
		return Instrument{}, fmt.Errorf("%w: пустой символ Bybit", ErrRefused)
	}
	return Instrument{
		Exchange:       bybitExchange,
		Symbol:         ticker,
		ExternalSymbol: ticker,
	}, nil
}

// Instruments lists the tradable linear perpetuals, walking the listing by
// nextPageCursor until the exchange reports no further page.
func (b *Bybit) Instruments(ctx context.Context) ([]Instrument, error) {
	base, err := endpointOf(ctx, b.creds, bybitProvider, "trading")
	if err != nil {
		return nil, err
	}
	instruments, err := walkPages(ctx, "Bybit", bybitMaxInstrumentPages,
		func(ctx context.Context, cursor string) (page[Instrument], error) {
			pairs := []string{
				"category", bybitCategory,
				"limit", strconv.Itoa(bybitInstrumentPageLimit),
			}
			if cursor != "" {
				pairs = append(pairs, "cursor", cursor)
			}
			var listing bybitInstrumentsPage
			address := joinURL(base, "/v5/market/instruments-info") + queryOf(pairs...)
			if err := b.client.jsonGet(ctx, address, nil, &listing); err != nil {
				return page[Instrument]{}, err
			}
			if listing.RetCode != 0 {
				return page[Instrument]{}, fmt.Errorf("%w: Bybit ответил %d: %s",
					ErrRefused, listing.RetCode, strings.TrimSpace(listing.RetMsg))
			}
			rows := make([]Instrument, 0, len(listing.Result.List))
			for _, row := range listing.Result.List {
				if row.Symbol == "" || row.Status != "Trading" || row.ContractType != "LinearPerpetual" {
					continue
				}
				if row.QuoteCoin != "USDT" || !bybitCryptoAssetTypes[row.SymbolType] {
					continue
				}
				rows = append(rows, Instrument{
					Exchange:       bybitExchange,
					Symbol:         strings.ToUpper(row.Symbol),
					ExternalSymbol: row.Symbol,
					Kind:           ptr("perpetual"),
				})
			}
			return page[Instrument]{Items: rows, Next: listing.Result.NextPageCursor}, nil
		})
	if err != nil {
		return nil, err
	}
	if len(instruments) == 0 {
		return nil, fmt.Errorf("%w: Bybit вернул пустой список инструментов", ErrRefused)
	}
	return instruments, nil
}

// Interval describes how the API serves one stored timeframe.
func (*Bybit) Interval(tf Timeframe) IntervalSpec {
	return IntervalSpec{Name: bybitIntervals[tf], Limit: bybitKlineLimit}
}

// Candles reads one page of closed klines of the inclusive window. Bybit
// always answers the newest `limit` rows of the requested range, so the loader
// walks backwards: the loader's own chunker guarantees the window holds no
// more rows than the limit.
func (b *Bybit) Candles(ctx context.Context, req CandlesRequest) ([]Candle, error) {
	base, err := endpointOf(ctx, b.creds, bybitProvider, "history")
	if err != nil {
		return nil, err
	}
	interval := b.Interval(req.Timeframe)
	limit := req.Limit
	if limit <= 0 || limit > interval.Limit {
		limit = interval.Limit
	}
	pairs := []string{
		"category", bybitCategory,
		"symbol", req.Instrument.ExternalSymbol,
		"interval", interval.Name,
		"limit", strconv.Itoa(limit),
	}
	// start is inclusive and end is exclusive in the API's own contract.
	pairs = append(pairs, "start", strconv.FormatInt(req.From.UnixMilli(), 10))
	if !req.To.IsZero() {
		pairs = append(pairs, "end", strconv.FormatInt(req.To.Add(time.Millisecond).UnixMilli(), 10))
	}
	var answer bybitKline
	address := joinURL(base, "/v5/market/kline") + queryOf(pairs...)
	for attempt := 0; attempt < 6; attempt++ {
		answer = bybitKline{}
		if err := b.client.jsonGet(ctx, address, nil, &answer); err != nil {
			return nil, err
		}
		if answer.RetCode == 0 {
			break
		}
		// 10006 = rate limit exceeded, 10016 = transient service error.
		// Back off 5s -> 10s -> 20s -> 30s -> 30s (~95s total) so Bybit's IP window resets.
		if (answer.RetCode == 10006 || answer.RetCode == 10016) && attempt < 5 {
			delay := (5 * time.Second) << attempt
			if delay > 30*time.Second {
				delay = 30 * time.Second
			}
			if b.client.retry.MaxDelay > 0 && b.client.retry.MaxDelay < time.Second && delay > b.client.retry.MaxDelay {
				delay = b.client.retry.MaxDelay
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
				continue
			}
		}
		return nil, fmt.Errorf("%w: Bybit ответил %d: %s",
			ErrRefused, answer.RetCode, strings.TrimSpace(answer.RetMsg))
	}
	candles := make([]Candle, 0, len(answer.Result.List))
	for _, row := range answer.Result.List {
		candle, ok := bybitCandle(row)
		if !ok {
			continue
		}
		candles = append(candles, candle)
	}
	// The API answers newest first; every source returns ascending candles.
	slices.SortFunc(candles, func(a, b Candle) int { return a.Time.Compare(b.Time) })
	return candles, nil
}

// bybitCandle converts one kline row, dropping malformed rows.
func bybitCandle(row []string) (Candle, bool) {
	if len(row) < 6 {
		return Candle{}, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(row[0]), 10, 64)
	if err != nil || start <= 0 {
		return Candle{}, false
	}
	values := make([]float64, 0, 5)
	for _, raw := range row[1:6] {
		value, ok := parseFloat(raw)
		if !ok {
			return Candle{}, false
		}
		values = append(values, value)
	}
	candle := Candle{
		Time:   time.UnixMilli(start).UTC(),
		Open:   values[0],
		High:   values[1],
		Low:    values[2],
		Close:  values[3],
		Volume: values[4],
	}
	if !validCandle(candle) {
		return Candle{}, false
	}
	return candle, true
}
