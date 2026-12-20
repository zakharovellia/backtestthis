package market_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
)

func withCookie(token string) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token}) }
}

func withBearer(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

func assertStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status %d, want %d (body: %s)", rec.Code, want, rec.Body.String())
	}
}

func assertDetail(t *testing.T, body, want string) {
	t.Helper()
	if !strings.Contains(body, want) {
		t.Errorf("body %q misses detail %q", body, want)
	}
}

// parsedQuote mirrors the quote object the dashboard parses.
type parsedQuote struct {
	Datetime string  `json:"datetime"`
	Open     float64 `json:"open"`
	High     float64 `json:"high"`
	Low      float64 `json:"low"`
	Close    float64 `json:"close"`
	Volume   float64 `json:"volume"`
}

func parseJSON(t *testing.T, body string) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, body)
	}
	return payload
}

func TestGetSymbolsCatalog(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	hot := newFakeHot()
	hot.turnover = map[string]float64{"MOEX:SBER": 12345.5, "MOEX:GAZP": 0, "CRYPTO:BTCUSDT": 999}
	handler := newMarketServer(store, hot)

	rec := doRequest(t, handler, "/api/GetSymbols", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), "strategy_id") {
		t.Errorf("strategy_id leaked: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "OLD") {
		t.Errorf("inactive symbol leaked: %s", rec.Body.String())
	}
	var view struct {
		Symbols []struct {
			Exchange   string   `json:"exchange"`
			Symbol     string   `json:"symbol"`
			Type       *string  `json:"type"`
			Country    *string  `json:"country"`
			IsActive   bool     `json:"is_active"`
			Turnover7d *float64 `json:"turnover_7d"`
		} `json:"symbols"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Symbols) != 4 {
		t.Fatalf("%d symbols, want 4: %s", len(view.Symbols), rec.Body.String())
	}
	ordered := ""
	for _, symbol := range view.Symbols {
		ordered += symbol.Exchange + ":" + symbol.Symbol + " "
	}
	if ordered != "CRYPTO:BTCUSDT MOEX:GAZP MOEX:SBER SPB:SBER " {
		t.Errorf("catalog order %q", ordered)
	}
	if view.Symbols[1].Turnover7d != nil {
		t.Errorf("zero turnover must be null, got %v", *view.Symbols[1].Turnover7d)
	}
	if view.Symbols[2].Turnover7d == nil || *view.Symbols[2].Turnover7d != 12345.5 {
		t.Errorf("SBER turnover %v", view.Symbols[2].Turnover7d)
	}
	if !view.Symbols[2].IsActive || view.Symbols[0].Type != nil {
		t.Errorf("DTO fields wrong: %+v", view.Symbols[2])
	}

	rec = doRequest(t, handler, "/api/GetSymbols?include_inactive=1", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "OLD") {
		t.Errorf("include_inactive=1 dropped OLD: %s", rec.Body.String())
	}
	rec = doRequest(t, handler, "/api/GetSymbols?include_inactive=0", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	rec = doRequest(t, handler, "/api/GetSymbols?include_inactive=yes", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
}

func TestGetSymbolsTurnoverDegrades(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	hot := newFakeHot()
	hot.fail = true
	handler := newMarketServer(store, hot)

	rec := doRequest(t, handler, "/api/GetSymbols", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), "12345.5") {
		t.Errorf("failed Redis leaked turnover: %s", rec.Body.String())
	}
}

// TestGetSymbolsTurnoverFallsBackToStoredCandles pins the data supply of the
// dashboard's instrument picker: the Redis snapshot is the fast path, and an
// empty snapshot must not leave every instrument without turnover, or the
// picker silently falls back to an alphabetical list.
func TestGetSymbolsTurnoverFallsBackToStoredCandles(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	store.turnover = map[string]float64{"MOEX:SBER": 4200.5, "CRYPTO:BTCUSDT": 900}
	hot := newFakeHot()
	handler := newMarketServer(store, hot)

	rec := doRequest(t, handler, "/api/GetSymbols", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	assertDetail(t, rec.Body.String(), `"turnover_7d":4200.5`)
	assertDetail(t, rec.Body.String(), `"turnover_7d":900`)
}

// TestGetSymbolsPrefersTheRedisSnapshot keeps the fast path authoritative: a
// populated snapshot wins over the stored-candle aggregate.
func TestGetSymbolsPrefersTheRedisSnapshot(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	store.turnover = map[string]float64{"MOEX:SBER": 4200.5}
	hot := newFakeHot()
	hot.turnover = map[string]float64{"MOEX:SBER": 12345.5}
	handler := newMarketServer(store, hot)

	rec := doRequest(t, handler, "/api/GetSymbols", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	assertDetail(t, rec.Body.String(), `"turnover_7d":12345.5`)
	if strings.Contains(rec.Body.String(), "4200.5") {
		t.Errorf("stored-candle aggregate overrode the snapshot: %s", rec.Body.String())
	}
}

func TestMarketAccess(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	handler := newMarketServer(store, newFakeHot())

	rec := doRequest(t, handler, "/api/GetSymbols")
	assertStatus(t, rec, http.StatusUnauthorized)
	if !strings.Contains(strings.ToLower(rec.Header().Get("WWW-Authenticate")), "bearer") {
		t.Errorf("WWW-Authenticate missing: %q", rec.Header().Get("WWW-Authenticate"))
	}
	rec = doRequest(t, handler, "/api/GetSymbols", withBearer(emptyScopeBearerToken))
	assertStatus(t, rec, http.StatusForbidden)
	rec = doRequest(t, handler, "/api/GetSymbols", withBearer(scopedBearerToken))
	assertStatus(t, rec, http.StatusOK)
	rec = doRequest(t, handler, "/api/FetchQuotes?symbol=GAZP&exchange=MOEX&date_from=2026-12-04T07:00:00Z&date_to=2026-12-04T08:00:00Z", withBearer(scopedBearerToken))
	assertStatus(t, rec, http.StatusOK)
}

func TestGetTradingHours(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	handler := newMarketServer(store, newFakeHot())

	rec := doRequest(t, handler, "/api/GetTradingHours?symbol=GAZP&date=2026-12-04", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	payload := parseJSON(t, rec.Body.String())
	if payload["trading_start_utc"] != "2026-12-04T07:00:00Z" || payload["trading_end_utc"] != "2026-12-04T15:40:00Z" {
		t.Errorf("Friday hours %v/%v", payload["trading_start_utc"], payload["trading_end_utc"])
	}
	if payload["exchange"] != "MOEX" || payload["exchange_timezone"] != "MSK" ||
		payload["symbol"] != "GAZP" || payload["sessions_count"] != float64(1) ||
		payload["is_trading_day"] != true || payload["is_holiday"] != false {
		t.Errorf("hours DTO %v", payload)
	}

	// Ambiguity names both exchanges; the exchange picks one.
	rec = doRequest(t, handler, "/api/GetTradingHours?symbol=SBER", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertDetail(t, rec.Body.String(), "MOEX")
	assertDetail(t, rec.Body.String(), "SPB")
	rec = doRequest(t, handler, "/api/GetTradingHours?symbol=SBER&exchange=SPB&date=2026-12-08", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	payload = parseJSON(t, rec.Body.String())
	if payload["trading_start_utc"] != "2026-12-07T19:00:00Z" || payload["trading_end_utc"] != "2026-12-07T23:00:00Z" {
		t.Errorf("SPB crossing hours %v/%v", payload["trading_start_utc"], payload["trading_end_utc"])
	}

	rec = doRequest(t, handler, "/api/GetTradingHours?symbol=NOPE", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusNotFound)
	assertDetail(t, rec.Body.String(), "Символ не найден")
	rec = doRequest(t, handler, "/api/GetTradingHours", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	rec = doRequest(t, handler, "/api/GetTradingHours?symbol=GAZP&date=2026-13-40", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
}

func TestGetTradingHoursDefaultDateUsesExchangeTimezone(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	handler := newMarketServer(store, newFakeHot())

	// The clock reads Monday 22:00 UTC, which is Tuesday in Moscow, so the
	// default date must be 2026-12-08 and carry the crossing window.
	rec := doRequest(t, handler, "/api/GetTradingHours?symbol=SBER&exchange=SPB", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	payload := parseJSON(t, rec.Body.String())
	if payload["sessions_count"] != float64(1) || payload["trading_start_utc"] != "2026-12-07T19:00:00Z" {
		t.Errorf("default date evaluated outside the exchange: %v", payload)
	}
}

func TestGetTradingHoursBatch(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	handler := newMarketServer(store, newFakeHot())

	rec := doRequest(t, handler, "/api/GetTradingHoursBatch?symbol=SBER&exchange=MOEX&date_from=2026-12-04&date_to=2026-12-06", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	payload := parseJSON(t, rec.Body.String())
	hours, ok := payload["hours"].(map[string]any)
	if !ok {
		t.Fatalf("hours not a map: %s", rec.Body.String())
	}
	if len(hours) != 3 {
		t.Fatalf("%d date keys, want 3: %v", len(hours), hours)
	}
	for _, date := range []string{"2026-12-04", "2026-12-05", "2026-12-06"} {
		if _, ok := hours[date]; !ok {
			t.Errorf("missing key %s", date)
		}
	}
	saturday := hours["2026-12-05"].(map[string]any)
	if saturday["trading_start_utc"] != "2026-12-05T07:00:00Z" || saturday["trading_end_utc"] != "2026-12-05T11:00:00Z" {
		t.Errorf("special Saturday %v", saturday)
	}
	if _, hasSymbol := saturday["symbol"]; hasSymbol {
		t.Errorf("batch entry carries symbol: %v", saturday)
	}

	rec = doRequest(t, handler, "/api/GetTradingHoursBatch?symbol=SBER&exchange=MOEX&date_from=2025-01-01&date_to=2026-12-02", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertDetail(t, rec.Body.String(), "366")
	rec = doRequest(t, handler, "/api/GetTradingHoursBatch?symbol=SBER&exchange=MOEX&date_from=2026-12-04", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	rec = doRequest(t, handler, "/api/GetTradingHoursBatch?symbol=SBER&exchange=MOEX&date_from=2026-12-06&date_to=2026-12-04", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	rec = doRequest(t, handler, "/api/GetTradingHoursBatch?symbol=SBER&exchange=MOEX&date_from=wat&date_to=2026-12-04", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
}

func quotesOf(t *testing.T, body string) []parsedQuote {
	t.Helper()
	var view struct {
		Quotes []parsedQuote `json:"quotes"`
	}
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatalf("quotes body: %v (%s)", err, body)
	}
	return view.Quotes
}

func TestFetchQuotesMergesHotLayer(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	hot := newFakeHot()
	// A conflict the stored row must win, the closed hot tail, and a
	// forming snapshot that FetchQuotes must ignore.
	hot.bars["SBER"] = []marketBar{
		{Datetime: time.Date(2026, 12, 4, 7, 5, 0, 0, time.UTC), Open: 50, High: 60, Low: 40, Close: 999, Volume: 1},
		{Datetime: time.Date(2026, 12, 4, 7, 10, 0, 0, time.UTC), Open: 10, High: 11, Low: 9, Close: 10.5, Volume: 3},
		{Datetime: time.Date(2026, 12, 4, 7, 11, 0, 0, time.UTC), Open: 10.5, High: 12, Low: 10, Close: 11.5, Volume: 4},
	}
	hot.snapshots["SBER"] = &marketSnapshot{Bar: marketBar{
		Datetime: time.Date(2026, 12, 4, 7, 12, 0, 0, time.UTC),
		Open:     11.5, High: 12, Low: 11, Close: 11.8, Volume: 1,
	}, Closed: false}
	handler := newMarketServer(store, hot)

	rec := doRequest(t, handler,
		"/api/FetchQuotes?symbol=SBER&exchange=MOEX&date_from=2026-12-04T06:00:00Z&date_to=2026-12-04T08:00:00Z",
		withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	quotes := quotesOf(t, rec.Body.String())
	if len(quotes) != 12 {
		t.Fatalf("%d quotes, want 12: %s", len(quotes), rec.Body.String())
	}
	if quotes[0].Datetime != "2026-12-04T07:00:00Z" || quotes[11].Datetime != "2026-12-04T07:11:00Z" {
		t.Errorf("hot tail or order broken: first %s last %s", quotes[0].Datetime, quotes[11].Datetime)
	}
	if quotes[5].Close != 5 {
		t.Errorf("stored row lost the 07:05 conflict: %+v", quotes[5])
	}
	for i := 1; i < len(quotes); i++ {
		if quotes[i-1].Datetime >= quotes[i].Datetime {
			t.Errorf("quotes not ascending at %d", i)
		}
	}

	// A closed snapshot is a legitimate part of the hot tail.
	hot.snapshots["SBER"].Closed = true
	rec = doRequest(t, handler,
		"/api/FetchQuotes?symbol=SBER&exchange=MOEX&date_from=2026-12-04T06:00:00Z&date_to=2026-12-04T08:00:00Z",
		withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	quotes = quotesOf(t, rec.Body.String())
	if len(quotes) != 13 || quotes[12].Datetime != "2026-12-04T07:12:00Z" {
		t.Fatalf("closed snapshot missing: %d quotes, last %s", len(quotes), quotes[len(quotes)-1].Datetime)
	}
	if quotes[12].Close != 11.8 {
		t.Errorf("snapshot body wrong: %+v", quotes[12])
	}
}

func TestFetchQuotesDerivedIntervals(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	handler := newMarketServer(store, newFakeHot())

	rec := doRequest(t, handler,
		"/api/FetchQuotes?symbol=SBER&exchange=MOEX&date_from=2026-12-04T07:00:00Z&date_to=2026-12-04T08:00:00Z&interval=5min",
		withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	quotes := quotesOf(t, rec.Body.String())
	if len(quotes) != 2 {
		t.Fatalf("%d 5min buckets, want 2: %s", len(quotes), rec.Body.String())
	}
	if quotes[0].Datetime != "2026-12-04T07:00:00Z" || quotes[0].Open != 0 ||
		quotes[0].High != 4.5 || quotes[0].Low != -0.5 || quotes[0].Close != 4 || quotes[0].Volume != 15 {
		t.Errorf("first 5min bucket %+v", quotes[0])
	}
	if quotes[1].Datetime != "2026-12-04T07:05:00Z" || quotes[1].Close != 9 || quotes[1].Volume != 40 {
		t.Errorf("second 5min bucket %+v", quotes[1])
	}

	rec = doRequest(t, handler,
		"/api/FetchQuotes?symbol=SBER&exchange=MOEX&date_from=2026-12-01T00:00:00Z&date_to=2026-12-31T00:00:00Z&interval=1D",
		withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	quotes = quotesOf(t, rec.Body.String())
	if len(quotes) != 2 || quotes[1].Volume != 120 || quotes[1].Datetime != "2026-12-04T00:00:00Z" {
		t.Errorf("daily quotes %+v", quotes)
	}
}

func TestFetchQuotesValidation(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	handler := newMarketServer(store, newFakeHot())
	base := "/api/FetchQuotes?symbol=SBER&exchange=MOEX"
	ambiguous := "/api/FetchQuotes?symbol=SBER"

	cases := []struct {
		name   string
		query  string
		status int
		detail string
	}{
		{"bad interval", base + "&date_from=2026-12-04T07:00:00Z&date_to=2026-12-04T08:00:00Z&interval=7min", 422, "Неизвестный интервал: 7min"},
		{"over the bar limit", base + "&date_from=2026-12-01T00:00:00Z&date_to=2026-12-12T00:00:00Z", 422, "Слишком большой диапазон: больше 10 000 баров"},
		{"reversed range", base + "&date_from=2026-12-04T08:00:00Z&date_to=2026-12-04T07:00:00Z", 422, "date_from больше date_to"},
		{"missing bounds", base, 422, "date_from"},
		{"bad timestamp", base + "&date_from=yesterday&date_to=2026-12-04T08:00:00Z", 422, "Некорректный формат даты"},
		{"missing symbol", "/api/FetchQuotes?date_from=2026-12-04T07:00:00Z&date_to=2026-12-04T08:00:00Z", 422, "Не указан символ"},
		{"unknown symbol", "/api/FetchQuotes?symbol=NOPE&exchange=MOEX&date_from=2026-12-04T07:00:00Z&date_to=2026-12-04T08:00:00Z", 404, "Символ не найден"},
	}
	for _, tc := range cases {
		rec := doRequest(t, handler, tc.query, withCookie(researcherCookieToken))
		if rec.Code != tc.status {
			t.Errorf("%s: status %d, want %d (%s)", tc.name, rec.Code, tc.status, rec.Body.String())
			continue
		}
		assertDetail(t, rec.Body.String(), tc.detail)
	}

	// Ambiguity through FetchQuotes, resolved by the exchange.
	rec := doRequest(t, handler, ambiguous+"&date_from=2026-12-04T07:00:00Z&date_to=2026-12-04T08:00:00Z", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertDetail(t, rec.Body.String(), "SPB")
	rec = doRequest(t, handler, ambiguous+"&date_from=2026-12-04T07:00:00Z&date_to=2026-12-04T08:00:00Z&exchange=SPB", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
}

func TestFetchQuotesEmptyAndDegrades(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	hot := newFakeHot()
	handler := newMarketServer(store, hot)

	// A symbol without history answers an empty array, never null.
	rec := doRequest(t, handler,
		"/api/FetchQuotes?symbol=BTCUSDT&exchange=CRYPTO&date_from=2026-12-04T00:00:00Z&date_to=2026-12-04T01:00:00Z",
		withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"quotes":[]`) {
		t.Errorf("empty quotes not []: %s", rec.Body.String())
	}

	// With Redis down the stored history still answers.
	hot.fail = true
	rec = doRequest(t, handler,
		"/api/FetchQuotes?symbol=SBER&exchange=MOEX&date_from=2026-12-04T06:00:00Z&date_to=2026-12-04T08:00:00Z",
		withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if quotes := quotesOf(t, rec.Body.String()); len(quotes) != 10 {
		t.Fatalf("%d stored quotes with Redis down, want 10", len(quotes))
	}
}

func TestGetLastQuote(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	hot := newFakeHot()
	// The streamer's live:bars window holds the same closed minute its
	// newest member reports, so both reads agree.
	hot.bars["SBER"] = []marketBar{{Datetime: time.Date(2026, 12, 4, 7, 11, 0, 0, time.UTC), Open: 10.5, High: 12, Low: 10, Close: 11.5, Volume: 4}}
	hot.last["SBER"] = hot.bars["SBER"][0]
	handler := newMarketServer(store, hot)

	rec := doRequest(t, handler, "/api/GetLastQuote?symbol=SBER&exchange=MOEX", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	payload := parseJSON(t, rec.Body.String())
	quote := payload["quote"].(map[string]any)
	if payload["symbol"] != "SBER" || payload["interval"] != "1min" || payload["forming"] != false {
		t.Errorf("last quote DTO %v", payload)
	}
	if quote["datetime"] != "2026-12-04T07:11:00Z" || quote["close"] != 11.5 {
		t.Errorf("hot tail quote %v", quote)
	}
	if _, hasExchange := payload["exchange"]; hasExchange {
		t.Errorf("last quote response carries exchange: %v", payload)
	}

	// The forming snapshot wins only when asked for and newer.
	hot.snapshots["SBER"] = &marketSnapshot{
		Bar:    marketBar{Datetime: time.Date(2026, 12, 4, 7, 12, 0, 0, time.UTC), Open: 11.5, High: 12, Low: 11, Close: 11.8, Volume: 1},
		Closed: false,
	}
	rec = doRequest(t, handler, "/api/GetLastQuote?symbol=SBER&exchange=MOEX&include_forming=true", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	payload = parseJSON(t, rec.Body.String())
	if payload["forming"] != true || payload["quote"].(map[string]any)["datetime"] != "2026-12-04T07:12:00Z" {
		t.Errorf("forming quote %v", payload)
	}

	// A closed snapshot marks forming false.
	hot.snapshots["SBER"].Closed = true
	rec = doRequest(t, handler, "/api/GetLastQuote?symbol=SBER&exchange=MOEX&include_forming=true", withCookie(researcherCookieToken))
	payload = parseJSON(t, rec.Body.String())
	if payload["forming"] != false {
		t.Errorf("closed snapshot must not be forming: %v", payload)
	}

	// An older snapshot never displaces the newest bar.
	hot.snapshots["SBER"] = &marketSnapshot{
		Bar:    marketBar{Datetime: time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC), Open: 0, High: 1, Low: -1, Close: 0, Volume: 1},
		Closed: false,
	}
	rec = doRequest(t, handler, "/api/GetLastQuote?symbol=SBER&exchange=MOEX&include_forming=true", withCookie(researcherCookieToken))
	payload = parseJSON(t, rec.Body.String())
	if payload["forming"] != false || payload["quote"].(map[string]any)["datetime"] != "2026-12-04T07:11:00Z" {
		t.Errorf("stale snapshot displaced the quote: %v", payload)
	}

	// Forming bars stop at inactive symbols.
	hot.snapshots["OLD"] = &marketSnapshot{
		Bar:    marketBar{Datetime: time.Date(2026, 12, 4, 7, 12, 0, 0, time.UTC), Open: 1, High: 2, Low: 0, Close: 1, Volume: 1},
		Closed: false,
	}
	rec = doRequest(t, handler, "/api/GetLastQuote?symbol=OLD&exchange=MOEX&include_forming=true", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	payload = parseJSON(t, rec.Body.String())
	if payload["quote"] != nil || payload["forming"] != false {
		t.Errorf("inactive symbol answered %v", payload)
	}

	// Other intervals.
	rec = doRequest(t, handler, "/api/GetLastQuote?symbol=SBER&exchange=MOEX&interval=1D", withCookie(researcherCookieToken))
	payload = parseJSON(t, rec.Body.String())
	if payload["quote"].(map[string]any)["datetime"] != "2026-12-04T00:00:00Z" {
		t.Errorf("daily last quote %v", payload)
	}
	// The derived 5min bucket follows the newest minute across both
	// stores: the hot 07:11 minute opens the bucket 07:10.
	rec = doRequest(t, handler, "/api/GetLastQuote?symbol=SBER&exchange=MOEX&interval=5min", withCookie(researcherCookieToken))
	payload = parseJSON(t, rec.Body.String())
	if payload["quote"].(map[string]any)["datetime"] != "2026-12-04T07:10:00Z" {
		t.Errorf("5min last quote %v", payload)
	}
	rec = doRequest(t, handler, "/api/GetLastQuote?symbol=SBER&exchange=MOEX&interval=7min", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)

	// Without any data the quote is null and not forming.
	rec = doRequest(t, handler, "/api/GetLastQuote?symbol=BTCUSDT&exchange=CRYPTO", withCookie(researcherCookieToken))
	payload = parseJSON(t, rec.Body.String())
	if payload["quote"] != nil || payload["forming"] != false {
		t.Errorf("empty last quote %v", payload)
	}
}

func TestGetLastQuoteWithoutRedis(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	hot := newFakeHot()
	hot.fail = true
	handler := newMarketServer(store, hot)

	rec := doRequest(t, handler, "/api/GetLastQuote?symbol=SBER&exchange=MOEX&include_forming=true", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	payload := parseJSON(t, rec.Body.String())
	if payload["quote"].(map[string]any)["datetime"] != "2026-12-04T07:09:00Z" || payload["forming"] != false {
		t.Errorf("Redis failure broke the last quote: %v", payload)
	}
}

func TestTradingHoursCacheRoundTrip(t *testing.T) {
	store := newFakeStore()
	seedMarketWorld(store)
	hot := newFakeHot()
	handler := newMarketServer(store, hot)

	rec := doRequest(t, handler, "/api/GetTradingHours?symbol=GAZP&date=2026-12-08", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	saved, ok := hot.saved["MOEX:2026-12-08"]
	if !ok {
		t.Fatalf("hours cache not written: %v", hot.saved)
	}
	if saved.TradingStartUTC == nil || !saved.TradingStartUTC.Equal(time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("cached hours %+v", saved)
	}

	// The next read is served from the cache, even with a changed calendar.
	hot.hours["MOEX:2026-12-08"] = saved
	store.calendars["MOEX"] = market.ExchangeCalendar{Code: "MOEX", Location: msk}
	rec = doRequest(t, handler, "/api/GetTradingHours?symbol=GAZP&date=2026-12-08", withCookie(researcherCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if parseJSON(t, rec.Body.String())["trading_start_utc"] != "2026-12-08T07:00:00Z" {
		t.Errorf("cache miss served a changed calendar: %s", rec.Body.String())
	}
}
