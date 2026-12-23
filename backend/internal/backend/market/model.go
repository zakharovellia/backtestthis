// Package market implements the symbol catalog, trading hours, and the
// quotes API over stored history and the streamer's Redis hot layer.
package market

import (
	"time"

	"github.com/google/uuid"
)

// Symbol is a row of backtestthis.symbols.
type Symbol struct {
	ID         uuid.UUID
	Exchange   string
	Symbol     string
	Type       *string
	Country    *string
	TickSize   *float64
	PointValue *float64
	LotSize    *float64
	IsActive   bool
}

// Bar is one OHLCV candle. The JSON field names match the streamer's
// model.Bar, which writes the hot-layer members and snapshots.
type Bar struct {
	Datetime time.Time `json:"datetime"`
	Open     float64   `json:"open"`
	High     float64   `json:"high"`
	Low      float64   `json:"low"`
	Close    float64   `json:"close"`
	Volume   float64   `json:"volume"`
}

// TradingHours answers what the exchange does with one calendar date.
// Times are UTC; a nil start or end means the date has no session windows.
type TradingHours struct {
	TradingStartUTC  *time.Time `json:"trading_start_utc"`
	TradingEndUTC    *time.Time `json:"trading_end_utc"`
	Exchange         string     `json:"exchange"`
	ExchangeTimezone string     `json:"exchange_timezone"`
	SessionsCount    int        `json:"sessions_count"`
	IsTradingDay     bool       `json:"is_trading_day"`
	IsHoliday        bool       `json:"is_holiday"`
	HolidayName      *string    `json:"holiday_name"`
}

// OpenSnapshot mirrors the streamer's live:open:{symbol} value: the bar of
// the minute being streamed, when the streamer wrote the snapshot, and
// whether that minute has closed.
type OpenSnapshot struct {
	Bar       Bar
	UpdatedAt time.Time
	Closed    bool
}
