package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/zakharovellia/trading_helper/streamer/internal/model"
	"github.com/zakharovellia/trading_helper/streamer/internal/providers"
)

// Finam — поток минутных свечей WS /ws и история /v1/instruments/{symbol}/bars;
// служебное подключение открывает JWT-сессию POST /v1/sessions по секрету token.
type Finam struct {
	client *http.Client
	jwt    string
}

// NewFinam собирает адаптер; nil-клиент заменяется штатным.
func NewFinam(client *http.Client) *Finam {
	if client == nil {
		client = http.DefaultClient
	}
	return &Finam{client: client}
}

// Name — код провайдера.
func (*Finam) Name() string { return "finam" }

// Connect открывает JWT-сессию для кадров подписки.
func (f *Finam) Connect(ctx context.Context, sub providers.Subscription) (http.Header, error) {
	jwt, err := f.openSession(ctx, sub)
	if err != nil {
		return nil, err
	}
	f.jwt = jwt
	return nil, nil
}

// openSession открывает JWT-сессию по секрету служебного подключения.
func (f *Finam) openSession(ctx context.Context, sub providers.Subscription) (string, error) {
	connection := sub.Route.Connection
	if connection == nil {
		return "", errors.New("finam: нет служебного подключения")
	}
	secret := connection.Secrets["token"]
	if secret == "" {
		return "", errors.New("finam: нет секрета token")
	}
	base := strings.TrimRight(sub.Route.HistoryURL, "/")
	if base == "" {
		return "", errors.New("finam: нет адреса REST для сессии")
	}
	var parsed struct {
		Token string `json:"token"`
	}
	payload := marshalNoEscape(map[string]string{"secret": secret})
	if err := httpJSON(ctx, f.client, http.MethodPost, base+"/v1/sessions", payload, nil, &parsed); err != nil {
		return "", fmt.Errorf("finam: сессия: %w", err)
	}
	if parsed.Token == "" {
		return "", errors.New("finam: пустой токен сессии")
	}
	return parsed.Token, nil
}

// SubscribeFrame подписывается на минутки инструмента; токен сессии едет в кадре.
func (f *Finam) SubscribeFrame(sub providers.Subscription) []byte {
	return marshalNoEscape(map[string]any{
		"action": "subscribe",
		"params": map[string]any{
			"symbol":    finamSymbol(sub),
			"timeframe": "TIME_FRAME_M1",
			"token":     f.jwt,
		},
	})
}

// PingFrame — Finam не требует прикладного keep-alive.
func (*Finam) PingFrame() []byte { return nil }

// finamSymbol — внешнее имя Finam: тикер и MIC-площадка через собаку.
func finamSymbol(sub providers.Subscription) string {
	if sub.ExternalMarket == "" {
		return sub.ExternalSymbol
	}
	return sub.ExternalSymbol + "@" + sub.ExternalMarket
}

type finamFrame struct {
	Bars []struct {
		Timestamp string `json:"timestamp"`
		Open      num    `json:"open"`
		High      num    `json:"high"`
		Low       num    `json:"low"`
		Close     num    `json:"close"`
		Volume    num    `json:"volume"`
		IsClosed  bool   `json:"is_closed"`
	} `json:"bars"`
}

func (b finamFrame) bar(index int) (model.Bar, bool) {
	stamp, err := time.Parse(time.RFC3339, b.Bars[index].Timestamp)
	if err != nil {
		return model.Bar{}, false
	}
	bar := b.Bars[index]
	return model.Bar{
		Datetime: model.NewStamp(model.MinuteStart(stamp)),
		Open:     float64(bar.Open),
		High:     float64(bar.High),
		Low:      float64(bar.Low),
		Close:    float64(bar.Close),
		Volume:   float64(bar.Volume),
	}, true
}

// Read разбирает кадр с пачкой минут.
func (*Finam) Read(frame []byte) []model.Tick {
	var parsed finamFrame
	if err := json.Unmarshal(frame, &parsed); err != nil {
		return nil
	}
	ticks := make([]model.Tick, 0, len(parsed.Bars))
	for i := range parsed.Bars {
		bar, ok := parsed.bar(i)
		if !ok {
			continue
		}
		ticks = append(ticks, model.Tick{Bar: bar, Closed: parsed.Bars[i].IsClosed})
	}
	return ticks
}

// History читает минутки за диапазон [from, to).
func (f *Finam) History(ctx context.Context, sub providers.Subscription, from, to time.Time) ([]model.Bar, error) {
	base := strings.TrimRight(sub.Route.HistoryURL, "/")
	if base == "" {
		return nil, errors.New("finam: нет адреса истории")
	}
	jwt, err := f.openSession(ctx, sub)
	if err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Set("timeframe", "TIME_FRAME_M1")
	query.Set("interval.start_time", from.UTC().Format("2006-01-02T15:04:05Z"))
	query.Set("interval.end_time", to.UTC().Format("2006-01-02T15:04:05Z"))
	address := fmt.Sprintf("%s/v1/instruments/%s/bars?%s",
		base, url.PathEscape(finamSymbol(sub)), query.Encode())
	var response finamFrame
	headers := map[string]string{"Authorization": "Bearer " + jwt}
	if err := httpJSON(ctx, f.client, http.MethodGet, address, nil, headers, &response); err != nil {
		return nil, fmt.Errorf("finam: история: %w", err)
	}
	bars := make([]model.Bar, 0, len(response.Bars))
	for i := range response.Bars {
		bar, ok := response.bar(i)
		if !ok {
			continue
		}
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
