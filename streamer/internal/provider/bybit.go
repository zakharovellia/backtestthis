package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zakharovellia/backtestthis/streamer/internal/model"
	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
)

// Bybit — поток свечей V5 public WS (kline.1) и история /v5/market/kline.
type Bybit struct {
	client *http.Client
}

// NewBybit собирает адаптер; nil-клиент заменяется штатным.
func NewBybit(client *http.Client) *Bybit {
	if client == nil {
		client = NewHTTPClient()
	}
	return &Bybit{client: client}
}

// Open — публичный канал, подготовка не нужна.
func (*Bybit) Open(_ context.Context, sub providers.Subscription) (Session, error) {
	return Session{
		Subscribe: marshalNoEscape(map[string]any{
			"op":   "subscribe",
			"args": []string{"kline.1." + sub.ExternalSymbol},
		}),
		Codec: bybitCodec{},
	}, nil
}

// Ping — прикладной ping V5 (сервер отвечает pong).
func (*Bybit) Ping() []byte { return []byte(`{"op":"ping"}`) }

type bybitFrame struct {
	Topic   string       `json:"topic"`
	Success *bool        `json:"success"`
	RetMsg  string       `json:"ret_msg"`
	Data    []bybitKline `json:"data"`
}

type bybitKline struct {
	Start   int64   `json:"start"`
	Open    decimal `json:"open"`
	High    decimal `json:"high"`
	Low     decimal `json:"low"`
	Close   decimal `json:"close"`
	Volume  decimal `json:"volume"`
	Confirm bool    `json:"confirm"`
}

type bybitCodec struct{}

// Read разбирает кадр kline; confirm означает закрытую свечу. Отказ подписки
// отдаётся ошибкой, чтобы поток переподключился, а не молчал.
func (bybitCodec) Read(frame []byte, _ time.Time) ([]model.Tick, error) {
	var parsed bybitFrame
	if err := json.Unmarshal(frame, &parsed); err != nil {
		return nil, fmt.Errorf("bybit: кадр: %w", err)
	}
	if parsed.Success != nil && !*parsed.Success {
		message := strings.TrimSpace(parsed.RetMsg)
		if message == "" {
			message = "подписка отклонена"
		}
		return nil, fmt.Errorf("bybit: %s", message)
	}
	if !strings.HasPrefix(parsed.Topic, "kline.") {
		return nil, nil
	}
	ticks := make([]model.Tick, 0, len(parsed.Data))
	for _, kline := range parsed.Data {
		open, ok := kline.Open.price()
		if !ok {
			continue
		}
		high, ok := kline.High.price()
		if !ok {
			continue
		}
		low, ok := kline.Low.price()
		if !ok {
			continue
		}
		closePrice, ok := kline.Close.price()
		if !ok {
			continue
		}
		ticks = append(ticks, model.Tick{
			Bar: model.Bar{
				Datetime: model.NewStamp(msToTime(kline.Start)),
				Open:     open,
				High:     high,
				Low:      low,
				Close:    closePrice,
				Volume:   kline.Volume.volume(),
			},
			Closed: kline.Confirm,
		})
	}
	return ticks, nil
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
	category := bybitCategory(sub.ExternalMarket)
	cursor := to
	for cursor.After(from) {
		query := url.Values{}
		query.Set("category", category)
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
			bars = append(bars, bar)
		}
		if len(response.Result.List) < 1000 || !oldest.Before(cursor) {
			break
		}
		cursor = oldest
	}
	return filterAndSortBars(bars, from, to), nil
}

func bybitCategory(market string) string {
	switch strings.ToLower(strings.TrimSpace(market)) {
	case "spot", "linear", "inverse", "option":
		return strings.ToLower(strings.TrimSpace(market))
	default:
		return "linear"
	}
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
	open, ok := parsePositiveFloat(row[1])
	if !ok {
		return model.Bar{}, false
	}
	high, ok := parsePositiveFloat(row[2])
	if !ok {
		return model.Bar{}, false
	}
	low, ok := parsePositiveFloat(row[3])
	if !ok {
		return model.Bar{}, false
	}
	closePrice, ok := parsePositiveFloat(row[4])
	if !ok {
		return model.Bar{}, false
	}
	volume, ok := parseNonNegativeFloat(row[5])
	if !ok {
		return model.Bar{}, false
	}
	return model.Bar{
		Datetime: model.NewStamp(msToTime(start)),
		Open:     open,
		High:     high,
		Low:      low,
		Close:    closePrice,
		Volume:   volume,
	}, true
}
