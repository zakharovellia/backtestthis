package quoteload

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	hyperliquidProvider = "hyperliquid"
	hyperliquidExchange = "HYPERLIQUID"
)

// Hyperliquid pacing. The info endpoint shares a per-IP weight budget of 1200
// per minute, and candleSnapshot charges one extra weight unit per 60 candles
// returned: a full 5000-candle answer costs about 84 units, so the pause after
// a page is charged by what the exchange actually returned, not merely by the
// request count.
const (
	hyperliquidBaseInterval   = 50 * time.Millisecond
	hyperliquidWeightInterval = 50 * time.Millisecond
	hyperliquidWeightUnit     = 60
)

// Hyperliquid candle facts, verified against the live API:
//   - one candleSnapshot answers at most 5000 candles;
//   - startTime and endTime are both inclusive;
//   - older history is dropped by the exchange, so a window older than the
//     newest 5000 candles of the interval answers empty;
//   - an unknown coin answers HTTP 500 with the literal body "null".
const hyperliquidLimit = 5000

// hyperliquidIntervals maps the stored timeframes onto the API interval names.
var hyperliquidIntervals = map[Timeframe]string{
	Minute: "1m",
	Daily:  "1d",
}

// errUnknownCoin is the refusal the HTTP hook reports for a coin the exchange
// does not serve; Candles turns it into the refusal the loader sees.
var errUnknownCoin = errors.New("Hyperliquid не знает инструмент")

// hyperliquidMeta is the answer of POST /info type=meta.
type hyperliquidMeta struct {
	Universe []struct {
		Name       string `json:"name"`
		IsDelisted bool   `json:"isDelisted"`
	} `json:"universe"`
	Err *string `json:"err"`
}

// hyperliquidCandle is one row of candleSnapshot. The prices arrive as strings
// and the timestamps as unix milliseconds.
type hyperliquidCandle struct {
	Start  int64  `json:"t"`
	Open   string `json:"o"`
	High   string `json:"h"`
	Low    string `json:"l"`
	Close  string `json:"c"`
	Volume string `json:"v"`
}

// candle converts one row, dropping the rows with a malformed price: inventing
// a price from a broken field would be worse than missing the bar.
func (c hyperliquidCandle) candle() (Candle, bool) {
	open, ok := parseFloat(strings.TrimSpace(c.Open))
	if !ok {
		return Candle{}, false
	}
	high, ok := parseFloat(strings.TrimSpace(c.High))
	if !ok {
		return Candle{}, false
	}
	low, ok := parseFloat(strings.TrimSpace(c.Low))
	if !ok {
		return Candle{}, false
	}
	closePrice, ok := parseFloat(strings.TrimSpace(c.Close))
	if !ok {
		return Candle{}, false
	}
	volume, ok := parseFloat(strings.TrimSpace(c.Volume))
	if !ok {
		return Candle{}, false
	}
	if open <= 0 || high <= 0 || low <= 0 || closePrice <= 0 || volume < 0 {
		return Candle{}, false
	}
	return Candle{
		Time:   time.UnixMilli(c.Start).UTC(),
		Open:   open,
		High:   high,
		Low:    low,
		Close:  closePrice,
		Volume: volume,
	}, true
}

// hyperliquidUniverse is the cached meta answer: the active instruments and
// the lower-case coin map, so a symbol resolves to the exchange's own casing
// without guessing it.
type hyperliquidUniverse struct {
	instruments []Instrument
	byLower     map[string]string
}

// Hyperliquid is the client of the Hyperliquid public info API. It caches the
// coin universe, so resolving a job symbol does not refetch meta per symbol.
type Hyperliquid struct {
	client *client
	creds  Credentials

	mu     sync.Mutex
	cached *hyperliquidUniverse
}

// NewHyperliquid builds the Hyperliquid client.
func NewHyperliquid(creds Credentials, httpClient *http.Client) *Hyperliquid {
	client := newClient(hyperliquidProvider, hyperliquidBaseInterval, httpClient)
	// The info endpoint reports an instrument it does not serve as HTTP 500 with
	// the body "null"; that answer is final.
	client.refusal = func(status int, body string) error {
		if status == http.StatusInternalServerError && strings.TrimSpace(body) == "null" {
			return errUnknownCoin
		}
		return nil
	}
	return &Hyperliquid{client: client, creds: creds}
}

// WithRetry replaces the client's retry and timeout policy.
func (h *Hyperliquid) WithRetry(policy RetryPolicy) *Hyperliquid {
	h.client.retry = policy.withDefaults()
	return h
}

// Provider returns the provider code.
func (*Hyperliquid) Provider() string { return hyperliquidProvider }

// Resolve builds the catalog identity of a job symbol from the coin universe.
// The coin is matched case-insensitively and reported in the exchange's own
// casing, so "KPEPE" resolves to the coin kPEPE and an unknown coin is refused
// before any candle request.
func (h *Hyperliquid) Resolve(ctx context.Context, symbol string) (Instrument, error) {
	requested := strings.TrimSpace(symbol)
	if requested == "" {
		return Instrument{}, fmt.Errorf("%w: пустой символ Hyperliquid", ErrRefused)
	}
	universe, err := h.universe(ctx)
	if err != nil {
		return Instrument{}, err
	}
	coin, ok := findCoin(universe, requested)
	if !ok {
		// A coin listed after the cache was filled is still resolved: the miss
		// refetches meta once.
		universe, err = h.refreshUniverse(ctx)
		if err != nil {
			return Instrument{}, err
		}
		if coin, ok = findCoin(universe, requested); !ok {
			return Instrument{}, fmt.Errorf("%w: Hyperliquid не знает инструмент %s",
				ErrRefused, strings.ToUpper(requested))
		}
	}
	return Instrument{
		Exchange:       hyperliquidExchange,
		Symbol:         strings.ToUpper(coin),
		ExternalSymbol: coin,
		Kind:           ptr("perpetual"),
	}, nil
}

// findCoin looks the requested coin up case-insensitively.
func findCoin(universe *hyperliquidUniverse, requested string) (string, bool) {
	coin, ok := universe.byLower[strings.ToLower(requested)]
	return coin, ok
}

// universe returns the cached meta answer, fetching it on first use.
func (h *Hyperliquid) universe(ctx context.Context) (*hyperliquidUniverse, error) {
	h.mu.Lock()
	cached := h.cached
	h.mu.Unlock()
	if cached != nil {
		return cached, nil
	}
	return h.refreshUniverse(ctx)
}

// refreshUniverse fetches meta and replaces the cache.
func (h *Hyperliquid) refreshUniverse(ctx context.Context) (*hyperliquidUniverse, error) {
	base, err := endpointOf(ctx, h.creds, hyperliquidProvider, "trading")
	if err != nil {
		return nil, err
	}
	var meta hyperliquidMeta
	if err := h.client.jsonPost(ctx, joinURL(base, "/info"),
		map[string]string{"type": "meta"}, nil, &meta); err != nil {
		return nil, err
	}
	// The API reports a refused request inside a 200 answer. An error read as
	// an empty universe would look like "no instruments" instead of a failure.
	if meta.Err != nil {
		return nil, fmt.Errorf("%w: %s", ErrRefused, strings.TrimSpace(*meta.Err))
	}
	instruments := make([]Instrument, 0, len(meta.Universe))
	byLower := make(map[string]string, len(meta.Universe))
	for _, coin := range meta.Universe {
		if coin.Name == "" || coin.IsDelisted {
			continue
		}
		instruments = append(instruments, Instrument{
			Exchange:       hyperliquidExchange,
			Symbol:         strings.ToUpper(coin.Name),
			ExternalSymbol: coin.Name,
			Kind:           ptr("perpetual"),
		})
		byLower[strings.ToLower(coin.Name)] = coin.Name
	}
	if len(instruments) == 0 {
		return nil, fmt.Errorf("%w: Hyperliquid вернул пустой список инструментов", ErrRefused)
	}
	universe := &hyperliquidUniverse{instruments: instruments, byLower: byLower}
	h.mu.Lock()
	h.cached = universe
	h.mu.Unlock()
	return universe, nil
}

// Instruments lists the live perpetual universe and refreshes the cache the
// symbol resolution reads. Delisted coins stay in the universe for settlement
// only and are skipped.
func (h *Hyperliquid) Instruments(ctx context.Context) ([]Instrument, error) {
	universe, err := h.refreshUniverse(ctx)
	if err != nil {
		return nil, err
	}
	return append([]Instrument(nil), universe.instruments...), nil
}

// Interval describes how the API serves one stored timeframe. The exchange
// keeps roughly the newest 5000 candles of every interval, so the documented
// depth is the limit times the candle width.
func (*Hyperliquid) Interval(tf Timeframe) IntervalSpec {
	return IntervalSpec{
		Name:  hyperliquidIntervals[tf],
		Limit: hyperliquidLimit,
		Depth: time.Duration(hyperliquidLimit) * tf.Step(),
	}
}

// Candles reads the candles of the inclusive window. The caller's window holds
// at most the interval's limit candles, so one request answers it fully.
func (h *Hyperliquid) Candles(ctx context.Context, req CandlesRequest) ([]Candle, error) {
	base, err := endpointOf(ctx, h.creds, hyperliquidProvider, "history")
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"type": "candleSnapshot",
		"req": map[string]any{
			"coin":      req.Instrument.ExternalSymbol,
			"interval":  h.Interval(req.Timeframe).Name,
			"startTime": req.From.UnixMilli(),
			"endTime":   req.To.UnixMilli(),
		},
	}
	var rows []hyperliquidCandle
	if err := h.client.jsonPost(ctx, base, payload, nil, &rows); err != nil {
		if errors.Is(err, errUnknownCoin) {
			return nil, fmt.Errorf("%w: Hyperliquid не знает инструмент %s",
				ErrRefused, req.Instrument.ExternalSymbol)
		}
		return nil, err
	}
	// Charge the returned rows against the weight budget before the next call
	// is paced: the extra weight is what a big page costs.
	h.client.pace.charge(len(rows)/hyperliquidWeightUnit+1, hyperliquidWeightInterval)

	candles := make([]Candle, 0, len(rows))
	for _, row := range rows {
		if candle, ok := row.candle(); ok {
			candles = append(candles, candle)
		}
	}
	return candles, nil
}
