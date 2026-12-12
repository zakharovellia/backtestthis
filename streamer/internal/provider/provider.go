package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/zakharovellia/trading_helper/streamer/internal/model"
	"github.com/zakharovellia/trading_helper/streamer/internal/providers"
)

// Handler — приём обновления свечи инструмента.
type Handler func(tick model.Tick)

// Adapter — протокол провайдера в одном соединении.
type Adapter interface {
	Name() string
	// Connect готовит соединение (Finam открывает JWT-сессию) и отдаёт
	// заголовки WebSocket-рукопожатия.
	Connect(ctx context.Context, sub providers.Subscription) (http.Header, error)
	// SubscribeFrame — кадр подписки на инструмент.
	SubscribeFrame(sub providers.Subscription) []byte
	// PingFrame — кадр keep-alive; nil, если провайдер его не требует.
	PingFrame() []byte
	// Read — разбор кадра в обновления свечи; nil — кадр служебный.
	Read(frame []byte) []model.Tick
}

// Historian — REST-история минут для догона пропусков.
type Historian interface {
	// History читает минутные свечи в полуоткрытом диапазоне [from, to).
	History(ctx context.Context, sub providers.Subscription, from, to time.Time) ([]model.Bar, error)
}

// Dialer — установка WebSocket-соединения; тесты подменяют его сервером.
type Dialer interface {
	DialContext(ctx context.Context, url string, headers http.Header) (*websocket.Conn, *http.Response, error)
}

// DefaultDialer — штатный dialer сервиса.
func DefaultDialer() Dialer {
	return &websocket.Dialer{HandshakeTimeout: 10 * time.Second}
}

// num — число из JSON, которое провайдеры отдают строкой или числом.
type num float64

func (n *num) UnmarshalJSON(data []byte) error {
	raw := strings.Trim(string(data), `"`)
	if raw == "" || raw == "null" {
		return nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fmt.Errorf("num: %w", err)
	}
	*n = num(value)
	return nil
}

// msToTime — миллисекунды unix в UTC.
func msToTime(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

// marshalNoEscape — JSON без HTML-экранирования (как serde_json).
func marshalNoEscape(value any) []byte {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// httpJSON выполняет HTTP-запрос и разбирает JSON-ответ.
func httpJSON(ctx context.Context, client *http.Client, method, address string, body []byte, headers map[string]string, dst any) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("статус %d", response.StatusCode)
	}
	return json.Unmarshal(payload, dst)
}
