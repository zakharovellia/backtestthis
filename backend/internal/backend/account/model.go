// Package account serves the account summaries of the API contract
// 4.3: live provider metrics over a short-lived cache, periodic
// snapshots in PostgreSQL, and the 24-hour equity history.
package account

import (
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Metrics are the four live numbers of one account; nil means the
// provider gave no value.
type Metrics struct {
	Equity    *float64 `json:"equity"`
	DayPnl    *float64 `json:"day_pnl"`
	OpenPnl   *float64 `json:"open_pnl"`
	MarginPct *float64 `json:"margin_pct"`
}

// Snapshot is one row of backtestthis.account_snapshots.
type Snapshot struct {
	AccountID uuid.UUID
	Equity    *float64
	DayPnl    *float64
	OpenPnl   *float64
	MarginPct *float64
	CreatedAt time.Time
}

// Summary is the JSON shape of one account summary (contract below).
type Summary struct {
	AccountID         string         `json:"account_id"`
	Provider          string         `json:"provider"`
	Label             string         `json:"label"`
	ExternalAccountID string         `json:"external_account_id"`
	Currency          string         `json:"currency"`
	Equity            *float64       `json:"equity"`
	DayPnl            *float64       `json:"day_pnl"`
	OpenPnl           *float64       `json:"open_pnl"`
	MarginPct         *float64       `json:"margin_pct"`
	EquityHistory     []HistoryPoint `json:"equity_history"`
}

// HistoryPoint is one snapshot point of the 24-hour equity history.
type HistoryPoint struct {
	At     web.Timestamp `json:"at"`
	Equity *float64      `json:"equity"`
}
