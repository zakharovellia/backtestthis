package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/zakharovellia/backtestthis/streamer/internal/model"
	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
)

// Handler — приём обновления свечи инструмента.
type Handler func(ctx context.Context, tick model.Tick)

// Codec — разбор кадров соединения в обновления свечей.
type Codec interface {
	Read(frame []byte, now time.Time) ([]model.Tick, error)
}

// Session — подготовленное провайдером соединение: заголовки рукопожатия,
// кадр подписки и кодек кадров. Кодек хранит состояние кадра, поэтому он
// собирается заново на каждое соединение.
type Session struct {
	Headers   http.Header
	Subscribe []byte
	Codec     Codec
}

// Adapter — протокол провайдера: WebSocket-поток и REST-история.
type Adapter interface {
	// Open готовит соединение (Finam открывает JWT-сессию) и отдаёт
	// заголовки рукопожатия, кадр подписки и кодек кадров.
	Open(ctx context.Context, sub providers.Subscription) (Session, error)
	// Ping — кадр прикладного keep-alive; nil, если провайдер его не требует.
	Ping() []byte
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

// NewHTTPClient — штатный HTTP-клиент адаптеров.
func NewHTTPClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second}
}

// decimal — строгое число JSON. Провайдеры отдают цену строкой, числом или
// обёрткой Finam {"value":"12.3"}; пустое значение остаётся !ok, а битый
// синтаксис, NaN, Inf или отрицательное число роняют разбор.
type decimal struct {
	value float64
	ok    bool
}

func (d *decimal) UnmarshalJSON(data []byte) error {
	*d = decimal{}
	raw := bytes.TrimSpace(data)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	switch raw[0] {
	case '{':
		var wrapper struct {
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil {
			return fmt.Errorf("decimal: %w", err)
		}
		if len(wrapper.Value) == 0 {
			return nil
		}
		return d.UnmarshalJSON(wrapper.Value)
	case '"':
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return fmt.Errorf("decimal: %w", err)
		}
		return d.set(text)
	default:
		return d.set(string(raw))
	}
}

func (d *decimal) set(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fmt.Errorf("decimal: %w", err)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("decimal: не конечное число %q", raw)
	}
	if value < 0 {
		return fmt.Errorf("decimal: отрицательное число %q", raw)
	}
	d.value = value
	d.ok = true
	return nil
}

// price — цена свечи; отсутствующая или нулевая цена не превращается в 0.0.
func (d decimal) price() (float64, bool) {
	if !d.ok || d.value <= 0 {
		return 0, false
	}
	return d.value, true
}

// volume — объём свечи; отсутствующее значение даёт 0.
func (d decimal) volume() float64 {
	if !d.ok {
		return 0
	}
	return d.value
}

// parsePositiveFloat читает цену из строки REST-ответа.
func parsePositiveFloat(raw string) (float64, bool) {
	value, ok := parseNonNegativeFloat(raw)
	if !ok || value <= 0 {
		return 0, false
	}
	return value, true
}

// parseNonNegativeFloat читает неотрицательное число из строки.
func parseNonNegativeFloat(raw string) (float64, bool) {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, false
	}
	return value, true
}

// filterAndSortBars оставляет свечи в полуоткрытом диапазоне [from, to) и
// сортирует их по возрастанию времени.
func filterAndSortBars(bars []model.Bar, from, to time.Time) []model.Bar {
	filtered := make([]model.Bar, 0, len(bars))
	for _, bar := range bars {
		if bar.Datetime.Time().Before(from) || !bar.Datetime.Time().Before(to) {
			continue
		}
		filtered = append(filtered, bar)
	}
	sort.Slice(filtered, func(i, j int) bool {
		return filtered[i].Datetime.Time().Before(filtered[j].Datetime.Time())
	})
	return filtered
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

// statusError — ответ с не-2xx кодом; тело сохраняется, чтобы вызывающий мог
// узнать документированный отказ, а лог получил контекст.
type statusError struct {
	Code int
	Body string
}

func (e *statusError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("статус %d", e.Code)
	}
	return fmt.Sprintf("статус %d: %s", e.Code, e.Body)
}

// statusBodyLimit — сколько рун тела ошибки оставляем в сообщении.
const statusBodyLimit = 256

// clipBody обрезает тело ответа, чтобы сообщение об ошибке осталось читаемым.
func clipBody(payload []byte) string {
	text := strings.TrimSpace(string(payload))
	runes := []rune(text)
	if len(runes) > statusBodyLimit {
		return string(runes[:statusBodyLimit]) + "…"
	}
	return text
}

// httpJSON выполняет HTTP-запрос и разбирает JSON-ответ. Не-2xx отдаётся
// *statusError, чтобы вызывающий мог отличить протухшую сессию от отказа.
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
		return &statusError{Code: response.StatusCode, Body: clipBody(payload)}
	}
	return json.Unmarshal(payload, dst)
}
