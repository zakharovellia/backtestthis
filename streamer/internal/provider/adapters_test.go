package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
)

func finamSub(address, secret string) providers.Subscription {
	return providers.Subscription{
		ExternalSymbol: "SBER",
		ExternalMarket: "MISX",
		Route: providers.QuoteRoute{
			HistoryURL: address,
			Connection: &providers.Connection{Secrets: map[string]string{"token": secret}},
		},
	}
}

func TestBybitOpenReadPing(t *testing.T) {
	adapter := NewBybit(nil)
	sub := providers.Subscription{ExternalSymbol: "BTCUSDT"}
	session, err := adapter.Open(context.Background(), sub)
	if err != nil {
		t.Fatal(err)
	}
	if string(session.Subscribe) != `{"args":["kline.1.BTCUSDT"],"op":"subscribe"}` {
		t.Fatalf("кадр: %s", session.Subscribe)
	}
	if string(adapter.Ping()) != `{"op":"ping"}` {
		t.Fatalf("ping: %s", adapter.Ping())
	}

	frame := []byte(`{"topic":"kline.1.BTCUSDT","data":[{"start":1764763200000,"open":"50000","high":"50200","low":"49900","close":"50100","volume":"12.5","confirm":true}]}`)
	ticks, err := session.Codec.Read(frame, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 1 {
		t.Fatalf("тиков: %d", len(ticks))
	}
	bar := ticks[0].Bar
	if !bar.Datetime.Time().Equal(time.Date(2025, 12, 3, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("начало: %s", bar.Datetime.Time())
	}
	if bar.Close != 50100 || bar.Volume != 12.5 || !ticks[0].Closed {
		t.Fatalf("свеча: %+v", ticks[0])
	}
	if ticks, err := session.Codec.Read([]byte(`{"op":"pong"}`), time.Now()); err != nil || ticks != nil {
		t.Fatalf("служебный кадр: %+v, %v", ticks, err)
	}
}

func TestBybitReadRejectsRefusalAndZeroPrice(t *testing.T) {
	codec := bybitCodec{}
	if _, err := codec.Read([]byte(`{"success":false,"ret_msg":"Invalid topic"}`), time.Now()); err == nil || !strings.Contains(err.Error(), "Invalid topic") {
		t.Fatalf("отказ: %v", err)
	}
	dropped := []byte(`{"topic":"kline.1.BTCUSDT","data":[{"start":1764763200000,"open":null,"high":"1","low":"1","close":"0","volume":"1","confirm":false}]}`)
	ticks, err := codec.Read(dropped, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 0 {
		t.Fatalf("нулевая цена не должна давать свечу: %+v", ticks)
	}
	if _, err := codec.Read([]byte(`{"topic":"kline.1.BTCUSDT","data":[{"start":1764763200000,"open":"-1","high":"1","low":"1","close":"1","volume":"1"}]}`), time.Now()); err == nil {
		t.Fatal("отрицательная цена должна ронять разбор")
	}
}

func TestHyperliquidOpenAndRead(t *testing.T) {
	adapter := NewHyperliquid(nil)
	session, err := adapter.Open(context.Background(), providers.Subscription{ExternalSymbol: "BTC"})
	if err != nil {
		t.Fatal(err)
	}
	if string(session.Subscribe) != `{"method":"subscribe","subscription":{"coin":"BTC","interval":"1m","type":"candle"}}` {
		t.Fatalf("кадр: %s", session.Subscribe)
	}
	if adapter.Ping() != nil {
		t.Fatalf("ping: %s", adapter.Ping())
	}

	now := time.Now()
	openStart := now.Add(-2 * time.Minute).UnixMilli()
	openEnd := now.Add(-time.Minute).UnixMilli()
	frame := fmt.Sprintf(
		`{"channel":"candle","data":{"t":%d,"T":%d,"s":"BTC","o":"50000","h":"50200","l":"49900","c":"50100","v":"12.5"}}`,
		openStart, openEnd)
	ticks, err := session.Codec.Read([]byte(frame), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 1 || !ticks[0].Closed {
		t.Fatalf("тики: %+v", ticks)
	}
	bar := ticks[0].Bar
	if bar.Open != 50000 || bar.High != 50200 || bar.Low != 49900 || bar.Close != 50100 || bar.Volume != 12.5 {
		t.Fatalf("свеча: %+v", bar)
	}
	if !bar.Datetime.Time().Equal(time.UnixMilli(openStart).UTC()) {
		t.Fatalf("начало: %s", bar.Datetime.Time())
	}
}

func TestHyperliquidReadRejectsErrorChannel(t *testing.T) {
	codec := &hyperliquidCodec{}
	_, err := codec.Read([]byte(`{"channel":"error","data":"Invalid subscription"}`), time.Now())
	if err == nil || !strings.Contains(err.Error(), "Invalid subscription") {
		t.Fatalf("ошибка канала: %v", err)
	}
	if codec.has {
		t.Fatal("кадр ошибки не должен менять состояние переката")
	}
}

func TestHyperliquidRolloverEmitsClosedPreviousMinute(t *testing.T) {
	codec := &hyperliquidCodec{}
	now := time.Now()
	start := now.Truncate(time.Minute).UnixMilli()
	first := fmt.Sprintf(`{"channel":"candle","data":{"t":%d,"T":%d,"o":"1","h":"1","l":"1","c":"1","v":"1"}}`, start, start+60_000)
	ticks, err := codec.Read([]byte(first), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 1 || ticks[0].Closed {
		t.Fatalf("формирующаяся минута: %+v", ticks)
	}

	second := fmt.Sprintf(`{"channel":"candle","data":{"t":%d,"T":%d,"o":"2","h":"2","l":"2","c":"2","v":"2"}}`, start+60_000, start+120_000)
	ticks, err = codec.Read([]byte(second), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 2 {
		t.Fatalf("тиков: %+v", ticks)
	}
	if !ticks[0].Closed || ticks[0].Bar.Datetime.Time() != time.UnixMilli(start).UTC() {
		t.Fatalf("первая минута не закрыта: %+v", ticks[0])
	}
	if ticks[1].Closed || ticks[1].Bar.Datetime.Time() != time.UnixMilli(start+60_000).UTC() {
		t.Fatalf("вторая минута: %+v", ticks[1])
	}
}

func TestHyperliquidRolloverDoesNotDoubleClose(t *testing.T) {
	codec := &hyperliquidCodec{}
	now := time.Now()
	start := now.Add(-2 * time.Minute).Truncate(time.Minute).UnixMilli()
	first := fmt.Sprintf(`{"channel":"candle","data":{"t":%d,"T":%d,"o":"1","h":"1","l":"1","c":"1","v":"1"}}`, start, start+60_000)
	ticks, err := codec.Read([]byte(first), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 1 || !ticks[0].Closed {
		t.Fatalf("закрытая минута: %+v", ticks)
	}

	second := fmt.Sprintf(`{"channel":"candle","data":{"t":%d,"T":%d,"o":"2","h":"2","l":"2","c":"2","v":"2"}}`, start+60_000, start+120_000)
	ticks, err = codec.Read([]byte(second), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 1 {
		t.Fatalf("повторного закрытия быть не должно: %+v", ticks)
	}
	if ticks[0].Bar.Datetime.Time() != time.UnixMilli(start+60_000).UTC() {
		t.Fatalf("тик не той минуты: %+v", ticks[0])
	}
}

func TestFinamCodecParsesValueWrapper(t *testing.T) {
	codec := &finamCodec{finam: NewFinam(nil), base: "http://finam", secret: "s"}
	frame := `{"bars":[{"timestamp":"2026-12-03T10:17:00Z","open":{"value":"1"},"high":{"value":"2"},"low":{"value":"0.5"},"close":{"value":"1.5"},"volume":{"value":"10"},"is_closed":true,"is_data_snapshot":false}]}`
	ticks, err := codec.Read([]byte(frame), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 1 {
		t.Fatalf("тиков: %d", len(ticks))
	}
	bar := ticks[0].Bar
	if !bar.Datetime.Time().Equal(time.Date(2026, 12, 3, 10, 17, 0, 0, time.UTC)) {
		t.Fatalf("начало: %s", bar.Datetime.Time())
	}
	if bar.Open != 1 || bar.High != 2 || bar.Low != 0.5 || bar.Close != 1.5 || bar.Volume != 10 || !ticks[0].Closed {
		t.Fatalf("свеча: %+v", ticks[0])
	}

	snapshot := `{"bars":[{"timestamp":"2026-12-03T10:17:00Z","open":"1","high":"1","low":"1","close":"1","volume":"1","is_closed":true,"is_data_snapshot":true}]}`
	ticks, err = codec.Read([]byte(snapshot), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 1 || ticks[0].Closed {
		t.Fatalf("снапшот не должен быть закрыт: %+v", ticks)
	}
}

func TestFinamCodecInvalidatesSessionOnErrorFrame(t *testing.T) {
	adapter := NewFinam(nil)
	key := finamCacheKey("http://finam", "tok")
	adapter.sessions[key] = finamToken{jwt: "jwt-1", until: time.Now().Add(time.Hour)}
	codec := &finamCodec{finam: adapter, base: "http://finam", secret: "tok", jwt: "jwt-1"}

	if _, err := codec.Read([]byte(`{"code":3,"message":"instrument not found"}`), time.Now()); err == nil {
		t.Fatal("ожидалась ошибка инструмента")
	}
	if _, ok := adapter.sessions[key]; !ok {
		t.Fatal("ошибка инструмента не должна сбрасывать общий JWT")
	}

	_, err := codec.Read([]byte(`{"code":16,"message":"token expired"}`), time.Now())
	if err == nil || !strings.Contains(err.Error(), "token expired") {
		t.Fatalf("ошибка кадра: %v", err)
	}
	if _, ok := adapter.sessions[key]; ok {
		t.Fatal("кэш протухшего токена не сброшен")
	}

	adapter.sessions[key] = finamToken{jwt: "jwt-2", until: time.Now().Add(time.Hour)}
	_, _ = codec.Read([]byte(`{"code":16,"message":"token expired"}`), time.Now())
	if got := adapter.sessions[key].jwt; got != "jwt-2" {
		t.Fatalf("старый поток сбросил уже обновлённый токен: %q", got)
	}
}

func TestDecimalReadsAllShapes(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		price   float64
		priceOK bool
		volume  float64
	}{
		{name: "число", raw: `100.5`, price: 100.5, priceOK: true, volume: 100.5},
		{name: "строка", raw: `"100.5"`, price: 100.5, priceOK: true, volume: 100.5},
		{name: "обёртка строка", raw: `{"value":"100.5"}`, price: 100.5, priceOK: true, volume: 100.5},
		{name: "обёртка число", raw: `{"value":100.5}`, price: 100.5, priceOK: true, volume: 100.5},
		{name: "null", raw: `null`, priceOK: false, volume: 0},
		{name: "пустая строка", raw: `""`, priceOK: false, volume: 0},
		{name: "обёртка null", raw: `{"value":null}`, priceOK: false, volume: 0},
		{name: "обёртка пусто", raw: `{"value":""}`, priceOK: false, volume: 0},
		{name: "ноль", raw: `0`, priceOK: false, volume: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var holder struct {
				Value decimal `json:"value"`
			}
			if err := json.Unmarshal([]byte(`{"value":`+test.raw+`}`), &holder); err != nil {
				t.Fatalf("разбор %s: %v", test.raw, err)
			}
			price, ok := holder.Value.price()
			if ok != test.priceOK || price != test.price {
				t.Fatalf("price(%s) = %v, %v", test.raw, price, ok)
			}
			if volume := holder.Value.volume(); volume != test.volume {
				t.Fatalf("volume(%s) = %v", test.raw, volume)
			}
		})
	}
}

func TestDecimalRejectsBadNumbers(t *testing.T) {
	for _, raw := range []string{`"NaN"`, `"Inf"`, `"abc"`, `-5`, `"-5"`, `{"value":"NaN"}`, `1e999`} {
		t.Run(raw, func(t *testing.T) {
			var holder struct {
				Value decimal `json:"value"`
			}
			if err := json.Unmarshal([]byte(`{"value":`+raw+`}`), &holder); err == nil {
				t.Fatalf("ожидалась ошибка для %s", raw)
			}
		})
	}
}

func TestFinamSharesOneSessionAcrossSymbols(t *testing.T) {
	var posts int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			atomic.AddInt32(&posts, 1)
			_, _ = fmt.Fprint(w, `{"token":"jwt-1"}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/bars"):
			if r.Header.Get("Authorization") != "Bearer jwt-1" {
				t.Errorf("авторизация: %s", r.Header.Get("Authorization"))
			}
			_, _ = fmt.Fprint(w, `{"bars":[]}`)
		default:
			t.Errorf("запрос: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	adapter := NewFinam(server.Client())
	sub := finamSub(server.URL, "tok-123")
	from := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	to := from.Add(3 * time.Minute)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := adapter.Open(context.Background(), sub); err != nil {
				t.Errorf("Open: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := adapter.History(context.Background(), sub, from, to); err != nil {
				t.Errorf("History: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&posts); got != 1 {
		t.Fatalf("сессий открыто: %d", got)
	}
}

func TestFinamOpenRejectsMissingCredentials(t *testing.T) {
	if _, err := NewFinam(nil).Open(context.Background(), providers.Subscription{}); err == nil {
		t.Fatal("ожидалась ошибка про подключение")
	}
	sub := providers.Subscription{Route: providers.QuoteRoute{
		HistoryURL: "http://example.invalid",
		Connection: &providers.Connection{Secrets: map[string]string{}},
	}}
	if _, err := NewFinam(nil).Open(context.Background(), sub); err == nil {
		t.Fatal("ожидалась ошибка про токен")
	}
}

func TestFinamOpenScrubsSecret(t *testing.T) {
	const secret = "conn-secret-xyz"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprintf(w, "refused body %s", body)
	}))
	defer server.Close()

	_, err := NewFinam(server.Client()).Open(context.Background(), finamSub(server.URL, secret))
	if err == nil {
		t.Fatal("ожидалась ошибка сессии")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("секрет утёк: %v", err)
	}
}

func TestFinamOpenCancelsWhileMintBlocks(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		_, _ = fmt.Fprint(w, `{"token":"jwt-slow"}`)
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	adapter := NewFinam(server.Client())
	sub := finamSub(server.URL, "tok")
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		_, _ = adapter.Open(context.Background(), sub)
	}()
	<-entered

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	if _, err := adapter.Open(ctx, sub); err == nil {
		t.Fatal("ожидалась отмена контекста")
	}
	if elapsed := time.Since(started); elapsed > 100*time.Millisecond {
		t.Fatalf("отменённый Open ждал чужой HTTP-запрос %s", elapsed)
	}
}

func TestHyperliquidGraceAndClockCorrection(t *testing.T) {
	codec := &hyperliquidCodec{}
	base := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	start := base.UnixMilli()
	end := start + 59_999

	frameEarly := fmt.Sprintf(`{"channel":"candle","data":{"t":%d,"T":%d,"o":"10","h":"11","l":"9","c":"10","v":"1"}}`, start, end)
	ticks, err := codec.Read([]byte(frameEarly), base.Add(60*time.Second+500*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 1 || ticks[0].Closed {
		t.Fatalf("спешащие на 0.5с часы не должны закрывать свечу раньше допуска: %+v", ticks)
	}

	ticks, err = codec.Read([]byte(frameEarly), base.Add(63*time.Second))
	if err != nil || len(ticks) != 1 || !ticks[0].Closed {
		t.Fatalf("после допуска свеча должна закрыться: %+v, %v", ticks, err)
	}

	frameUpdated := fmt.Sprintf(`{"channel":"candle","data":{"t":%d,"T":%d,"o":"10","h":"15","l":"9","c":"14","v":"2"}}`, start, end)
	ticks, err = codec.Read([]byte(frameUpdated), base.Add(59*time.Second))
	if err != nil || len(ticks) != 1 || ticks[0].Closed {
		t.Fatalf("после коррекции часов свеча снова открыта: %+v, %v", ticks, err)
	}

	next := fmt.Sprintf(`{"channel":"candle","data":{"t":%d,"T":%d,"o":"14","h":"14","l":"14","c":"14","v":"1"}}`, start+60_000, start+119_999)
	ticks, err = codec.Read([]byte(next), base.Add(61*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 2 || !ticks[0].Closed || ticks[0].Bar.Close != 14 {
		t.Fatalf("обновлённая финальная цена не дослана при перекате: %+v", ticks)
	}
}
