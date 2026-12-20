package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/zakharovellia/backtestthis/streamer/internal/model"
	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
)

// Hyperliquid — поток свечей 1m по WS /ws и история /info (candleSnapshot).
type Hyperliquid struct {
	client *http.Client
}

// NewHyperliquid собирает адаптер; nil-клиент заменяется штатным.
func NewHyperliquid(client *http.Client) *Hyperliquid {
	if client == nil {
		client = NewHTTPClient()
	}
	return &Hyperliquid{client: client}
}

// Open — публичный канал; кодек хранит состояние переката минуты, поэтому
// собирается заново на каждое соединение.
func (*Hyperliquid) Open(_ context.Context, sub providers.Subscription) (Session, error) {
	return Session{
		Subscribe: marshalNoEscape(map[string]any{
			"method": "subscribe",
			"subscription": map[string]string{
				"type":     "candle",
				"coin":     sub.ExternalSymbol,
				"interval": "1m",
			},
		}),
		Codec: &hyperliquidCodec{},
	}, nil
}

// Ping — Hyperliquid сам шлёт ping, gorilla отвечает pong.
func (*Hyperliquid) Ping() []byte { return nil }

// hyperliquidFrame — кадр канала; data у ошибки строка, у свечи объект.
type hyperliquidFrame struct {
	Channel string          `json:"channel"`
	Data    json.RawMessage `json:"data"`
}

type hyperliquidCandle struct {
	Start  int64   `json:"t"`
	End    int64   `json:"T"`
	Open   decimal `json:"o"`
	High   decimal `json:"h"`
	Low    decimal `json:"l"`
	Close  decimal `json:"c"`
	Volume decimal `json:"v"`
}

func (c hyperliquidCandle) bar() (model.Bar, bool) {
	open, ok := c.Open.price()
	if !ok {
		return model.Bar{}, false
	}
	high, ok := c.High.price()
	if !ok {
		return model.Bar{}, false
	}
	low, ok := c.Low.price()
	if !ok {
		return model.Bar{}, false
	}
	closePrice, ok := c.Close.price()
	if !ok {
		return model.Bar{}, false
	}
	return model.Bar{
		Datetime: model.NewStamp(msToTime(c.Start)),
		Open:     open,
		High:     high,
		Low:      low,
		Close:    closePrice,
		Volume:   c.Volume.volume(),
	}, true
}

// hyperliquidCodec следит за перекатом минуты: когда приходит кадр новой
// минуты, предыдущая досылается закрытой, если её ещё не закрыли.
type hyperliquidCodec struct {
	prev       model.Bar
	has        bool
	prevClosed bool
}

// Read разбирает кадр свечи; закрытие определяется по метке конца свечи.
func (c *hyperliquidCodec) Read(frame []byte, now time.Time) ([]model.Tick, error) {
	var parsed hyperliquidFrame
	if err := json.Unmarshal(frame, &parsed); err != nil {
		return nil, fmt.Errorf("hyperliquid: кадр: %w", err)
	}
	switch parsed.Channel {
	case "error":
		var message string
		if err := json.Unmarshal(parsed.Data, &message); err != nil || strings.TrimSpace(message) == "" {
			message = "подписка отклонена"
		}
		return nil, fmt.Errorf("hyperliquid: %s", strings.TrimSpace(message))
	case "candle":
	default:
		return nil, nil
	}
	var candle hyperliquidCandle
	if err := json.Unmarshal(parsed.Data, &candle); err != nil {
		return nil, fmt.Errorf("hyperliquid: свеча: %w", err)
	}
	bar, ok := candle.bar()
	if !ok {
		return nil, nil
	}

	var ticks []model.Tick
	if c.has {
		switch {
		case bar.Datetime.Time().Before(c.prev.Datetime.Time()):
			return nil, nil
		case bar.Datetime.Time().After(c.prev.Datetime.Time()):
			if !c.prevClosed {
				ticks = append(ticks, model.Tick{Bar: c.prev, Closed: true})
			}
			c.prevClosed = false
		}
	}
	closed := candle.End <= now.UnixMilli()
	c.prev = bar
	c.has = true
	c.prevClosed = c.prevClosed || closed
	ticks = append(ticks, model.Tick{Bar: bar, Closed: closed})
	return ticks, nil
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
		bar, ok := candle.bar()
		if !ok {
			continue
		}
		bars = append(bars, bar)
	}
	return filterAndSortBars(bars, from, to), nil
}
