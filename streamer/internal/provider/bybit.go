package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zakharovellia/trading_helper/streamer/internal/model"
	"github.com/zakharovellia/trading_helper/streamer/internal/providers"
)

// Bybit — поток свечей V5 public WS (kline.1) и история /v5/market/kline.
type Bybit struct {
	client *http.Client
}

// NewBybit собирает адаптер; nil-клиент заменяется штатным.
func NewBybit(client *http.Client) *Bybit {
	if client == nil {
		client = http.DefaultClient
	}
	return &Bybit{client: client}
}

// Name — код провайдера.
func (*Bybit) Name() string { return "bybit" }

// Connect — публичный канал, подготовка не нужна.
func (*Bybit) Connect(context.Context, providers.Subscription) (http.Header, error) {
	return nil, nil
}

// SubscribeFrame подписывается на минутные свечи инструмента.
func (*Bybit) SubscribeFrame(sub providers.Subscription) []byte {
	return marshalNoEscape(map[string]any{
		"op":   "subscribe",
		"args": []string{"kline.1." + sub.ExternalSymbol},
	})
}

// PingFrame — прикладной ping V5 (сервер отвечает pong).
func (*Bybit) PingFrame() []byte { return []byte(`{"op":"ping"}`) }

type bybitFrame struct {
	Topic string       `json:"topic"`
	Data  []bybitKline `json:"data"`
}

type bybitKline struct {
	Start   int64 `json:"start"`
	Open    num   `json:"open"`
	High    num   `json:"high"`
	Low     num   `json:"low"`
	Close   num   `json:"close"`
	Volume  num   `json:"volume"`
	Confirm bool  `json:"confirm"`
}

// Read разбирает кадр kline; confirm означает закрытую свечу.
func (*Bybit) Read(frame []byte) []model.Tick {
	var parsed bybitFrame
	if err := json.Unmarshal(frame, &parsed); err != nil {
		return nil
	}
	if !strings.HasPrefix(parsed.Topic, "kline.") {
		return nil
	}
	ticks := make([]model.Tick, 0, len(parsed.Data))
	for _, kline := range parsed.Data {
		ticks = append(ticks, model.Tick{
			Bar: model.Bar{
				Datetime: model.NewStamp(msToTime(kline.Start)),
				Open:     float64(kline.Open),
				High:     float64(kline.High),
				Low:      float64(kline.Low),
				Close:    float64(kline.Close),
				Volume:   float64(kline.Volume),
			},
			Closed: kline.Confirm,
		})
	}
	return ticks
}

type bybitHistory struct {
	RetCode int    `json:"retCode"`
	RetMsg  string `json:"retMsg"`
	Result  struct {
		List [][]string `json:"list"`
	} `json:"result"`
}

// History читает минуты постранично: Bybit отдаёт не больше 1000 свечей за
// запрос в обратном порядке.
func (b *Bybit) History(ctx context.Context, sub providers.Subscription, from, to time.Time) ([]model.Bar, error) {
	base := strings.TrimRight(sub.Route.HistoryURL, "/")
	if base == "" {
		return nil, errors.New("bybit: нет адреса истории")
	}
	bars := make([]model.Bar, 0)
	cursor := to
	for cursor.After(from) {
		query := url.Values{}
		query.Set("category", "linear")
		query.Set("symbol", sub.ExternalSymbol)
		query.Set("interval", "1")
		query.Set("start", strconv.FormatInt(from.UnixMilli(), 10))
		query.Set("end", strconv.FormatInt(cursor.UnixMilli(), 10))
		query.Set("limit", "1000")
		var response bybitHistory
		if err := httpJSON(ctx, b.client, http.MethodGet, base+"/v5/market/kline?"+query.Encode(), nil, nil, &response); err != nil {
			return nil, fmt.Errorf("bybit: история: %w", err)
		}
		if response.RetCode != 0 {
			return nil, fmt.Errorf("bybit: история: %s", response.RetMsg)
		}
		oldest := cursor
		for _, row := range response.Result.List {
			bar, ok := bybitRow(row)
			if !ok {
				continue
			}
			if bar.Datetime.Time().Before(oldest) {
				oldest = bar.Datetime.Time()
			}
			if bar.Datetime.Time().Before(from) || !bar.Datetime.Time().Before(to) {
				continue
			}
			bars = append(bars, bar)
		}
		if len(response.Result.List) < 1000 || !oldest.Before(cursor) {
			break
		}
		cursor = oldest
	}
	sort.Slice(bars, func(i, j int) bool {
		return bars[i].Datetime.Time().Before(bars[j].Datetime.Time())
	})
	return bars, nil
}

// bybitRow — строка kline: [start, open, high, low, close, volume, turnover].
func bybitRow(row []string) (model.Bar, bool) {
	if len(row) < 6 {
		return model.Bar{}, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(row[0]), 10, 64)
	if err != nil {
		return model.Bar{}, false
	}
	values := make([]float64, 0, 4)
	for _, raw := range row[1:6] {
		value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return model.Bar{}, false
		}
		values = append(values, value)
	}
	return model.Bar{
		Datetime: model.NewStamp(msToTime(start)),
		Open:     values[0],
		High:     values[1],
		Low:      values[2],
		Close:    values[3],
		Volume:   values[4],
	}, true
}
