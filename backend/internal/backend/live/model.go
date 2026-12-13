// Package live serves the live module of API contract 4.4: the SSE
// minute-quote stream, the live showcase, the execution journal, and the
// live-strategy controls. The live worker and the execution engine live
// elsewhere; this module reads their tables and writes only the control
// mutations.
package live

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Instrument is one watched symbol of a strategy, in the stored
// instruments shape {"symbol","timeframe"}. The exchange of the input is
// only used to resolve the catalog row and is not stored.
type Instrument struct {
	Symbol    string  `json:"symbol"`
	Timeframe *string `json:"timeframe"`
}

// Strategy is a row of backtestthis.strategy_runtime.
type Strategy struct {
	ID             uuid.UUID
	UserID         uuid.UUID
	Name           string
	Status         string
	Paused         bool
	HeartbeatAt    *time.Time
	Error          *string
	RequiresManual bool
	Instruments    []Instrument
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// PnlPoint is one pnl_pct reading of a strategy.
type PnlPoint struct {
	At     time.Time
	PnlPct float64
}

// Position is a row of backtestthis.positions.
type Position struct {
	ID             uuid.UUID
	Status         string
	Symbol         string
	StrategyID     *uuid.UUID
	StrategyName   string
	Side           string
	Qty            float64
	EntryPrice     float64
	CurrentPrice   *float64
	Pnl            *float64
	StopLoss       *float64
	TakeProfit     *float64
	Stopped        bool
	OpenedAt       time.Time
	RequiresManual bool
}

// JournalEntry is a row of backtestthis.execution_journal. The numeric
// id is the contract for this table.
type JournalEntry struct {
	ID         int64
	Kind       string
	StrategyID *uuid.UUID
	Symbol     *string
	Message    string
	CreatedAt  time.Time
}

// strategyView is the LiveStrategy JSON card the dashboard renders.
type strategyView struct {
	ID             uuid.UUID      `json:"id"`
	Name           string         `json:"name"`
	Instruments    []Instrument   `json:"instruments"`
	Status         string         `json:"status"`
	HeartbeatAt    *web.Timestamp `json:"heartbeat_at"`
	Error          *string        `json:"error"`
	RequiresManual bool           `json:"requires_manual"`
	PnlHistory     []pnlPointView `json:"pnl_history"`
}

// pnlPointView is one element of the strategy pnl_history.
type pnlPointView struct {
	At     web.Timestamp `json:"at"`
	PnlPct float64       `json:"pnl_pct"`
}

// positionView is one LivePosition of the showcase.
type positionView struct {
	ID             uuid.UUID     `json:"id"`
	Status         string        `json:"status"`
	Symbol         string        `json:"symbol"`
	StrategyID     uuid.UUID     `json:"strategy_id"`
	StrategyName   string        `json:"strategy_name"`
	Side           string        `json:"side"`
	Qty            float64       `json:"qty"`
	EntryPrice     float64       `json:"entry_price"`
	CurrentPrice   *float64      `json:"current_price"`
	Pnl            *float64      `json:"pnl"`
	StopLoss       *float64      `json:"stop_loss"`
	TakeProfit     *float64      `json:"take_profit"`
	OpenedAt       web.Timestamp `json:"opened_at"`
	RequiresManual bool          `json:"requires_manual"`
}

// stateView is the FetchLiveState showcase answer. Account is the
// primary summary pre-marshaled by the account service; nil RawMessage
// encodes as null.
type stateView struct {
	Account    json.RawMessage `json:"account"`
	Strategies []strategyView  `json:"strategies"`
	Positions  []positionView  `json:"positions"`
	UpdatedAt  web.Timestamp   `json:"updated_at"`
}

// journalEntryView is one FetchLiveJournal entry.
type journalEntryView struct {
	ID         int64         `json:"id"`
	Kind       string        `json:"kind"`
	At         web.Timestamp `json:"at"`
	StrategyID *uuid.UUID    `json:"strategy_id"`
	Symbol     *string       `json:"symbol"`
	Message    string        `json:"message"`
}

// journalView is the FetchLiveJournal answer.
type journalView struct {
	Entries []journalEntryView `json:"entries"`
	Total   int                `json:"total"`
}
