package live

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

const (
	liveControlChannel = "backtestthis:live:control"
	liveSignalsStream  = "backtestthis:live:signals"
	liveSignalsGroup   = "backend"
)

// RuntimeAction matches the action payload emitted by live-runtime's Luau VM.
type RuntimeAction struct {
	Action     string   `json:"action"` // buy | sell | close | set_sl_tp
	Qty        *float64 `json:"qty,omitempty"`
	SizePct    *float64 `json:"size_pct,omitempty"`
	RiskPct    *float64 `json:"risk_pct,omitempty"`
	ClosePct   *float64 `json:"close_pct,omitempty"`
	StopLoss   *float64 `json:"stop_loss,omitempty"`
	TakeProfit *float64 `json:"take_profit,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// RuntimeSignalEvent is one message published by live-runtime to backtestthis:live:signals.
type RuntimeSignalEvent struct {
	RuntimeID uuid.UUID       `json:"runtime_id"`
	Symbol    string          `json:"symbol"`
	BarTime   time.Time       `json:"bar_time"`
	BarClose  float64         `json:"bar_close"`
	IsClosed  bool            `json:"is_closed"`
	Actions   []RuntimeAction `json:"actions"`
}

func (s *ControlService) notifyControl(ctx context.Context, runtimeID uuid.UUID) {
	if s.redis == nil {
		return
	}
	_ = s.redis.Publish(ctx, liveControlChannel, runtimeID.String()).Err()
}

// consumeSignals reads signals published by live-runtime over Redis Streams
// with sub-millisecond wakeup and delivers them to Telegram / broker execution.
func (s *ControlService) consumeSignals(ctx context.Context) {
	consumer := "backend-" + uuid.NewString()[:8]
	ensureGroup := func() {
		err := s.redis.XGroupCreateMkStream(ctx, liveSignalsStream, liveSignalsGroup, "$").Err()
		if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
			slog.Warn("live signals xgroup create failed", "error", err)
		}
	}
	ensureGroup()

	for {
		if ctx.Err() != nil {
			return
		}
		streams, err := s.redis.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    liveSignalsGroup,
			Consumer: consumer,
			Streams:  []string{liveSignalsStream, ">"},
			Count:    32,
			Block:    2 * time.Second,
		}).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) || ctx.Err() != nil {
				continue
			}
			if strings.Contains(err.Error(), "NOGROUP") {
				ensureGroup()
			} else {
				slog.Warn("live signals xreadgroup failed", "error", err)
				time.Sleep(time.Second)
			}
			continue
		}
		for _, stream := range streams {
			for _, msg := range stream.Messages {
				raw, _ := msg.Values["payload"].(string)
				if raw != "" {
					var ev RuntimeSignalEvent
					if err := json.Unmarshal([]byte(raw), &ev); err != nil {
						slog.Warn("live signal unmarshal failed", "id", msg.ID, "error", err)
					} else if err := s.HandleRuntimeSignal(ctx, ev); err != nil {
						slog.Warn("live signal handling failed", "id", msg.ID, "runtime_id", ev.RuntimeID, "error", err)
					}
				}
				_ = s.redis.XAck(ctx, liveSignalsStream, liveSignalsGroup, msg.ID).Err()
			}
		}
	}
}

// HandleRuntimeSignal routes one event emitted by live-runtime through the
// existing Telegram confirmation / autopilot broker execution pipeline.
func (s *ControlService) HandleRuntimeSignal(ctx context.Context, ev RuntimeSignalEvent) error {
	if len(ev.Actions) == 0 || ev.Symbol == "" {
		return nil
	}
	var name, mode string
	var confirmTTL int
	var telegramChatID *int64
	err := s.pool.QueryRow(ctx, `
		SELECT sr.name, sr.execution_mode, sr.confirm_ttl_seconds, u.telegram_chat_id
		FROM backtestthis.strategy_runtime sr
		JOIN backtestthis.users u ON u.id = sr.user_id
		WHERE sr.id = $1 AND sr.status = 'running' AND sr.paused = false`, ev.RuntimeID).
		Scan(&name, &mode, &confirmTTL, &telegramChatID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	type openPos struct {
		side string
		qty  float64
	}
	var pos *openPos
	var pSide string
	var pQty float64
	if err := s.pool.QueryRow(ctx, `
		SELECT side, qty::float8
		FROM backtestthis.positions
		WHERE strategy_id = $1 AND symbol = $2 AND status = 'open'
		ORDER BY opened_at DESC LIMIT 1`, ev.RuntimeID, ev.Symbol).Scan(&pSide, &pQty); err == nil {
		pos = &openPos{side: pSide, qty: pQty}
	}

	barUnix := ev.BarTime.UTC().Unix()
	for i, act := range ev.Actions {
		switch act.Action {
		case "buy", "sell":
			orderSide := "long"
			if act.Action == "sell" {
				orderSide = "short"
			}
			qty := 0.0
			if act.Qty != nil && *act.Qty > 0 {
				qty = *act.Qty
			}
			if pos != nil && pos.side != orderSide {
				// Opposite side closes the open position (auto-confirmed like any exit).
				closeQty := pos.qty
				if qty > 0 && qty < closeQty {
					closeQty = qty
				}
				s.insertSignal(ctx, ev.RuntimeID, name, mode, ev.Symbol, barUnix,
					"exit", pos.side, "market", ev.BarClose, closeQty,
					act.StopLoss, act.TakeProfit, act.Reason, confirmTTL, telegramChatID, true, i)
			} else {
				// New position or averaging add on the same side.
				s.insertSignal(ctx, ev.RuntimeID, name, mode, ev.Symbol, barUnix,
					"enter", orderSide, "market", ev.BarClose, qty,
					act.StopLoss, act.TakeProfit, act.Reason, confirmTTL, telegramChatID, false, i)
			}
		case "close":
			if pos == nil {
				continue
			}
			closeQty := pos.qty
			if act.Qty != nil && *act.Qty > 0 && *act.Qty < closeQty {
				closeQty = *act.Qty
			} else if act.ClosePct != nil && *act.ClosePct > 0 && *act.ClosePct < 100 {
				closeQty = pos.qty * (*act.ClosePct / 100.0)
			}
			s.insertSignal(ctx, ev.RuntimeID, name, mode, ev.Symbol, barUnix,
				"exit", pos.side, "market", ev.BarClose, closeQty,
				act.StopLoss, act.TakeProfit, act.Reason, confirmTTL, telegramChatID, true, i)
		case "set_sl_tp":
			if pos == nil {
				continue
			}
			s.insertSignal(ctx, ev.RuntimeID, name, mode, ev.Symbol, barUnix,
				"modify_sl_tp", pos.side, "market", ev.BarClose, pos.qty,
				act.StopLoss, act.TakeProfit, act.Reason, confirmTTL, telegramChatID, true, i)
		}
	}
	return nil
}
