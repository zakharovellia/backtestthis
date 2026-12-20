package market

import (
	"context"
	"errors"
	"sort"
	"time"
)

// Service owns the market business rules between HTTP and the stores.
type Service struct {
	store    Store
	hot      Hot
	resolver SymbolResolver
	now      func() time.Time
}

// NewService wires the service over its stores.
func NewService(store Store, hot Hot) *Service {
	return &Service{
		store:    store,
		hot:      hot,
		resolver: SymbolResolver{Store: store},
		now:      time.Now,
	}
}

// WithClock overrides the clock the default dates are derived from.
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

// ErrUnknownInterval guards the service against an interval the API does
// not list.
var ErrUnknownInterval = errors.New("unknown interval")

// SymbolListing is a catalog row enriched with its 7-day turnover.
type SymbolListing struct {
	Symbol   Symbol
	Turnover *float64
}

// Symbols lists the catalog sorted by (exchange, symbol) with the
// turnover snapshot from Redis. A missing or non-positive turnover stays
// nil; a Redis failure degrades to all-nil. When Redis holds no snapshot at
// all, the turnover is aggregated from the stored daily candles instead, so
// the picker still ranks instruments by volume.
func (s *Service) Symbols(ctx context.Context, includeInactive bool) ([]SymbolListing, error) {
	symbols, err := s.store.ListSymbols(ctx, includeInactive)
	if err != nil {
		return nil, err
	}
	turnover := map[string]float64{}
	if values, err := s.hot.Turnover(ctx); err == nil && len(values) > 0 {
		turnover = values
	} else if values, err := s.store.Turnover7d(ctx); err == nil {
		turnover = values
	}
	listings := make([]SymbolListing, 0, len(symbols))
	for _, symbol := range symbols {
		listing := SymbolListing{Symbol: symbol}
		if value, ok := turnover[symbol.Exchange+":"+symbol.Symbol]; ok && value > 0 {
			listing.Turnover = &value
		}
		listings = append(listings, listing)
	}
	return listings, nil
}

// Hours answers the trading hours of one date. Without a date, today in
// the exchange timezone is used. The answer comes from the Redis cache
// when it holds one and is written back with a TTL until the end of the
// date plus a grace period.
func (s *Service) Hours(ctx context.Context, symbol, exchange string, date *string) (TradingHours, error) {
	_, exchangeCode, err := s.resolve(ctx, symbol, exchange)
	if err != nil {
		return TradingHours{}, err
	}
	return s.exchangeHours(ctx, exchangeCode, date)
}

// TradingHoursIndex is the batch answer: one entry per calendar date.
type TradingHoursIndex struct {
	Symbol   string
	Exchange string
	Hours    map[string]TradingHours
}

// HoursBatch answers the trading hours of a date range, one cache lookup
// and one calendar computation per date. Empty bounds mean today in the
// exchange timezone.
func (s *Service) HoursBatch(ctx context.Context, symbol, exchange, from, to string) (TradingHoursIndex, error) {
	row, exchangeCode, err := s.resolve(ctx, symbol, exchange)
	if err != nil {
		return TradingHoursIndex{}, err
	}
	if from == "" {
		calendar, known, err := s.store.ExchangeCalendar(ctx, exchangeCode)
		if err != nil {
			return TradingHoursIndex{}, err
		}
		today := s.today(calendar, known)
		from, to = today, today
	}
	index := TradingHoursIndex{Symbol: row.Symbol, Exchange: exchangeCode, Hours: map[string]TradingHours{}}
	for day := from; ; day = nextDate(day) {
		hours, err := s.exchangeHours(ctx, exchangeCode, &day)
		if err != nil {
			return TradingHoursIndex{}, err
		}
		index.Hours[day] = hours
		if day >= to {
			return index, nil
		}
	}
}

// today is the current calendar date where the exchange sits.
func (s *Service) today(calendar ExchangeCalendar, known bool) string {
	if !known {
		return s.now().UTC().Format(dateLayout)
	}
	return s.now().In(locationOrUTC(calendar.Location)).Format(dateLayout)
}

func nextDate(date string) string {
	day, _ := time.ParseInLocation(dateLayout, date, time.UTC)
	return day.AddDate(0, 0, 1).Format(dateLayout)
}

func (s *Service) resolve(ctx context.Context, symbol, exchange string) (Symbol, string, error) {
	row, err := s.resolver.Resolve(ctx, symbol, exchange)
	if err != nil {
		return Symbol{}, "", err
	}
	code := row.Exchange
	if exchange != "" {
		code = exchange
	}
	return row, code, nil
}

func (s *Service) exchangeHours(ctx context.Context, exchange string, date *string) (TradingHours, error) {
	calendar, known, err := s.store.ExchangeCalendar(ctx, exchange)
	if err != nil {
		return TradingHours{}, err
	}
	if !known {
		return TradingHours{Exchange: exchange}, nil
	}
	effective := ""
	if date != nil {
		effective = *date
	} else {
		effective = s.today(calendar, true)
	}
	if cached, ok, _ := s.hot.CachedHours(ctx, exchange, effective); ok {
		return cached, nil
	}
	hours := calendar.Hours(effective)
	s.hot.SaveHours(ctx, exchange, effective, hours, s.hoursTTL(calendar, effective))
	return hours, nil
}

// hoursTTL keeps the cache until the exchange's date ends, plus a grace
// period for clock differences around midnight.
func (s *Service) hoursTTL(calendar ExchangeCalendar, date string) time.Duration {
	end := dayStart(date, locationOrUTC(calendar.Location)).AddDate(0, 0, 1)
	return end.Sub(s.now()) + hoursCacheGrace
}

func locationOrUTC(location *time.Location) *time.Location {
	if location == nil {
		return time.UTC
	}
	return location
}

// QuoteSeries is one symbol's bars over one interval.
type QuoteSeries struct {
	Symbol   string
	Exchange string
	Interval string
	Bars     []Bar
}

// Quotes answers the bars of one interval between the inclusive bounds.
// Minute bars merge the stored history with the hot layer, stored rows
// winning on a datetime conflict; the hot layer never fails the read.
// Derived intervals aggregate the same merged minute series, so a bucket
// spanning stored and hot minutes keeps one open, one close, the true
// extremes, and every minute's volume exactly once.
func (s *Service) Quotes(ctx context.Context, symbol, exchange string, from, to time.Time, interval string) (QuoteSeries, error) {
	row, exchangeCode, err := s.resolve(ctx, symbol, exchange)
	if err != nil {
		return QuoteSeries{}, err
	}
	series := QuoteSeries{Symbol: row.Symbol, Exchange: exchangeCode, Interval: interval, Bars: []Bar{}}
	switch interval {
	case "1min":
		series.Bars, err = s.minuteSeries(ctx, row, from, to)
		if err != nil {
			return QuoteSeries{}, err
		}
	case "1D":
		series.Bars, err = s.store.Daily(ctx, row.ID, from, to)
		if err != nil {
			return QuoteSeries{}, err
		}
	default:
		step, ok := IntervalStep(interval)
		if !ok {
			return QuoteSeries{}, ErrUnknownInterval
		}
		merged, err := s.minuteSeries(ctx, row, from, to)
		if err != nil {
			return QuoteSeries{}, err
		}
		series.Bars = Aggregate(merged, step)
	}
	return series, nil
}

// mergeHot fills the stored history with the hot layer: closed minute
// bars and, as a race guard, a closed live:open snapshot. Stored rows win
// on a datetime conflict.
func (s *Service) mergeHot(ctx context.Context, symbol string, from, to time.Time, stored []Bar) []Bar {
	byTime := make(map[int64]Bar, len(stored))
	for _, bar := range stored {
		byTime[bar.Datetime.Unix()] = bar
	}
	add := func(bar Bar) {
		if bar.Datetime.Before(from) || bar.Datetime.After(to) {
			return
		}
		if _, exists := byTime[bar.Datetime.Unix()]; !exists {
			byTime[bar.Datetime.Unix()] = bar
		}
	}
	if bars, err := s.hot.HotBars(ctx, symbol, from, to); err == nil {
		for _, bar := range bars {
			add(bar)
		}
	}
	if snapshot, ok, _ := s.hot.OpenSnapshot(ctx, symbol); ok && snapshot.Closed {
		add(snapshot.Bar)
	}
	bars := make([]Bar, 0, len(byTime))
	for _, bar := range byTime {
		bars = append(bars, bar)
	}
	sort.Slice(bars, func(i, j int) bool { return bars[i].Datetime.Before(bars[j].Datetime) })
	return bars
}

// minuteSeries is the stored history of a window merged with the hot
// layer, the minute series every interval aggregates.
func (s *Service) minuteSeries(ctx context.Context, row Symbol, from, to time.Time) ([]Bar, error) {
	stored, err := s.store.OneMinute(ctx, row.ID, from, to)
	if err != nil {
		return nil, err
	}
	return s.mergeHot(ctx, row.Symbol, from, to, stored), nil
}

// LastQuote is the newest bar of one interval and whether it is still
// forming.
type LastQuote struct {
	Bar     Bar
	Found   bool
	Forming bool
}

// LastQuote answers the newest of the stored bar and the hot bar. A
// newer live:open snapshot becomes the forming bar, but only for the
// minute interval of an active symbol. A derived interval aggregates the
// same merged minute series Quotes reads, so its newest bucket reflects
// the fresh Redis tail instead of stopping at the stored history.
func (s *Service) LastQuote(ctx context.Context, symbol, exchange, interval string, includeForming bool) (LastQuote, error) {
	row, _, err := s.resolve(ctx, symbol, exchange)
	if err != nil {
		return LastQuote{}, err
	}
	result := LastQuote{}
	switch interval {
	case "1min":
		if stored, ok, err := s.store.LastBar(ctx, row.ID, "1min"); err != nil {
			return LastQuote{}, err
		} else if ok {
			result.Bar, result.Found = stored, true
		}
		if hot, ok, err := s.hot.LastHotBar(ctx, row.Symbol); err == nil && ok &&
			(!result.Found || hot.Datetime.After(result.Bar.Datetime)) {
			result.Bar, result.Found = hot, true
		}
		if includeForming && row.IsActive {
			if snapshot, ok, _ := s.hot.OpenSnapshot(ctx, row.Symbol); ok &&
				(!result.Found || snapshot.Bar.Datetime.After(result.Bar.Datetime)) {
				result.Bar, result.Found, result.Forming = snapshot.Bar, true, !snapshot.Closed
			}
		}
	case "1D":
		if stored, ok, err := s.store.LastBar(ctx, row.ID, "1D"); err != nil {
			return LastQuote{}, err
		} else if ok {
			result.Bar, result.Found = stored, true
		}
	default:
		step, ok := IntervalStep(interval)
		if !ok {
			return LastQuote{}, ErrUnknownInterval
		}
		newest, ok, err := s.newestMinute(ctx, row)
		if err != nil {
			return LastQuote{}, err
		}
		if !ok {
			return result, nil
		}
		bucket := bucketOf(newest.Datetime, step)
		merged, err := s.minuteSeries(ctx, row, bucket, newest.Datetime)
		if err != nil {
			return LastQuote{}, err
		}
		if aggregated := Aggregate(merged, step); len(aggregated) > 0 {
			result.Bar, result.Found = aggregated[len(aggregated)-1], true
		}
	}
	return result, nil
}

// newestMinute is the head of the minute series: the newest stored minute,
// the newest closed live:bars member, and a closed live:open snapshot, the
// same three sources Quotes merges. A failing hot layer degrades to the
// stored row.
func (s *Service) newestMinute(ctx context.Context, row Symbol) (Bar, bool, error) {
	newest, found, err := s.store.LastBar(ctx, row.ID, "1min")
	if err != nil {
		return Bar{}, false, err
	}
	newer := func(bar Bar, ok bool) {
		if ok && (!found || bar.Datetime.After(newest.Datetime)) {
			newest, found = bar, true
		}
	}
	if hot, ok, err := s.hot.LastHotBar(ctx, row.Symbol); err == nil {
		newer(hot, ok)
	}
	if snapshot, ok, _ := s.hot.OpenSnapshot(ctx, row.Symbol); ok && snapshot.Closed {
		newer(snapshot.Bar, true)
	}
	return newest, found, nil
}
