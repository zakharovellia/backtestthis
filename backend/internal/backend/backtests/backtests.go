// Package backtests manages strategy backtest runs over PostgreSQL and
// the Rust runtime queue.
package backtests

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

const wakeStream = "backtestthis:runtime:wake"

var (
	ErrNotFound  = errors.New("backtest run not found")
	ErrForbidden = errors.New("session required")
)

// ValidationError carries a Russian 422 detail.
type ValidationError struct{ Detail string }

func (e *ValidationError) Error() string { return e.Detail }

// Handlers serves backtest endpoints.
type Handlers struct {
	Svc *Service
}

// Service owns backtest validation, storage, and wake-up signals.
type Service struct {
	pool     *pgxpool.Pool
	catalog  market.Store
	resolver market.SymbolResolver
	redis    *redis.Client
}

// NewService wires the backtest service.
func NewService(pool *pgxpool.Pool, catalog market.Store, rdb *redis.Client) *Service {
	return &Service{
		pool:     pool,
		catalog:  catalog,
		resolver: market.SymbolResolver{Store: catalog},
		redis:    rdb,
	}
}

// InstrumentInput is one instrument of a backtest request.
type InstrumentInput struct {
	Symbol   string  `json:"symbol"`
	Exchange *string `json:"exchange" presence:"optional"`
}

// StartInput is POST /api/StartBacktest.
type StartInput struct {
	VersionHash     string            `json:"version_hash"`
	Instruments     []InstrumentInput `json:"instruments"`
	Timeframe       string            `json:"timeframe" presence:"optional"`
	DateFrom        string            `json:"date_from"`
	DateTo          string            `json:"date_to"`
	InitialCapital  float64           `json:"initial_capital"`
	PositionSizePct float64           `json:"position_size_pct"`
	RiskPct         *float64          `json:"risk_pct" presence:"optional"`
	CommissionPct   float64           `json:"commission_pct"`
	SlippagePct     float64           `json:"slippage_pct"`
	WarmupBars      *int              `json:"warmup_bars" presence:"optional"`
	ContextBars     map[string]int    `json:"context_bars" presence:"optional"`
	StrategyParams  map[string]any    `json:"strategy_params" presence:"optional"`
	IndicatorParams map[string]any    `json:"indicator_params" presence:"optional"`
}

func normalizeTimeframe(raw string) (string, bool) {
	switch strings.TrimSpace(raw) {
	case "1min", "1m", "1M", "M1":
		return "1min", true
	case "3min", "3m", "M3":
		return "3min", true
	case "5min", "5m", "M5":
		return "5min", true
	case "15min", "15m", "M15":
		return "15min", true
	case "30min", "30m", "M30":
		return "30min", true
	case "1h", "60min", "H1":
		return "1h", true
	case "2h", "H2":
		return "2h", true
	case "4h", "H4":
		return "4h", true
	case "1D", "1d", "D", "D1":
		return "1D", true
	default:
		return "", false
	}
}

type startResponse struct {
	BatchID     uuid.UUID   `json:"batch_id"`
	RunID       uuid.UUID   `json:"run_id"`
	RunIDs      []uuid.UUID `json:"run_ids"`
	VersionHash string      `json:"version_hash"`
	Status      string      `json:"status"`
}

type runSummary struct {
	RunID        uuid.UUID      `json:"run_id"`
	BatchID      *uuid.UUID     `json:"batch_id"`
	BatchOrdinal *int           `json:"batch_ordinal"`
	StrategyID   *uuid.UUID     `json:"strategy_id"`
	StrategyName string         `json:"strategy_name"`
	VersionHash  string         `json:"version_hash"`
	Symbol       string         `json:"symbol"`
	Exchange     *string        `json:"exchange"`
	Timeframe    *string        `json:"timeframe,omitempty"`
	DateFrom     web.Timestamp  `json:"date_from"`
	DateTo       web.Timestamp  `json:"date_to"`
	Status       string         `json:"status"`
	NetProfitPct *float64       `json:"net_profit_pct"`
	TradeCount   *int           `json:"trade_count"`
	CreatedAt    web.Timestamp  `json:"created_at"`
	StartedAt    *web.Timestamp `json:"started_at"`
	FinishedAt   *web.Timestamp `json:"finished_at"`
}

type runDetail struct {
	runSummary
	InitialCapital    float64         `json:"initial_capital"`
	PositionSizePct   float64         `json:"position_size_pct"`
	RiskPct           *float64        `json:"risk_pct,omitempty"`
	CommissionPct     float64         `json:"commission_pct"`
	SlippagePct       float64         `json:"slippage_pct"`
	ParamsSnapshot    json.RawMessage `json:"params_snapshot"`
	ProgressCompleted int             `json:"progress_completed"`
	ProgressTotal     int             `json:"progress_total"`
	Stage             *string         `json:"stage"`
	Error             *string         `json:"error"`
}

const runSelect = `
SELECT r.id, r.batch_id, r.batch_ordinal, r.strategy_id, r.strategy_name,
       r.version_hash, s.symbol, s.exchange_code, r.timeframe, r.date_from, r.date_to,
       r.status, r.net_profit_pct, r.trade_count, r.created_at, r.started_at, r.finished_at
FROM backtestthis.backtest_runs r
JOIN backtestthis.symbols s ON s.id = r.symbol_id`

func scanSummary(row pgx.Row) (runSummary, error) {
	var out runSummary
	var started, finished *time.Time
	var dateFrom, dateTo, createdAt time.Time
	err := row.Scan(
		&out.RunID, &out.BatchID, &out.BatchOrdinal, &out.StrategyID, &out.StrategyName,
		&out.VersionHash, &out.Symbol, &out.Exchange, &out.Timeframe, &dateFrom, &dateTo,
		&out.Status, &out.NetProfitPct, &out.TradeCount, &createdAt, &started, &finished,
	)
	if err != nil {
		return runSummary{}, err
	}
	out.DateFrom = web.Timestamp(dateFrom)
	out.DateTo = web.Timestamp(dateTo)
	out.CreatedAt = web.Timestamp(createdAt)
	if started != nil {
		v := web.Timestamp(*started)
		out.StartedAt = &v
	}
	if finished != nil {
		v := web.Timestamp(*finished)
		out.FinishedAt = &v
	}
	return out, nil
}

func parseBound(raw string, endOfDay bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		if endOfDay {
			return t.Add(24*time.Hour - time.Second).UTC(), nil
		}
		return t.UTC(), nil
	}
	return time.Time{}, &ValidationError{"Неверная дата: " + raw}
}

func actorUserID(actor auth.Actor) (uuid.UUID, error) {
	if actor.Kind != auth.KindSession || actor.User == nil {
		return uuid.Nil, ErrForbidden
	}
	return actor.User.ID, nil
}

// Start creates pending backtest runs for every instrument and wakes workers.
func (s *Service) Start(ctx context.Context, actor auth.Actor, in StartInput) (startResponse, error) {
	userID, err := actorUserID(actor)
	if err != nil {
		return startResponse{}, err
	}
	if strings.TrimSpace(in.VersionHash) == "" {
		return startResponse{}, &ValidationError{"Не указана версия стратегии"}
	}
	if len(in.Instruments) == 0 {
		return startResponse{}, &ValidationError{"Нужен хотя бы один инструмент"}
	}
	if len(in.Instruments) > 200 {
		return startResponse{}, &ValidationError{"Слишком много инструментов за один запуск"}
	}
	dateFrom, err := parseBound(in.DateFrom, false)
	if err != nil {
		return startResponse{}, err
	}
	dateTo, err := parseBound(in.DateTo, true)
	if err != nil {
		return startResponse{}, err
	}
	if !dateTo.After(dateFrom) {
		return startResponse{}, &ValidationError{"Дата окончания должна быть позже даты начала"}
	}
	if in.InitialCapital <= 0 {
		return startResponse{}, &ValidationError{"Начальный капитал должен быть больше нуля"}
	}
	if in.PositionSizePct <= 0 {
		return startResponse{}, &ValidationError{"Размер позиции должен быть больше нуля"}
	}
	var riskPctPtr *float64
	if in.RiskPct != nil && *in.RiskPct > 0 {
		if *in.RiskPct > 100 {
			return startResponse{}, &ValidationError{"Риск на сделку должен быть в диапазоне от 0 до 100%"}
		}
		v := *in.RiskPct
		riskPctPtr = &v
	} else if in.RiskPct != nil && *in.RiskPct < 0 {
		return startResponse{}, &ValidationError{"Риск на сделку не может быть отрицательным"}
	}
	if in.CommissionPct < 0 || in.SlippagePct < 0 {
		return startResponse{}, &ValidationError{"Комиссия и проскальзывание не могут быть отрицательными"}
	}
	var tfPtr *string
	if strings.TrimSpace(in.Timeframe) != "" {
		norm, ok := normalizeTimeframe(in.Timeframe)
		if !ok {
			return startResponse{}, &ValidationError{"Неизвестный таймфрейм: " + in.Timeframe}
		}
		tfPtr = &norm
	}
	if in.WarmupBars != nil && (*in.WarmupBars < 0 || *in.WarmupBars > 50000) {
		return startResponse{}, &ValidationError{"warmup_bars должен быть в диапазоне от 0 до 50000"}
	}
	normContextBars := map[string]int{}
	for rawTF, bars := range in.ContextBars {
		norm, ok := normalizeTimeframe(rawTF)
		if !ok {
			return startResponse{}, &ValidationError{"Неизвестный таймфрейм контекста: " + rawTF}
		}
		if bars < 0 || bars > 50000 {
			return startResponse{}, &ValidationError{"Глубина контекста должна быть в диапазоне от 0 до 50000"}
		}
		normContextBars[norm] = bars
	}
	var strategyID *uuid.UUID
	var strategyName string
	err = s.pool.QueryRow(ctx, `
		SELECT sv.strategy_id, COALESCE(s.name, '')
		FROM backtestthis.strategy_versions sv
		LEFT JOIN backtestthis.strategies s ON s.id = sv.strategy_id
		WHERE sv.version_hash = $1`, in.VersionHash).Scan(&strategyID, &strategyName)
	if errors.Is(err, pgx.ErrNoRows) {
		return startResponse{}, &ValidationError{"Версия стратегии не найдена"}
	}
	if err != nil {
		return startResponse{}, err
	}
	type resolved struct {
		symbolID uuid.UUID
		symbol   string
	}
	type resolvedItem struct {
		resolved
		input InstrumentInput
	}
	items := make([]resolvedItem, 0, len(in.Instruments))
	for _, item := range in.Instruments {
		ex := ""
		if item.Exchange != nil {
			ex = *item.Exchange
		}
		row, err := s.resolver.Resolve(ctx, strings.TrimSpace(item.Symbol), strings.TrimSpace(ex))
		if err != nil {
			var ambiguous market.ErrAmbiguous
			if errors.As(err, &ambiguous) {
				return startResponse{}, &ValidationError{ambiguous.Error()}
			}
			if errors.Is(err, market.ErrNotFound) {
				return startResponse{}, &ValidationError{"Символ " + item.Symbol + " не найден в каталоге"}
			}
			return startResponse{}, err
		}
		items = append(items, resolvedItem{resolved{row.ID, row.Symbol}, item})
	}
	snapshotStrategy := in.StrategyParams
	if snapshotStrategy == nil {
		snapshotStrategy = map[string]any{}
	}
	snapshotIndicators := in.IndicatorParams
	if snapshotIndicators == nil {
		snapshotIndicators = map[string]any{}
	}
	snapshotMap := map[string]any{
		"strategy":   snapshotStrategy,
		"indicators": snapshotIndicators,
	}
	if in.WarmupBars != nil {
		snapshotMap["warmup_bars"] = *in.WarmupBars
	}
	if len(normContextBars) > 0 {
		snapshotMap["context_bars"] = normContextBars
	}
	paramsSnapshot, err := json.Marshal(snapshotMap)
	if err != nil {
		return startResponse{}, err
	}
	batchID := uuid.New()
	runIDs := make([]uuid.UUID, 0, len(items))
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return startResponse{}, err
	}
	defer tx.Rollback(ctx)
	for i, item := range items {
		var runID uuid.UUID
		err = tx.QueryRow(ctx, `
			INSERT INTO backtestthis.backtest_runs
				(batch_id, batch_ordinal, user_id, strategy_id, strategy_name, version_hash, symbol_id,
				 timeframe, date_from, date_to, initial_capital, position_size_pct, risk_pct,
				 commission_pct, slippage_pct, params_snapshot, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, 'pending')
			RETURNING id`,
			batchID, i, userID, strategyID, strategyName, in.VersionHash, item.symbolID,
			tfPtr, dateFrom, dateTo, in.InitialCapital, in.PositionSizePct, riskPctPtr,
			in.CommissionPct, in.SlippagePct, json.RawMessage(paramsSnapshot),
		).Scan(&runID)
		if err != nil {
			return startResponse{}, err
		}
		runIDs = append(runIDs, runID)
	}
	if err := tx.Commit(ctx); err != nil {
		return startResponse{}, err
	}
	s.wake(ctx, len(runIDs))
	return startResponse{
		BatchID: batchID, RunID: runIDs[0], RunIDs: runIDs,
		VersionHash: in.VersionHash, Status: "pending",
	}, nil
}

func (s *Service) wake(ctx context.Context, count int) {
	if s.redis == nil || count <= 0 {
		return
	}
	if count > 256 {
		count = 256
	}
	for i := 0; i < count; i++ {
		err := s.redis.XAdd(ctx, &redis.XAddArgs{
			Stream: wakeStream,
			MaxLen: 256,
			Approx: true,
			Values: map[string]any{"reason": "backtest_created"},
		}).Err()
		if err != nil {
			slog.Warn("backtest wake publish failed", "error", err)
			return
		}
	}
}

type ListFilter struct {
	StrategyID  *uuid.UUID
	VersionHash string
	BatchID     *uuid.UUID
	Limit       int
	Offset      int
}

// List returns the caller's runs newest first.
func (s *Service) List(ctx context.Context, actor auth.Actor, f ListFilter) ([]runSummary, error) {
	userID, err := actorUserID(actor)
	if err != nil {
		return nil, err
	}
	if f.Limit <= 0 {
		f.Limit = 20
	}
	if f.Limit > 200 {
		f.Limit = 200
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	where := []string{"r.user_id = $1"}
	args := []any{userID}
	add := func(cond string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.StrategyID != nil {
		add("r.strategy_id = $%d", *f.StrategyID)
	}
	if f.VersionHash != "" {
		add("r.version_hash = $%d", f.VersionHash)
	}
	if f.BatchID != nil {
		add("r.batch_id = $%d", *f.BatchID)
	}
	args = append(args, f.Limit, f.Offset)
	query := runSelect + " WHERE " + strings.Join(where, " AND ") +
		fmt.Sprintf(" ORDER BY r.created_at DESC, r.batch_ordinal ASC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []runSummary{}
	for rows.Next() {
		row, err := scanSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Service) progress(ctx context.Context, runID uuid.UUID) (completed, total int, stage string) {
	if s.redis == nil {
		return 0, 0, ""
	}
	vals, err := s.redis.HGetAll(ctx, "backtestthis:bt:progress:"+runID.String()).Result()
	if err != nil {
		return 0, 0, ""
	}
	completed, _ = strconv.Atoi(vals["completed"])
	total, _ = strconv.Atoi(vals["total"])
	stage = vals["stage"]
	return
}

// Run returns one run detail, merging live progress from Redis.
func (s *Service) Run(ctx context.Context, actor auth.Actor, runID uuid.UUID) (runDetail, error) {
	userID, err := actorUserID(actor)
	if err != nil {
		return runDetail{}, err
	}
	var out runDetail
	var started, finished *time.Time
	var dateFrom, dateTo, createdAt time.Time
	var snapshot json.RawMessage
	err = s.pool.QueryRow(ctx, `
		SELECT r.id, r.batch_id, r.batch_ordinal, r.strategy_id, r.strategy_name,
		       r.version_hash, s.symbol, s.exchange_code, r.timeframe, r.date_from, r.date_to,
		       r.status, r.net_profit_pct, r.trade_count, r.created_at, r.started_at, r.finished_at,
		       r.initial_capital, r.position_size_pct, r.risk_pct, r.commission_pct, r.slippage_pct,
		       r.params_snapshot, r.progress_completed, r.progress_total, r.stage, r.error
		FROM backtestthis.backtest_runs r
		JOIN backtestthis.symbols s ON s.id = r.symbol_id
		WHERE r.id = $1 AND r.user_id = $2`, runID, userID).Scan(
		&out.RunID, &out.BatchID, &out.BatchOrdinal, &out.StrategyID, &out.StrategyName,
		&out.VersionHash, &out.Symbol, &out.Exchange, &out.Timeframe, &dateFrom, &dateTo,
		&out.Status, &out.NetProfitPct, &out.TradeCount, &createdAt, &started, &finished,
		&out.InitialCapital, &out.PositionSizePct, &out.RiskPct, &out.CommissionPct, &out.SlippagePct,
		&snapshot, &out.ProgressCompleted, &out.ProgressTotal, &out.Stage, &out.Error,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return runDetail{}, ErrNotFound
	}
	if err != nil {
		return runDetail{}, err
	}
	out.DateFrom = web.Timestamp(dateFrom)
	out.DateTo = web.Timestamp(dateTo)
	out.CreatedAt = web.Timestamp(createdAt)
	if started != nil {
		v := web.Timestamp(*started)
		out.StartedAt = &v
	}
	if finished != nil {
		v := web.Timestamp(*finished)
		out.FinishedAt = &v
	}
	if len(snapshot) == 0 {
		snapshot = json.RawMessage(`{"strategy":{},"indicators":{}}`)
	}
	out.ParamsSnapshot = snapshot
	if out.Status == "pending" || out.Status == "running" {
		completed, total, stage := s.progress(ctx, runID)
		if total > 0 {
			out.ProgressCompleted = completed
			out.ProgressTotal = total
		}
		if stage != "" {
			out.Stage = &stage
		}
	}
	return out, nil
}

type SignalRow struct {
	ID             string        `json:"id"`
	Ordinal        int           `json:"ordinal"`
	Symbol         string        `json:"symbol"`
	Time           web.Timestamp `json:"time"`
	Side           string        `json:"side"`
	Action         string        `json:"action"`
	Qty            float64       `json:"qty"`
	Price          float64       `json:"price"`
	PositionSide   string        `json:"position_side"`
	PositionQty    float64       `json:"position_qty"`
	AvgPrice       float64       `json:"avg_price"`
	StopLoss       *float64      `json:"stop_loss"`
	TakeProfit     *float64      `json:"take_profit"`
	Commission     float64       `json:"commission"`
	RealizedPnl    float64       `json:"realized_pnl"`
	RealizedPnlPct float64       `json:"realized_pnl_pct"`
	Reason         string        `json:"reason"`
}

type EventFilter struct {
	Kinds    []string
	Side     string
	DateFrom *time.Time
	DateTo   *time.Time
	Cursor   int
	Limit    int
}

func (s *Service) loadEvents(ctx context.Context, runID uuid.UUID, f EventFilter) ([]map[string]any, int, *int, error) {
	if f.Limit <= 0 {
		f.Limit = 100
	}
	if f.Limit > 500 {
		f.Limit = 500
	}
	baseWhere := []string{"e.run_id = $1"}
	baseArgs := []any{runID}
	add := func(cond string, value any) {
		baseArgs = append(baseArgs, value)
		baseWhere = append(baseWhere, fmt.Sprintf(cond, len(baseArgs)))
	}
	if len(f.Kinds) > 0 {
		add("e.kind = ANY($%d)", f.Kinds)
	}
	if f.Side == "long" || f.Side == "short" {
		add("e.side = $%d", f.Side)
	}
	if f.DateFrom != nil {
		add("e.time >= $%d", *f.DateFrom)
	}
	if f.DateTo != nil {
		add("e.time <= $%d", *f.DateTo)
	}
	where := strings.Join(baseWhere, " AND ")
	var total int
	if err := s.pool.QueryRow(ctx, "SELECT count(*) FROM backtestthis.backtest_events e WHERE "+where, baseArgs...).Scan(&total); err != nil {
		return nil, 0, nil, err
	}
	queryArgs := append(append([]any{}, baseArgs...), f.Cursor, f.Limit+1)
	query := fmt.Sprintf(`SELECT e.ordinal, e.time, e.kind, e.is_marker, e.side, e.trade_ordinal,
		e.price, e.stop_loss, e.take_profit, e.qty, e.message, e.payload
		FROM backtestthis.backtest_events e WHERE %s AND e.ordinal > $%d ORDER BY e.ordinal ASC LIMIT $%d`,
		where, len(baseArgs)+1, len(baseArgs)+2)
	rows, err := s.pool.Query(ctx, query, queryArgs...)
	if err != nil {
		return nil, 0, nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	nextCursor := (*int)(nil)
	lastOrdinal := 0
	for rows.Next() {
		if len(items) >= f.Limit {
			v := lastOrdinal
			nextCursor = &v
			break
		}
		var ordinal int
		var at time.Time
		var kind, side, message string
		var isMarker bool
		var tradeOrdinal *int
		var price, stopLoss, takeProfit, qty *float64
		var payload json.RawMessage
		if err := rows.Scan(&ordinal, &at, &kind, &isMarker, &side, &tradeOrdinal,
			&price, &stopLoss, &takeProfit, &qty, &message, &payload); err != nil {
			return nil, 0, nil, err
		}
		if len(payload) == 0 {
			payload = json.RawMessage(`{}`)
		}
		lastOrdinal = ordinal
		items = append(items, map[string]any{
			"ordinal": ordinal, "time": web.Timestamp(at), "kind": kind, "is_marker": isMarker,
			"side": side, "trade_ordinal": tradeOrdinal, "message": message, "price": price,
			"stop_loss": stopLoss, "take_profit": takeProfit, "qty": qty, "payload": payload,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, nil, err
	}
	return items, total, nextCursor, nil
}

// Result builds the full report of a finished run.
func (s *Service) Result(ctx context.Context, actor auth.Actor, runID uuid.UUID) (map[string]any, error) {
	detail, err := s.Run(ctx, actor, runID)
	if err != nil {
		return nil, err
	}
	var kpis, equity, monthly, histogram, markers, segments, drawings json.RawMessage
	var markersTruncated, segmentsTruncated, drawingsTruncated bool
	err = s.pool.QueryRow(ctx, `
		SELECT kpis, equity, monthly_returns, pnl_histogram, markers, wave_segments,
		       markers_truncated, wave_segments_truncated, drawings, drawings_truncated
		FROM backtestthis.backtest_reports WHERE run_id = $1`, runID).Scan(
		&kpis, &equity, &monthly, &histogram, &markers, &segments,
		&markersTruncated, &segmentsTruncated, &drawings, &drawingsTruncated)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &ValidationError{"Результат прогона ещё не готов"}
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT ordinal, "time", side, action, qty, price, position_side, position_qty, avg_price,
		       stop_loss, take_profit, commission, realized_pnl, realized_pnl_pct, reason
		FROM backtestthis.backtest_signals WHERE run_id = $1 ORDER BY ordinal`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	signals := []SignalRow{}
	for rows.Next() {
		var sig SignalRow
		var at time.Time
		if err := rows.Scan(
			&sig.Ordinal, &at, &sig.Side, &sig.Action, &sig.Qty, &sig.Price,
			&sig.PositionSide, &sig.PositionQty, &sig.AvgPrice,
			&sig.StopLoss, &sig.TakeProfit, &sig.Commission,
			&sig.RealizedPnl, &sig.RealizedPnlPct, &sig.Reason,
		); err != nil {
			return nil, err
		}
		sig.Time = web.Timestamp(at)
		sig.Symbol = detail.Symbol
		sig.ID = fmt.Sprintf("%s-%d", runID.String()[:8], sig.Ordinal)
		signals = append(signals, sig)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	events, total, nextCursor, err := s.loadEvents(ctx, runID, EventFilter{Limit: 100})
	if err != nil {
		return nil, err
	}
	defaultJSON := func(raw json.RawMessage, fallback string) json.RawMessage {
		if len(raw) == 0 || string(raw) == "null" {
			return json.RawMessage(fallback)
		}
		return raw
	}
	return map[string]any{
		"run":                     detail,
		"kpis":                    defaultJSON(kpis, "{}"),
		"equity":                  defaultJSON(equity, "[]"),
		"signals":                 signals,
		"wave_segments":           defaultJSON(segments, "[]"),
		"wave_segments_truncated": segmentsTruncated,
		"drawings":                defaultJSON(drawings, "[]"),
		"drawings_truncated":      drawingsTruncated,
		"markers":                 defaultJSON(markers, "[]"),
		"markers_truncated":       markersTruncated,
		"events_page": map[string]any{
			"items": events, "total": total, "limit": 100, "next_cursor": nextCursor,
		},
		"monthly_returns": defaultJSON(monthly, "[]"),
		"pnl_histogram":   defaultJSON(histogram, "[]"),
	}, nil
}

// Events answers one page of the run event log.
func (s *Service) Events(ctx context.Context, actor auth.Actor, runID uuid.UUID, f EventFilter) (map[string]any, error) {
	if _, err := s.Run(ctx, actor, runID); err != nil {
		return nil, err
	}
	items, total, nextCursor, err := s.loadEvents(ctx, runID, f)
	if err != nil {
		return nil, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	return map[string]any{"items": items, "total": total, "limit": limit, "next_cursor": nextCursor}, nil
}

// Cancel cancels pending runs and signals running workers via Redis.
func (s *Service) Cancel(ctx context.Context, actor auth.Actor, runID, batchID *uuid.UUID) error {
	userID, err := actorUserID(actor)
	if err != nil {
		return err
	}
	if runID == nil && batchID == nil {
		return &ValidationError{"Нужен run_id или batch_id"}
	}
	where := "user_id = $1"
	args := []any{userID}
	if runID != nil {
		args = append(args, *runID)
		where += fmt.Sprintf(" AND id = $%d", len(args))
	}
	if batchID != nil {
		args = append(args, *batchID)
		where += fmt.Sprintf(" AND batch_id = $%d", len(args))
	}
	if _, err := s.pool.Exec(ctx, `UPDATE backtestthis.backtest_runs
		SET status = 'cancelled', finished_at = now(), lease_until = NULL
		WHERE `+where+` AND status = 'pending'`, args...); err != nil {
		return err
	}
	rows, err := s.pool.Query(ctx, `SELECT id FROM backtestthis.backtest_runs WHERE `+where+` AND status = 'running'`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if s.redis != nil {
		for _, id := range ids {
			_ = s.redis.Set(ctx, "backtestthis:bt:cancel:"+id.String(), "1", time.Hour).Err()
		}
	}
	return nil
}

// Delete removes one run and all dependent rows.
func (s *Service) Delete(ctx context.Context, actor auth.Actor, runID uuid.UUID) error {
	userID, err := actorUserID(actor)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM backtestthis.backtest_runs WHERE id = $1 AND user_id = $2`, runID, userID)
	return err
}

func handlerFail(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		web.Error(w, http.StatusUnprocessableEntity, validation.Detail)
	case errors.Is(err, ErrNotFound):
		web.Error(w, http.StatusNotFound, "Прогон не найден")
	case errors.Is(err, ErrForbidden):
		web.Error(w, http.StatusForbidden, "Нужна сессия пользователя")
	default:
		slog.Error("backtests request failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

func actorFrom(r *http.Request) (auth.Actor, bool) {
	return auth.ActorFromContext(r.Context())
}

// Start handles POST /api/StartBacktest.
func (h *Handlers) Start(w http.ResponseWriter, r *http.Request) {
	var in StartInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := actorFrom(r)
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	out, err := h.Svc.Start(r.Context(), actor, in)
	if err != nil {
		handlerFail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, out)
}

// FetchRuns handles GET /api/FetchBacktestRuns.
func (h *Handlers) FetchRuns(w http.ResponseWriter, r *http.Request) {
	actor, ok := actorFrom(r)
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	q := r.URL.Query()
	filter := ListFilter{VersionHash: q.Get("version_hash")}
	if id := q.Get("strategy_id"); id != "" {
		u, err := uuid.Parse(id)
		if err != nil {
			web.Error(w, http.StatusUnprocessableEntity, "Неверный strategy_id")
			return
		}
		filter.StrategyID = &u
	}
	if id := q.Get("batch_id"); id != "" {
		u, err := uuid.Parse(id)
		if err != nil {
			web.Error(w, http.StatusUnprocessableEntity, "Неверный batch_id")
			return
		}
		filter.BatchID = &u
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			web.Error(w, http.StatusUnprocessableEntity, "Неверный limit")
			return
		}
		filter.Limit = n
	}
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			web.Error(w, http.StatusUnprocessableEntity, "Неверный offset")
			return
		}
		filter.Offset = n
	}
	runs, err := h.Svc.List(r.Context(), actor, filter)
	if err != nil {
		handlerFail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

// FetchRun handles GET /api/FetchBacktestRun.
func (h *Handlers) FetchRun(w http.ResponseWriter, r *http.Request) {
	actor, ok := actorFrom(r)
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	id, err := uuid.Parse(r.URL.Query().Get("run_id"))
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, "Неверный run_id")
		return
	}
	detail, err := h.Svc.Run(r.Context(), actor, id)
	if err != nil {
		handlerFail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, detail)
}

// FetchResult handles GET /api/FetchBacktestResult.
func (h *Handlers) FetchResult(w http.ResponseWriter, r *http.Request) {
	actor, ok := actorFrom(r)
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	id, err := uuid.Parse(r.URL.Query().Get("run_id"))
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, "Неверный run_id")
		return
	}
	result, err := h.Svc.Result(r.Context(), actor, id)
	if err != nil {
		handlerFail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, result)
}

// FetchEvents handles GET /api/FetchBacktestEvents.
func (h *Handlers) FetchEvents(w http.ResponseWriter, r *http.Request) {
	actor, ok := actorFrom(r)
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	q := r.URL.Query()
	id, err := uuid.Parse(q.Get("run_id"))
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, "Неверный run_id")
		return
	}
	filter := EventFilter{Kinds: q["kind"], Side: q.Get("side"), Limit: 100}
	if v := q.Get("cursor"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			web.Error(w, http.StatusUnprocessableEntity, "Неверный cursor")
			return
		}
		filter.Cursor = n
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			web.Error(w, http.StatusUnprocessableEntity, "Неверный limit")
			return
		}
		filter.Limit = n
	}
	if v := q.Get("date_from"); v != "" {
		t, err := parseBound(v, false)
		if err != nil {
			handlerFail(w, err)
			return
		}
		filter.DateFrom = &t
	}
	if v := q.Get("date_to"); v != "" {
		t, err := parseBound(v, true)
		if err != nil {
			handlerFail(w, err)
			return
		}
		filter.DateTo = &t
	}
	page, err := h.Svc.Events(r.Context(), actor, id, filter)
	if err != nil {
		handlerFail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, page)
}

// Cancel handles POST /api/CancelBacktest.
func (h *Handlers) Cancel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RunID   *uuid.UUID `json:"run_id" presence:"optional"`
		BatchID *uuid.UUID `json:"batch_id" presence:"optional"`
	}
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := actorFrom(r)
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	if err := h.Svc.Cancel(r.Context(), actor, in.RunID, in.BatchID); err != nil {
		handlerFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Delete handles POST /api/DeleteBacktestRun.
func (h *Handlers) Delete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RunID uuid.UUID `json:"run_id"`
	}
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := actorFrom(r)
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	if err := h.Svc.Delete(r.Context(), actor, in.RunID); err != nil {
		handlerFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var _ = sha256.Sum256
var _ = hex.EncodeToString
