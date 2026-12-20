package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zakharovellia/backtestthis/streamer/internal/model"
	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
)

// finamSessionTTL ограничивает переиспользование одного JWT. API не публикует
// срок жизни токена, а 401 переоткрывает сессию, так что TTL лишь не даёт
// длинному прогону открывать сессию на каждый вызов.
const finamSessionTTL = 10 * time.Minute

// Finam — поток минутных свечей WS /ws и история /v1/instruments/{symbol}/bars;
// служебное подключение открывает JWT-сессию POST /v1/sessions по секрету token.
// Один токен делится между всеми символами соединения.
type Finam struct {
	client *http.Client
	now    func() time.Time

	mu       sync.Mutex
	sessions map[string]finamToken
}

type finamToken struct {
	jwt   string
	until time.Time
}

// NewFinam собирает адаптер; nil-клиент заменяется штатным.
func NewFinam(client *http.Client) *Finam {
	if client == nil {
		client = NewHTTPClient()
	}
	return &Finam{
		client:   client,
		now:      time.Now,
		sessions: map[string]finamToken{},
	}
}

// Open открывает (или берёт из кэша) JWT-сессию и готовит кадр подписки.
func (f *Finam) Open(ctx context.Context, sub providers.Subscription) (Session, error) {
	base, secret, err := finamCredentials(sub)
	if err != nil {
		return Session{}, err
	}
	jwt, err := f.session(ctx, base, secret)
	if err != nil {
		return Session{}, scrub(err, secret, jwt)
	}
	return Session{
		Subscribe: finamSubscribe(sub, jwt),
		Codec:     &finamCodec{finam: f, base: base, secret: secret},
	}, nil
}

// Ping — Finam не требует прикладного keep-alive.
func (*Finam) Ping() []byte { return nil }

// finamCredentials достаёт адрес REST и секрет token служебного подключения.
func finamCredentials(sub providers.Subscription) (base, secret string, err error) {
	connection := sub.Route.Connection
	if connection == nil {
		return "", "", errors.New("finam: нет служебного подключения")
	}
	secret = connection.Secrets["token"]
	if secret == "" {
		return "", "", errors.New("finam: нет секрета token")
	}
	base = strings.TrimRight(sub.Route.HistoryURL, "/")
	if base == "" {
		return "", "", errors.New("finam: нет адреса REST для сессии")
	}
	return base, secret, nil
}

// finamCacheKey — ключ кэша сессии: адрес REST и секрет подключения.
func finamCacheKey(base, secret string) string { return base + "\x00" + secret }

// session возвращает закэшированный JWT или открывает новый. Мьютекс
// удерживается и на время открытия, поэтому параллельные символы делят один
// токен вместо гонки за сессией.
func (f *Finam) session(ctx context.Context, base, secret string) (string, error) {
	key := finamCacheKey(base, secret)
	f.mu.Lock()
	defer f.mu.Unlock()
	if cached, ok := f.sessions[key]; ok && f.now().Before(cached.until) {
		return cached.jwt, nil
	}
	jwt, err := f.mintSession(ctx, base, secret)
	if err != nil {
		return "", err
	}
	f.sessions[key] = finamToken{jwt: jwt, until: f.now().Add(finamSessionTTL)}
	return jwt, nil
}

// mintSession открывает JWT-сессию по секрету служебного подключения.
func (f *Finam) mintSession(ctx context.Context, base, secret string) (string, error) {
	var parsed struct {
		Token string `json:"token"`
	}
	payload := marshalNoEscape(map[string]string{"secret": secret})
	if err := httpJSON(ctx, f.client, http.MethodPost, base+"/v1/sessions", payload, nil, &parsed); err != nil {
		return "", fmt.Errorf("finam: сессия: %w", scrub(err, secret))
	}
	if parsed.Token == "" {
		return "", errors.New("finam: пустой токен сессии")
	}
	return parsed.Token, nil
}

// forget роняет закэшированный JWT после отказа API или кадра ошибки.
func (f *Finam) forget(base, secret string) {
	f.mu.Lock()
	delete(f.sessions, finamCacheKey(base, secret))
	f.mu.Unlock()
}

// finamSubscribe подписывается на минутки инструмента; токен сессии едет в кадре.
func finamSubscribe(sub providers.Subscription, jwt string) []byte {
	return marshalNoEscape(map[string]any{
		"action": "subscribe",
		"params": map[string]any{
			"symbol":    finamSymbol(sub),
			"timeframe": "TIME_FRAME_M1",
			"token":     jwt,
		},
	})
}

// finamSymbol — внешнее имя Finam: тикер и MIC-площадка через собаку.
func finamSymbol(sub providers.Subscription) string {
	if sub.ExternalMarket == "" {
		return sub.ExternalSymbol
	}
	return sub.ExternalSymbol + "@" + sub.ExternalMarket
}

type finamFrame struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Error   json.RawMessage `json:"error"`
	Bars    []finamBar      `json:"bars"`
}

type finamBar struct {
	Timestamp      string  `json:"timestamp"`
	Open           decimal `json:"open"`
	High           decimal `json:"high"`
	Low            decimal `json:"low"`
	Close          decimal `json:"close"`
	Volume         decimal `json:"volume"`
	IsClosed       bool    `json:"is_closed"`
	IsDataSnapshot bool    `json:"is_data_snapshot"`
}

func (bar finamBar) value() (model.Bar, bool) {
	stamp, err := time.Parse(time.RFC3339, bar.Timestamp)
	if err != nil {
		return model.Bar{}, false
	}
	open, ok := bar.Open.price()
	if !ok {
		return model.Bar{}, false
	}
	high, ok := bar.High.price()
	if !ok {
		return model.Bar{}, false
	}
	low, ok := bar.Low.price()
	if !ok {
		return model.Bar{}, false
	}
	closePrice, ok := bar.Close.price()
	if !ok {
		return model.Bar{}, false
	}
	return model.Bar{
		Datetime: model.NewStamp(model.MinuteStart(stamp)),
		Open:     open,
		High:     high,
		Low:      low,
		Close:    closePrice,
		Volume:   bar.Volume.volume(),
	}, true
}

// finamCodec разбирает кадры; на кадре ошибки роняет кэш токена, чтобы поток
// переподключился и выписал свежий JWT.
type finamCodec struct {
	finam  *Finam
	base   string
	secret string
}

func (c *finamCodec) Read(frame []byte, _ time.Time) ([]model.Tick, error) {
	var parsed finamFrame
	if err := json.Unmarshal(frame, &parsed); err != nil {
		return nil, fmt.Errorf("finam: кадр: %w", err)
	}
	if message := finamRefusal(parsed); message != "" {
		c.finam.forget(c.base, c.secret)
		return nil, fmt.Errorf("finam: %s", message)
	}
	ticks := make([]model.Tick, 0, len(parsed.Bars))
	for _, bar := range parsed.Bars {
		value, ok := bar.value()
		if !ok {
			continue
		}
		ticks = append(ticks, model.Tick{
			Bar:    value,
			Closed: bar.IsClosed && !bar.IsDataSnapshot,
		})
	}
	return ticks, nil
}

// finamRefusal возвращает текст отказа кадра без bars, иначе пустую строку.
func finamRefusal(parsed finamFrame) string {
	if len(parsed.Bars) > 0 {
		return ""
	}
	switch {
	case parsed.Code != 0:
		if message := strings.TrimSpace(parsed.Message); message != "" {
			return message
		}
		return fmt.Sprintf("код %d", parsed.Code)
	case strings.TrimSpace(parsed.Message) != "":
		return strings.TrimSpace(parsed.Message)
	case len(parsed.Error) > 0 && string(parsed.Error) != "null":
		return "сервер вернул ошибку"
	}
	return ""
}

// History читает минутки за диапазон [from, to); протухшая сессия
// переоткрывается один раз, а снапшот формирующейся минуты не сохраняется.
func (f *Finam) History(ctx context.Context, sub providers.Subscription, from, to time.Time) ([]model.Bar, error) {
	base, secret, err := finamCredentials(sub)
	if err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Set("timeframe", "TIME_FRAME_M1")
	query.Set("interval.start_time", from.UTC().Format("2006-01-02T15:04:05Z"))
	query.Set("interval.end_time", to.UTC().Format("2006-01-02T15:04:05Z"))
	address := fmt.Sprintf("%s/v1/instruments/%s/bars?%s",
		base, url.PathEscape(finamSymbol(sub)), query.Encode())

	jwt, err := f.session(ctx, base, secret)
	if err != nil {
		return nil, scrub(err, secret, jwt)
	}
	firstJWT := jwt
	response, err := f.getBars(ctx, address, jwt)
	if unauthorized(err) {
		f.forget(base, secret)
		jwt, err = f.session(ctx, base, secret)
		if err == nil {
			response, err = f.getBars(ctx, address, jwt)
		}
	}
	if err != nil {
		return nil, scrub(fmt.Errorf("finam: история: %w", err), secret, firstJWT, jwt)
	}
	bars := make([]model.Bar, 0, len(response.Bars))
	for _, bar := range response.Bars {
		if bar.IsDataSnapshot {
			continue
		}
		value, ok := bar.value()
		if !ok {
			continue
		}
		bars = append(bars, value)
	}
	return filterAndSortBars(bars, from, to), nil
}

func (f *Finam) getBars(ctx context.Context, address, jwt string) (finamFrame, error) {
	var response finamFrame
	headers := map[string]string{"Authorization": "Bearer " + jwt}
	err := httpJSON(ctx, f.client, http.MethodGet, address, nil, headers, &response)
	return response, err
}

// unauthorized сообщает, что ответ — 401 API.
func unauthorized(err error) bool {
	var status *statusError
	return errors.As(err, &status) && status.Code == http.StatusUnauthorized
}

// scrub вычищает секреты из текста ошибки, сохраняя исходную цепочку для
// errors.Is и errors.As: ошибки попадают в логи, и отражённый секрет не должен
// утечь туда.
func scrub(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	changed := false
	for _, secret := range secrets {
		if secret != "" && strings.Contains(text, secret) {
			text = strings.ReplaceAll(text, secret, "[redacted]")
			changed = true
		}
	}
	if !changed {
		return err
	}
	return &scrubbedError{err: err, text: text}
}

// scrubbedError — вычищенная ошибка, сохраняющая исходную для errors.Is/As.
type scrubbedError struct {
	err  error
	text string
}

func (e *scrubbedError) Error() string { return e.text }
func (e *scrubbedError) Unwrap() error { return e.err }
