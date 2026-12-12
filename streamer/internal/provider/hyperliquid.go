package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/zakharovellia/trading_helper/streamer/internal/model"
	"github.com/zakharovellia/trading_helper/streamer/internal/providers"
)

// Hyperliquid — поток свечей 1m по WS /ws и история /info (candleSnapshot).
type Hyperliquid struct {
	client *http.Client
}

// NewHyperliquid собирает адаптер; nil-клиент заменяется штатным.
func NewHyperliquid(client *http.Client) *Hyperliquid {
	if client == nil {
		client = http.DefaultClient
	}
	return &Hyperliquid{client: client}
}

// Name — код провайдера.
func (*Hyperliquid) Name() string { return "hyperliquid" }

// Connect — публичный канал, подготовка не нужна.
func (*Hyperliquid) Connect(context.Context, providers.Subscription) (http.Header, error) {
	return nil, nil
}

// SubscribeFrame подписывается на свечи 1m.
func (*Hyperliquid) SubscribeFrame(sub providers.Subscription) []byte {
	return marshalNoEscape(map[string]any{
		"method": "subscribe",
		"subscription": map[string]string{
			"type":     "candle",
			"coin":     sub.ExternalSymbol,
			"interval": "1m",
		},
	})
}

// PingFrame — Hyperliquid сам шлёт ping, gorilla отвечает pong.
func (*Hyperliquid) PingFrame() []byte { return nil }

type hyperliquidFrame struct {
	Channel string             `json:"channel"`
	Data    *hyperliquidCandle `json:"data"`
}

type hyperliquidCandle struct {
	Start  int64 `json:"t"`
	End    int64 `json:"T"`
	Open   num   `json:"o"`
	High   num   `json:"h"`
	Low    num   `json:"l"`
	Close  num   `json:"c"`
	Volume num   `json:"v"`
}

func (c hyperliquidCandle) bar() model.Bar {
	return model.Bar{
		Datetime: model.NewStamp(msToTime(c.Start)),
		Open:     float64(c.Open),
		High:     float64(c.High),
		Low:      float64(c.Low),
		Close:    float64(c.Close),
		Volume:   float64(c.Volume),
	}
}

// Read разбирает кадр свечи; закрытие определяется по метке конца свечи.
func (*Hyperliquid) Read(frame []byte) []model.Tick {
	var parsed hyperliquidFrame
	if err := json.Unmarshal(frame, &parsed); err != nil {
		return nil
	}
	if parsed.Channel != "candle" || parsed.Data == nil {
		return nil
	}
	return []model.Tick{{
		Bar:    parsed.Data.bar(),
		Closed: parsed.Data.End <= time.Now().UnixMilli(),
	}}
}

// History читает минуты через candleSnapshot.
func (h *Hyperliquid) History(ctx context.Context, sub providers.Subscription, from, to time.Time) ([]model.Bar, error) {
	address := sub.Route.HistoryURL
	if address == "" {
		return nil, errors.New("hyperliquid: нет адреса истории")
	}
	payload := marshalNoEscape(map[string]any{
		"type": "candleSnapshot",
		"req": map[string]any{
			"coin":      sub.ExternalSymbol,
			"interval":  "1m",
			"startTime": from.UnixMilli(),
			"endTime":   to.UnixMilli(),
		},
	})
	var candles []hyperliquidCandle
	if err := httpJSON(ctx, h.client, http.MethodPost, address, payload, nil, &candles); err != nil {
		return nil, fmt.Errorf("hyperliquid: история: %w", err)
	}
	bars := make([]model.Bar, 0, len(candles))
	for _, candle := range candles {
		bar := candle.bar()
		if bar.Datetime.Time().Before(from) || !bar.Datetime.Time().Before(to) {
			continue
		}
		bars = append(bars, bar)
	}
	sort.Slice(bars, func(i, j int) bool {
		return bars[i].Datetime.Time().Before(bars[j].Datetime.Time())
	})
	return bars, nil
}
