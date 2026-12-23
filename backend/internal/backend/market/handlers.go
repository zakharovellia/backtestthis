package market

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/timeframe"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Handlers serve the market endpoints.
type Handlers struct {
	Svc *Service
}

// maxBars is the bar limit of one FetchQuotes answer.
const maxBars = 10000

// intervalSeconds is the bucket width of an interval; 1min and 1D are
// stored at exactly that width, derived intervals aggregate over it.
func intervalSeconds(interval string) int64 {
	if interval == string(timeframe.Minute) {
		return 60
	}
	if interval == string(timeframe.Daily) {
		return 86400
	}
	step, _ := IntervalStep(interval)
	return int64(step / time.Second)
}

type symbolView struct {
	Exchange   string   `json:"exchange"`
	Symbol     string   `json:"symbol"`
	Type       *string  `json:"type"`
	Country    *string  `json:"country"`
	TickSize   *float64 `json:"tick_size,omitempty"`
	PointValue *float64 `json:"point_value,omitempty"`
	LotSize    *float64 `json:"lot_size,omitempty"`
	IsActive   bool     `json:"is_active"`
	Turnover7d *float64 `json:"turnover_7d"`
}

type symbolsView struct {
	Symbols []symbolView `json:"symbols"`
}

// hoursBody is the trading-hours payload of every market response; the
// GetTradingHours view wraps it with the symbol.
type hoursBody struct {
	TradingStartUTC  *web.Timestamp `json:"trading_start_utc"`
	TradingEndUTC    *web.Timestamp `json:"trading_end_utc"`
	Exchange         string         `json:"exchange"`
	ExchangeTimezone string         `json:"exchange_timezone"`
	SessionsCount    int            `json:"sessions_count"`
	IsTradingDay     bool           `json:"is_trading_day"`
	IsHoliday        bool           `json:"is_holiday"`
	HolidayName      *string        `json:"holiday_name"`
}

type hoursView struct {
	hoursBody
	Symbol string `json:"symbol"`
}

type batchHoursView struct {
	Symbol   string               `json:"symbol"`
	Exchange string               `json:"exchange"`
	Hours    map[string]hoursBody `json:"hours"`
}

type barView struct {
	Datetime web.Timestamp `json:"datetime"`
	Open     float64       `json:"open"`
	High     float64       `json:"high"`
	Low      float64       `json:"low"`
	Close    float64       `json:"close"`
	Volume   float64       `json:"volume"`
}

type quotesView struct {
	Symbol   string    `json:"symbol"`
	Exchange string    `json:"exchange"`
	Interval string    `json:"interval"`
	Quotes   []barView `json:"quotes"`
}

type lastQuoteView struct {
	Symbol   string   `json:"symbol"`
	Interval string   `json:"interval"`
	Quote    *barView `json:"quote"`
	Forming  bool     `json:"forming"`
}

// Symbols answers GET /api/GetSymbols.
func (h *Handlers) Symbols(w http.ResponseWriter, r *http.Request) {
	includeInactive := false
	if raw := r.URL.Query().Get("include_inactive"); raw != "" {
		switch raw {
		case "true", "1":
			includeInactive = true
		case "false", "0":
		default:
			web.Error(w, http.StatusUnprocessableEntity, "include_inactive должен быть true или false")
			return
		}
	}
	listings, err := h.Svc.Symbols(r.Context(), includeInactive)
	if err != nil {
		h.fail(w, err)
		return
	}
	views := make([]symbolView, 0, len(listings))
	for _, listing := range listings {
		views = append(views, symbolView{
			Exchange:   listing.Symbol.Exchange,
			Symbol:     listing.Symbol.Symbol,
			Type:       listing.Symbol.Type,
			Country:    listing.Symbol.Country,
			TickSize:   listing.Symbol.TickSize,
			PointValue: listing.Symbol.PointValue,
			LotSize:    listing.Symbol.LotSize,
			IsActive:   listing.Symbol.IsActive,
			Turnover7d: listing.Turnover,
		})
	}
	web.WriteJSON(w, http.StatusOK, symbolsView{Symbols: views})
}

// TradingHours answers GET /api/GetTradingHours.
func (h *Handlers) TradingHours(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	symbol := query.Get("symbol")
	if symbol == "" {
		web.Error(w, http.StatusUnprocessableEntity, "Не указан символ")
		return
	}
	date, ok := optionalDate(query.Get("date"), w)
	if !ok {
		return
	}
	hours, err := h.Svc.Hours(r.Context(), symbol, query.Get("exchange"), date)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, hoursView{hoursBody: hoursBodyOf(hours), Symbol: symbol})
}

// TradingHoursBatch answers GET /api/GetTradingHoursBatch.
func (h *Handlers) TradingHoursBatch(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	symbol := query.Get("symbol")
	if symbol == "" {
		web.Error(w, http.StatusUnprocessableEntity, "Не указан символ")
		return
	}
	fromRaw, toRaw := query.Get("date_from"), query.Get("date_to")
	if (fromRaw == "") != (toRaw == "") {
		web.Error(w, http.StatusUnprocessableEntity, "Укажите date_from и date_to вместе")
		return
	}
	if fromRaw != "" {
		if !validDate(fromRaw) {
			web.Error(w, http.StatusUnprocessableEntity, "Некорректный формат даты: "+fromRaw)
			return
		}
		if !validDate(toRaw) {
			web.Error(w, http.StatusUnprocessableEntity, "Некорректный формат даты: "+toRaw)
			return
		}
		if fromRaw > toRaw {
			web.Error(w, http.StatusUnprocessableEntity, "date_from больше date_to")
			return
		}
		if dateSpanDays(fromRaw, toRaw) > 366 {
			web.Error(w, http.StatusUnprocessableEntity, "Диапазон дат больше 366 дней")
			return
		}
	}
	index, err := h.Svc.HoursBatch(r.Context(), symbol, query.Get("exchange"), fromRaw, toRaw)
	if err != nil {
		h.fail(w, err)
		return
	}
	hours := make(map[string]hoursBody, len(index.Hours))
	for date, value := range index.Hours {
		hours[date] = hoursBodyOf(value)
	}
	web.WriteJSON(w, http.StatusOK, batchHoursView{Symbol: index.Symbol, Exchange: index.Exchange, Hours: hours})
}

// Quotes answers GET /api/FetchQuotes.
func (h *Handlers) Quotes(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	symbol := query.Get("symbol")
	if symbol == "" {
		web.Error(w, http.StatusUnprocessableEntity, "Не указан символ")
		return
	}
	fromRaw, toRaw := query.Get("date_from"), query.Get("date_to")
	if fromRaw == "" || toRaw == "" {
		web.Error(w, http.StatusUnprocessableEntity, "Параметры date_from и date_to обязательны")
		return
	}
	from, err := time.Parse(time.RFC3339, fromRaw)
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, "Некорректный формат даты: "+fromRaw)
		return
	}
	to, err := time.Parse(time.RFC3339, toRaw)
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, "Некорректный формат даты: "+toRaw)
		return
	}
	if from.After(to) {
		web.Error(w, http.StatusUnprocessableEntity, "date_from больше date_to")
		return
	}
	interval := query.Get("interval")
	if interval == "" {
		interval = string(timeframe.Minute)
	}
	if !KnownInterval(interval) {
		web.Error(w, http.StatusUnprocessableEntity, "Неизвестный интервал: "+interval)
		return
	}
	if capacityBars(from, to, interval) > maxBars {
		web.Error(w, http.StatusUnprocessableEntity, "Слишком большой диапазон: больше 10 000 баров")
		return
	}
	series, err := h.Svc.Quotes(r.Context(), symbol, query.Get("exchange"), from, to, interval)
	if err != nil {
		h.fail(w, err)
		return
	}
	bars := make([]barView, 0, len(series.Bars))
	for _, bar := range series.Bars {
		bars = append(bars, barViewOf(bar))
	}
	web.WriteJSON(w, http.StatusOK, quotesView{
		Symbol:   series.Symbol,
		Exchange: series.Exchange,
		Interval: series.Interval,
		Quotes:   bars,
	})
}

// capacityBars is the most bars the range can hold at the interval's
// grid: one bar per bucket, so a range too wide to fit under the limit
// is refused before any store read.
func capacityBars(from, to time.Time, interval string) int64 {
	return (int64(to.Sub(from)/time.Second) / intervalSeconds(interval)) + 1
}

// LastQuote answers GET /api/GetLastQuote.
func (h *Handlers) LastQuote(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	symbol := query.Get("symbol")
	if symbol == "" {
		web.Error(w, http.StatusUnprocessableEntity, "Не указан символ")
		return
	}
	interval := query.Get("interval")
	if interval == "" {
		interval = string(timeframe.Minute)
	}
	if !KnownInterval(interval) {
		web.Error(w, http.StatusUnprocessableEntity, "Неизвестный интервал: "+interval)
		return
	}
	includeForming := false
	if raw := query.Get("include_forming"); raw != "" {
		switch raw {
		case "true", "1":
			includeForming = true
		case "false", "0":
		default:
			web.Error(w, http.StatusUnprocessableEntity, "include_forming должен быть true или false")
			return
		}
	}
	quote, err := h.Svc.LastQuote(r.Context(), symbol, query.Get("exchange"), interval, includeForming)
	if err != nil {
		h.fail(w, err)
		return
	}
	view := lastQuoteView{Symbol: symbol, Interval: interval, Forming: quote.Forming}
	if quote.Found {
		bar := barViewOf(quote.Bar)
		view.Quote = &bar
	}
	web.WriteJSON(w, http.StatusOK, view)
}

// fail maps service outcomes onto the API error contract.
func (h *Handlers) fail(w http.ResponseWriter, err error) {
	var ambiguous ErrAmbiguous
	switch {
	case errors.Is(err, ErrNotFound):
		web.Error(w, http.StatusNotFound, "Символ не найден")
	case errors.As(err, &ambiguous):
		web.Error(w, http.StatusUnprocessableEntity, ambiguous.Error())
	case errors.Is(err, ErrUnknownInterval):
		web.Error(w, http.StatusUnprocessableEntity, "Неизвестный интервал")
	default:
		slog.Error("market request failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

func hoursBodyOf(hours TradingHours) hoursBody {
	return hoursBody{
		TradingStartUTC:  timestampOf(hours.TradingStartUTC),
		TradingEndUTC:    timestampOf(hours.TradingEndUTC),
		Exchange:         hours.Exchange,
		ExchangeTimezone: hours.ExchangeTimezone,
		SessionsCount:    hours.SessionsCount,
		IsTradingDay:     hours.IsTradingDay,
		IsHoliday:        hours.IsHoliday,
		HolidayName:      hours.HolidayName,
	}
}

func barViewOf(bar Bar) barView {
	return barView{
		Datetime: web.Timestamp(bar.Datetime),
		Open:     bar.Open,
		High:     bar.High,
		Low:      bar.Low,
		Close:    bar.Close,
		Volume:   bar.Volume,
	}
}

func timestampOf(value *time.Time) *web.Timestamp {
	if value == nil {
		return nil
	}
	ts := web.Timestamp(*value)
	return &ts
}

// optionalDate parses an optional YYYY-MM-DD query value.
func optionalDate(raw string, w http.ResponseWriter) (*string, bool) {
	if raw == "" {
		return nil, true
	}
	if !validDate(raw) {
		web.Error(w, http.StatusUnprocessableEntity, "Некорректный формат даты: "+raw)
		return nil, false
	}
	return &raw, true
}

func validDate(raw string) bool {
	_, err := time.ParseInLocation(dateLayout, raw, time.UTC)
	return err == nil
}

// dateSpanDays counts the calendar days a date range covers.
func dateSpanDays(from, to string) int64 {
	start := dayStart(from, time.UTC)
	end := dayStart(to, time.UTC)
	return int64(end.Sub(start) / (24 * time.Hour))
}
