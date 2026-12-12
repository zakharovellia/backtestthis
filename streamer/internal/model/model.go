// Package model — доменные типы потока котировок: обновление свечи, горячий
// снапшот live:open, формат времени платформы и UTC-сетка.
package model

import (
	"encoding/json"
	"time"
)

// Stamp — время в формате платформы «2006-01-02T15:04:05Z» (как web.Stamp
// в backend): секунды, UTC.
type Stamp time.Time

// NewStamp переводит time.Time в штамп (UTC).
func NewStamp(value time.Time) Stamp {
	return Stamp(value.UTC())
}

// Time возвращает значение как time.Time.
func (s Stamp) Time() time.Time { return time.Time(s) }

// MarshalJSON сериализует в «YYYY-MM-DDTHH:MM:SSZ».
func (s Stamp) MarshalJSON() ([]byte, error) {
	return []byte(`"` + s.Time().UTC().Format("2006-01-02T15:04:05Z") + `"`), nil
}

// UnmarshalJSON разбирает RFC3339.
func (s *Stamp) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return err
	}
	*s = NewStamp(parsed)
	return nil
}

// Tick — обновление минутной свечи от провайдера; Closed — свеча закрыта.
type Tick struct {
	Bar    Bar
	Closed bool
}

// Bar — минутная свеча; JSON-поля совпадают с market.Quote в backend.
type Bar struct {
	Datetime Stamp   `json:"datetime"`
	Open     float64 `json:"open"`
	High     float64 `json:"high"`
	Low      float64 `json:"low"`
	Close    float64 `json:"close"`
	Volume   float64 `json:"volume"`
}

// OpenSnapshot — значение live:open:{symbol} (формат market.OpenSnapshot
// в backend).
type OpenSnapshot struct {
	Bar       Bar   `json:"bar"`
	UpdatedAt Stamp `json:"updated_at"`
	Closed    bool  `json:"closed"`
}

// OpenKey — ключ формирующейся минуты символа.
func OpenKey(symbol string) string {
	return "live:open:" + symbol
}

// BarsKey — ключ окна минутных свечей символа (как market.BarsKey в backend).
func BarsKey(symbol string) string {
	return "live:bars:" + symbol + ":1min"
}

// MinuteStart — начало минуты UTC.
func MinuteStart(at time.Time) time.Time {
	return at.UTC().Truncate(time.Minute)
}

// HourStart — начало часа UTC.
func HourStart(at time.Time) time.Time {
	return at.UTC().Truncate(time.Hour)
}

// DayStart — начало торговой даты в таймзоне биржи: дневной бар хранится
// одной строкой на торговую дату биржи.
func DayStart(at time.Time, location *time.Location) time.Time {
	local := at.In(location)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
}
