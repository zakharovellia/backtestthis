package quoteload

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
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
	return Candle{
		Time:   time.UnixMilli(c.Start).UTC(),
		Open:   open,
		High:   high,
		Low:    low,
		Close:  closePrice,
		Volume: volume,
	}, true
}

// Hyperliquid is the client of the Hyperliquid public info API.
type Hyperliquid struct {
	client *client
	creds  Credentials
}

// NewHyperliquid builds the Hyperliquid client.
func NewHyperliquid(creds Credentials, httpClient *http.Client) *Hyperliquid {
	client := newClient(hyperliquidProvider, hyperliquidBaseInterval, httpClient)
	// The info endpoint reports an instrument it does not serve as HTTP 500 with
	// the body "null"; that answer is final.
	client.refusal = func(body string) bool { return strings.TrimSpace(body) == "null" }
	return &Hyperliquid{client: client, creds: creds}
}

// Provider returns the provider code.
func (*Hyperliquid) Provider() string { return hyperliquidProvider }

// Resolve builds the catalog identity of a job symbol: the Hyperliquid coin
// name is the catalog symbol.
func (*Hyperliquid) Resolve(symbol string) (Instrument, error) {
	coin := strings.ToUpper(strings.TrimSpace(symbol))
	if coin == "" {
		return Instrument{}, fmt.Errorf("%w: пустой символ Hyperliquid", ErrRefused)
	}
	return Instrument{
		Exchange:       hyperliquidExchange,
		Symbol:         coin,
		ExternalSymbol: coin,
	}, nil
}

// Instruments lists the live perpetual universe. Delisted coins stay in the
// universe for settlement only and are skipped.
func (h *Hyperliquid) Instruments(ctx context.Context) ([]Instrument, error) {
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
	}
	if len(instruments) == 0 {
		return nil, fmt.Errorf("%w: Hyperliquid вернул пустой список инструментов", ErrRefused)
	}
	return instruments, nil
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

// unknownInstrument reports whether the answer is the API's way of refusing an
// instrument it does not serve: HTTP 500 with the literal body "null". Retrying
// that cannot help, so the client reports it once as a refusal.
func unknownInstrument(err error) bool {
	var status *statusError
	return errors.As(err, &status) && strings.TrimSpace(status.Body) == "null"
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
		if unknownInstrument(err) {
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
