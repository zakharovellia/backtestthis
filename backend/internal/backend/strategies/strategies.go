// Package strategies implements the strategy bank, version source storage,
// and AI draft generation through code418.
package strategies

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

var (
	ErrNotFound      = errors.New("strategy not found")
	ErrForbidden     = errors.New("session required")
	ErrNotConfigured = errors.New("code418 is not configured")
)

// ValidationError carries a Russian 422 detail.
type ValidationError struct{ Detail string }

func (e *ValidationError) Error() string { return e.Detail }

// Handlers serves strategy endpoints.
type Handlers struct {
	Svc *Service
}

// Code418Config holds the agent coordinator client settings.
type Code418Config struct {
	URL   string
	Token string
	Repo  string
}

// Service owns strategy CRUD and generation tasks.
type Service struct {
	pool    *pgxpool.Pool
	code418 Code418Config
	http    *http.Client
}

// NewService builds the strategy service.
func NewService(pool *pgxpool.Pool, cfg Code418Config) *Service {
	if cfg.Repo == "" {
		cfg.Repo = "backtestthis"
	}
	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	return &Service{pool: pool, code418: cfg, http: &http.Client{Timeout: 15 * time.Second}}
}

func nativeIndicator(code string) bool {
	switch code {
	case "sma", "ema", "smma", "wma", "rsi", "macd", "bollinger", "atr", "williams_r",
		"stochastic", "cci", "mfi", "obv", "session_vwap", "vwap", "swings", "donchian",
		"keltner", "adx", "supertrend":
		return true
	}
	return false
}

type StrategyView struct {
	ID                uuid.UUID `json:"id"`
	Name              string    `json:"name"`
	Description       string    `json:"description"`
	Classname         *string   `json:"classname"`
	Owner             *string   `json:"owner"`
	IsPublic          bool      `json:"is_public"`
	ActiveVersionHash *string   `json:"active_version_hash"`
	IsLiveTradingOn   bool      `json:"islivetradingon"`
	IsExecutionOn     bool      `json:"isexecutionon"`
	IsActive          bool      `json:"isactive"`
}

type VersionSummary struct {
	VersionHash string        `json:"version_hash"`
	StrategyID  *uuid.UUID    `json:"strategy_id"`
	CreatedAt   web.Timestamp `json:"created_at"`
	Timeframes  []string      `json:"timeframes"`
	IsActive    bool          `json:"is_active"`
}

type IndicatorManifest struct {
	Alias         string           `json:"alias"`
	IndicatorKind string           `json:"indicator_kind"`
	Indicator     string           `json:"indicator"`
	Name          string           `json:"name"`
	Params        map[string]any   `json:"params"`
	ParamsSchema  []map[string]any `json:"params_schema"`
	Ordinal       int              `json:"ordinal"`
}

type VersionView struct {
	VersionHash    string              `json:"version_hash"`
	StrategyID     *uuid.UUID          `json:"strategy_id"`
	Source         *string             `json:"source"`
	Language       string              `json:"language"`
	Timeframes     []string            `json:"timeframes"`
	WarmupBars     int                 `json:"warmup_bars"`
	StrategySchema json.RawMessage     `json:"strategy_schema"`
	ParamsSchema   map[string]any      `json:"params_schema"`
	Indicators     []IndicatorManifest `json:"indicators"`
	CreatedAt      web.Timestamp       `json:"created_at"`
	IsActive       bool                `json:"is_active"`
}

type CreateIndicatorInput struct {
	Alias     string         `json:"alias"`
	Indicator string         `json:"indicator"`
	Params    map[string]any `json:"params" presence:"optional"`
	Ordinal   int            `json:"ordinal" presence:"optional"`
}

type CreateVersionInput struct {
	Source               string                 `json:"source"`
	Timeframes           []string               `json:"timeframes"`
	StrategyParamsSchema []map[string]any       `json:"strategy_params_schema" presence:"optional"`
	Indicators           []CreateIndicatorInput `json:"indicators" presence:"optional"`
	WarmupBars           int                    `json:"warmup_bars" presence:"optional"`
}

type CreateStrategyInput struct {
	Name           string             `json:"name"`
	Description    string             `json:"description" presence:"optional"`
	IsPublic       bool               `json:"is_public" presence:"optional"`
	InitialVersion CreateVersionInput `json:"initial_version"`
}

type UpdateStrategyInput struct {
	ID          uuid.UUID `json:"id"`
	Name        *string   `json:"name" presence:"optional"`
	Description *string   `json:"description" presence:"optional"`
	IsPublic    *bool     `json:"is_public" presence:"optional"`
}

func sessionUser(actor auth.Actor) (auth.User, error) {
	if actor.Kind != auth.KindSession || actor.User == nil {
		return auth.User{}, ErrForbidden
	}
	return *actor.User, nil
}

func (s *Service) List(ctx context.Context, actor auth.Actor) ([]StrategyView, error) {
	var userID *uuid.UUID
	includeAll := false
	if actor.Kind == auth.KindSession && actor.User != nil {
		id := actor.User.ID
		userID = &id
		includeAll = actor.User.Role == "admin"
	}
	rows, err := s.pool.Query(ctx, `
		SELECT s.id, s.name, s.description, s.owner_user_id, s.is_public, s.active_version_hash,
		       s.is_active, u.login,
		       EXISTS(SELECT 1 FROM backtestthis.strategy_runtime sr WHERE sr.strategy_id = s.id AND sr.status = 'running') AS live,
		       EXISTS(SELECT 1 FROM backtestthis.strategy_runtime sr WHERE sr.strategy_id = s.id AND sr.status = 'running' AND sr.execution_mode = 'autopilot') AS exec
		FROM backtestthis.strategies s
		LEFT JOIN backtestthis.users u ON u.id = s.owner_user_id
		WHERE s.is_active AND ($1::uuid IS NULL OR s.owner_user_id = $1 OR s.is_public OR $2::bool)
		ORDER BY s.created_at DESC, s.name`, userID, includeAll)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StrategyView{}
	for rows.Next() {
		var v StrategyView
		var ownerID *uuid.UUID
		var login *string
		if err := rows.Scan(&v.ID, &v.Name, &v.Description, &ownerID, &v.IsPublic,
			&v.ActiveVersionHash, &v.IsActive, &login, &v.IsLiveTradingOn, &v.IsExecutionOn); err != nil {
			return nil, err
		}
		v.Owner = login
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Service) Versions(ctx context.Context, actor auth.Actor, strategyID uuid.UUID) ([]VersionSummary, error) {
	var active *string
	err := s.pool.QueryRow(ctx, `SELECT active_version_hash FROM backtestthis.strategies WHERE id = $1`, strategyID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT version_hash, strategy_id, created_at, timeframes
		FROM backtestthis.strategy_versions WHERE strategy_id = $1 ORDER BY created_at DESC`, strategyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VersionSummary{}
	for rows.Next() {
		var v VersionSummary
		var created time.Time
		if err := rows.Scan(&v.VersionHash, &v.StrategyID, &created, &v.Timeframes); err != nil {
			return nil, err
		}
		v.CreatedAt = web.Timestamp(created)
		v.IsActive = active != nil && *active == v.VersionHash
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Service) Version(ctx context.Context, actor auth.Actor, hash string) (VersionView, error) {
	var v VersionView
	var created time.Time
	var source *string
	var paramsRaw, manifestRaw json.RawMessage
	var active *string
	var warmup int
	err := s.pool.QueryRow(ctx, `
		SELECT sv.version_hash, sv.strategy_id, sv.source, sv.language, sv.timeframes,
		       sv.warmup_bars, sv.params_schema, sv.indicators_manifest, sv.created_at,
		       s.active_version_hash
		FROM backtestthis.strategy_versions sv
		JOIN backtestthis.strategies s ON s.id = sv.strategy_id
		WHERE sv.version_hash = $1`, hash).Scan(
		&v.VersionHash, &v.StrategyID, &source, &v.Language, &v.Timeframes,
		&warmup, &paramsRaw, &manifestRaw, &created, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return VersionView{}, ErrNotFound
	}
	if err != nil {
		return VersionView{}, err
	}
	v.Source = source
	v.WarmupBars = warmup
	v.CreatedAt = web.Timestamp(created)
	v.IsActive = active != nil && *active == hash
	v.StrategySchema = json.RawMessage("[]")
	v.ParamsSchema = map[string]any{"strategy": []any{}}
	if len(paramsRaw) > 0 {
		var schema map[string]any
		if err := json.Unmarshal(paramsRaw, &schema); err == nil {
			if arr, ok := schema["strategy"]; ok {
				v.ParamsSchema = schema
				if b, err := json.Marshal(arr); err == nil {
					v.StrategySchema = b
				}
			} else if arr, ok := paramsRawArray(paramsRaw); ok {
				v.ParamsSchema = map[string]any{"strategy": arr}
				if b, err := json.Marshal(arr); err == nil {
					v.StrategySchema = b
				}
			}
		}
	}
	v.Indicators = []IndicatorManifest{}
	if len(manifestRaw) > 0 {
		_ = json.Unmarshal(manifestRaw, &v.Indicators)
		if v.Indicators == nil {
			v.Indicators = []IndicatorManifest{}
		}
	}
	return v, nil
}

func paramsRawArray(raw json.RawMessage) ([]any, bool) {
	var arr []any
	if err := json.Unmarshal(raw, &arr); err == nil {
		return arr, true
	}
	return nil, false
}

func (s *Service) Indicators(ctx context.Context, actor auth.Actor, hash string) ([]IndicatorManifest, error) {
	v, err := s.Version(ctx, actor, hash)
	if err != nil {
		return nil, err
	}
	return v.Indicators, nil
}

func (s *Service) Create(ctx context.Context, actor auth.Actor, in CreateStrategyInput) (StrategyView, error) {
	user, err := sessionUser(actor)
	if err != nil {
		return StrategyView{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 120 {
		return StrategyView{}, &ValidationError{"Имя стратегии должно быть от 1 до 120 символов"}
	}
	if strings.TrimSpace(in.InitialVersion.Source) == "" {
		return StrategyView{}, &ValidationError{"Исходный код стратегии не может быть пустым"}
	}
	if len(in.InitialVersion.Timeframes) == 0 {
		return StrategyView{}, &ValidationError{"Укажите хотя бы один таймфрейм"}
	}
	indicators := make([]IndicatorManifest, 0, len(in.InitialVersion.Indicators))
	for i, item := range in.InitialVersion.Indicators {
		ordinal := item.Ordinal
		if ordinal == 0 {
			ordinal = i + 1
		}
		params := item.Params
		if params == nil {
			params = map[string]any{}
		}
		kind := "user"
		if nativeIndicator(item.Indicator) {
			kind = "system"
		}
		indicators = append(indicators, IndicatorManifest{
			Alias: item.Alias, IndicatorKind: kind, Indicator: item.Indicator,
			Name: item.Indicator, Params: params, ParamsSchema: []map[string]any{}, Ordinal: ordinal,
		})
	}
	schemaArray := in.InitialVersion.StrategyParamsSchema
	if schemaArray == nil {
		schemaArray = []map[string]any{}
	}
	paramsSchema, _ := json.Marshal(map[string]any{"strategy": schemaArray})
	manifestJSON, _ := json.Marshal(indicators)
	strategyID := uuid.New()
	versionHash := hashVersion(strategyID, in.InitialVersion.Source, in.InitialVersion.Timeframes, paramsSchema, manifestJSON, in.InitialVersion.WarmupBars)
	public := in.IsPublic
	desc := in.Description
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return StrategyView{}, err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `
		INSERT INTO backtestthis.strategies (id, name, description, owner_user_id, is_public)
		VALUES ($1, $2, $3, $4, $5)`, strategyID, name, desc, user.ID, public)
	if err != nil {
		return StrategyView{}, err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO backtestthis.strategy_versions
			(version_hash, strategy_id, source, language, timeframes, warmup_bars, params_schema, indicators_manifest)
		VALUES ($1, $2, $3, 'luau', $4, $5, $6, $7)`,
		versionHash, strategyID, in.InitialVersion.Source, in.InitialVersion.Timeframes,
		in.InitialVersion.WarmupBars, json.RawMessage(paramsSchema), json.RawMessage(manifestJSON))
	if err != nil {
		return StrategyView{}, err
	}
	_, err = tx.Exec(ctx, `UPDATE backtestthis.strategies SET active_version_hash = $2 WHERE id = $1`, strategyID, versionHash)
	if err != nil {
		return StrategyView{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return StrategyView{}, err
	}
	login := user.Login
	return StrategyView{
		ID: strategyID, Name: name, Description: desc, Owner: &login, IsPublic: public,
		ActiveVersionHash: &versionHash, IsActive: true,
	}, nil
}

func hashVersion(id uuid.UUID, source string, timeframes []string, paramsSchema, manifest []byte, warmup int) string {
	h := sha256.New()
	h.Write([]byte(id.String()))
	h.Write([]byte{0})
	h.Write([]byte(source))
	h.Write([]byte{0})
	h.Write([]byte(strings.Join(timeframes, ",")))
	h.Write([]byte{0})
	h.Write(paramsSchema)
	h.Write([]byte{0})
	h.Write(manifest)
	h.Write([]byte(fmt.Sprintf("%d", warmup)))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Service) Update(ctx context.Context, actor auth.Actor, in UpdateStrategyInput) (StrategyView, error) {
	user, err := sessionUser(actor)
	if err != nil {
		return StrategyView{}, err
	}
	var owner *uuid.UUID
	var view StrategyView
	err = s.pool.QueryRow(ctx, `SELECT owner_user_id, name, description, is_public, active_version_hash, is_active FROM backtestthis.strategies WHERE id = $1`, in.ID).
		Scan(&owner, &view.Name, &view.Description, &view.IsPublic, &view.ActiveVersionHash, &view.IsActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return StrategyView{}, ErrNotFound
	}
	if err != nil {
		return StrategyView{}, err
	}
	if owner == nil || (*owner != user.ID && user.Role != "admin") {
		return StrategyView{}, ErrNotFound
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" || len([]rune(name)) > 120 {
			return StrategyView{}, &ValidationError{"Имя стратегии должно быть от 1 до 120 символов"}
		}
		view.Name = name
	}
	if in.Description != nil {
		view.Description = *in.Description
	}
	if in.IsPublic != nil {
		view.IsPublic = *in.IsPublic
	}
	_, err = s.pool.Exec(ctx, `UPDATE backtestthis.strategies SET name=$2, description=$3, is_public=$4, updated_at=now() WHERE id=$1`,
		in.ID, view.Name, view.Description, view.IsPublic)
	if err != nil {
		return StrategyView{}, err
	}
	view.ID = in.ID
	login := user.Login
	view.Owner = &login
	return view, nil
}

func (s *Service) Delete(ctx context.Context, actor auth.Actor, id uuid.UUID) error {
	user, err := sessionUser(actor)
	if err != nil {
		return err
	}
	query := `DELETE FROM backtestthis.strategies WHERE id = $1 AND owner_user_id = $2`
	args := []any{id, user.ID}
	if user.Role == "admin" {
		query = `DELETE FROM backtestthis.strategies WHERE id = $1`
		args = []any{id}
	}
	_, err = s.pool.Exec(ctx, query, args...)
	return err
}

// ---- generation

type Generation struct {
	TaskID      uuid.UUID       `json:"task_id"`
	Status      string          `json:"status"`
	Attempt     int             `json:"attempt"`
	MaxAttempts int             `json:"max_attempts"`
	Draft       json.RawMessage `json:"draft"`
	Error       json.RawMessage `json:"error"`
	CreatedAt   web.Timestamp   `json:"created_at"`
	ExpiresAt   web.Timestamp   `json:"expires_at"`
}

type GenerateInput struct {
	Prompt     string  `json:"prompt"`
	StrategyID *string `json:"strategy_id" presence:"optional"`
	Symbol     *string `json:"symbol" presence:"optional"`
	Timeframe  *string `json:"timeframe" presence:"optional"`
}

func (s *Service) code418Ready() bool {
	return s.code418.URL != "" && s.code418.Token != ""
}

func (s *Service) code418Do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	if !s.code418Ready() {
		return 0, nil, ErrNotConfigured
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.code418.URL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.code418.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, data, nil
}

func generationPrompt(prompt string) string {
	return fmt.Sprintf(`Ты создаёшь торговую стратегию для платформы backtestthis на языке Luau.

Идея пользователя:
%s

Требования к коду:
1. Модуль возвращает таблицу M с полями M.meta, M.init(ctx) и M.on_bar(state, bar, ctx).
2. В M.meta укажи name, description, timeframes и params (массив {name,type,default,min,max}).
3. В M.init(ctx) запроси индикаторы через ctx.indicator(code, params, opts) (доступны стандартные: sma, ema, rsi, macd, bollinger, atr, donchian, adx, stochastic, williams_r, cci, mfi, obv, session_vwap, swings, keltner, supertrend).
4. В on_bar используй ctx:position(), ctx:enter_market/order_stop/order_limit/exit_market/move_sl_be/move_stop.
5. В конце своего отчёта верни строго один JSON-блок в fenced-блоке json со схемой:
{"name":"...","description":"...","source":"<полный Luau код>","timeframes":["H1"],"warmup_bars":50,"strategy_params_schema":[],"indicators":[],"smoke_summary":{}}
`, prompt)
}

type code418Task struct {
	Key        string `json:"key"`
	State      string `json:"state"`
	Attempts   int    `json:"attempts"`
	LastReport string `json:"last_report"`
}

func extractDraft(report string) (json.RawMessage, error) {
	candidates := []string{}
	if idx := strings.Index(report, "```json"); idx >= 0 {
		rest := report[idx+7:]
		if end := strings.Index(rest, "```"); end >= 0 {
			candidates = append(candidates, strings.TrimSpace(rest[:end]))
		}
	}
	if start := strings.Index(report, "{"); start >= 0 {
		if end := strings.LastIndex(report, "}"); end > start {
			candidates = append(candidates, report[start:end+1])
		}
	}
	for _, candidate := range candidates {
		var obj map[string]any
		if err := json.Unmarshal([]byte(candidate), &obj); err != nil {
			continue
		}
		if _, ok := obj["source"].(string); !ok {
			continue
		}
		normalized := map[string]any{
			"name":                   stringOr(obj["name"], "AI Strategy"),
			"description":            stringOr(obj["description"], ""),
			"source":                 stringOr(obj["source"], ""),
			"timeframes":             obj["timeframes"],
			"warmup_bars":            obj["warmup_bars"],
			"strategy_params_schema": obj["strategy_params_schema"],
			"indicators":             obj["indicators"],
			"smoke_summary":          obj["smoke_summary"],
		}
		if normalized["timeframes"] == nil {
			normalized["timeframes"] = []string{"H1"}
		}
		if normalized["strategy_params_schema"] == nil {
			normalized["strategy_params_schema"] = []any{}
		}
		if normalized["indicators"] == nil {
			normalized["indicators"] = []any{}
		}
		data, err := json.Marshal(normalized)
		if err == nil {
			return data, nil
		}
	}
	return nil, errors.New("агент не вернул JSON-блок с полем source")
}

func stringOr(v any, fallback string) string {
	if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}

func (s *Service) Generate(ctx context.Context, actor auth.Actor, in GenerateInput) (map[string]any, error) {
	user, err := sessionUser(actor)
	if err != nil {
		return nil, err
	}
	prompt := strings.TrimSpace(in.Prompt)
	if len([]rune(prompt)) < 10 || len([]rune(prompt)) > 8000 {
		return nil, &ValidationError{"Описание стратегии должно быть от 10 до 8000 символов"}
	}
	if !s.code418Ready() {
		return nil, ErrNotConfigured
	}
	var strategyID *uuid.UUID
	if in.StrategyID != nil && *in.StrategyID != "" {
		if id, err := uuid.Parse(*in.StrategyID); err == nil {
			strategyID = &id
		}
	}
	taskID := uuid.New()
	expires := time.Now().UTC().Add(time.Hour)
	_, err = s.pool.Exec(ctx, `
		INSERT INTO backtestthis.strategy_generations
			(task_id, user_id, strategy_id, symbol, timeframe, prompt, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'pending', $7)`,
		taskID, user.ID, strategyID, in.Symbol, in.Timeframe, prompt, expires)
	if err != nil {
		return nil, err
	}
	title := "Strategy draft: " + truncateRunes(prompt, 60)
	body := generationPrompt(prompt)
	status, data, err := s.code418Do(ctx, http.MethodPost, "/api/tasks", map[string]any{
		"repo":        s.code418.Repo,
		"title":       title,
		"body":        body,
		"priority":    2,
		"external_id": "bt-strategy-" + taskID.String(),
	})
	if err != nil || status < 200 || status >= 300 {
		detail := fmt.Sprintf("code418 недоступен: %v", err)
		if err == nil {
			detail = fmt.Sprintf("code418 ответил %d: %s", status, truncateRunes(string(data), 300))
		}
		errPayload, _ := json.Marshal(map[string]any{"kind": "code418", "detail": detail})
		_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.strategy_generations SET status='error', error=$2, updated_at=now() WHERE task_id=$1`, taskID, errPayload)
		return map[string]any{"task_id": taskID, "status": "error", "expires_at": web.Timestamp(expires)}, nil
	}
	var task code418Task
	_ = json.Unmarshal(data, &task)
	stageStatus := "running"
	if task.Key == "" {
		stageStatus = "pending"
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE backtestthis.strategy_generations
		SET external_task_key = $2, status = $3, updated_at = now() WHERE task_id = $1`,
		taskID, nullIfEmpty(task.Key), stageStatus)
	if err != nil {
		return nil, err
	}
	return map[string]any{"task_id": taskID, "status": stageStatus, "expires_at": web.Timestamp(expires)}, nil
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func (s *Service) FetchGeneration(ctx context.Context, actor auth.Actor, taskID uuid.UUID) (Generation, error) {
	user, err := sessionUser(actor)
	if err != nil {
		return Generation{}, err
	}
	var g Generation
	var externalKey *string
	var draft, errPayload json.RawMessage
	var created, expires time.Time
	err = s.pool.QueryRow(ctx, `
		SELECT task_id, status, attempt, max_attempts, draft, error, created_at, expires_at, external_task_key
		FROM backtestthis.strategy_generations WHERE task_id = $1 AND user_id = $2`, taskID, user.ID).Scan(
		&g.TaskID, &g.Status, &g.Attempt, &g.MaxAttempts, &draft, &errPayload, &created, &expires, &externalKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return Generation{}, ErrNotFound
	}
	if err != nil {
		return Generation{}, err
	}
	g.CreatedAt = web.Timestamp(created)
	g.ExpiresAt = web.Timestamp(expires)
	if (g.Status == "pending" || g.Status == "running") && externalKey != nil && *externalKey != "" && s.code418Ready() {
		status, data, err := s.code418Do(ctx, http.MethodGet, "/api/tasks/"+*externalKey, nil)
		if err == nil && status >= 200 && status < 300 {
			var task code418Task
			if json.Unmarshal(data, &task) == nil {
				if task.Attempts > g.Attempt {
					g.Attempt = task.Attempts
				}
				switch task.State {
				case "queued", "running", "review", "gate", "split":
					g.Status = "running"
				case "failed", "aborted":
					g.Status = "error"
					errPayload, _ = json.Marshal(map[string]any{"kind": "code418", "detail": truncateRunes(task.LastReport, 1000)})
				case "merged":
					if parsed, parseErr := extractDraft(task.LastReport); parseErr == nil {
						g.Status = "done"
						draft = parsed
						errPayload = nil
					} else {
						g.Status = "error"
						errPayload, _ = json.Marshal(map[string]any{"kind": "draft_parse", "detail": parseErr.Error()})
					}
				}
				_, _ = s.pool.Exec(ctx, `
					UPDATE backtestthis.strategy_generations
					SET status=$2, attempt=$3, draft=$4, error=$5, updated_at=now()
					WHERE task_id=$1`, taskID, g.Status, g.Attempt, draft, errPayload)
			}
		}
	}
	if len(draft) == 0 || string(draft) == "null" {
		g.Draft = nil
	} else {
		g.Draft = draft
	}
	if len(errPayload) == 0 || string(errPayload) == "null" {
		g.Error = nil
	} else {
		g.Error = errPayload
	}
	return g, nil
}

func (s *Service) CancelGeneration(ctx context.Context, actor auth.Actor, taskID uuid.UUID) error {
	user, err := sessionUser(actor)
	if err != nil {
		return err
	}
	var externalKey *string
	err = s.pool.QueryRow(ctx, `SELECT external_task_key FROM backtestthis.strategy_generations WHERE task_id=$1 AND user_id=$2`, taskID, user.ID).Scan(&externalKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.strategy_generations SET status='cancelled', updated_at=now() WHERE task_id=$1`, taskID)
	if externalKey != nil && *externalKey != "" && s.code418Ready() {
		_, _, _ = s.code418Do(ctx, http.MethodPost, "/api/tasks/"+*externalKey+"/cancel", nil)
	}
	return nil
}

func fail(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		web.Error(w, http.StatusUnprocessableEntity, validation.Detail)
	case errors.Is(err, ErrNotFound):
		web.Error(w, http.StatusNotFound, "Стратегия не найдена")
	case errors.Is(err, ErrForbidden):
		web.Error(w, http.StatusForbidden, "Нужна сессия пользователя")
	case errors.Is(err, ErrNotConfigured):
		web.Error(w, http.StatusServiceUnavailable, "Генерация стратегий не настроена (CODE418_URL/CODE418_TOKEN)")
	default:
		slog.Error("strategies request failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

// FetchStrategies handles GET /api/FetchStrategies.
func (h *Handlers) FetchStrategies(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	list, err := h.Svc.List(r.Context(), actor)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, map[string]any{"strategies": list})
}

// FetchVersions handles GET /api/FetchStrategyVersions.
func (h *Handlers) FetchVersions(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	id, err := uuid.Parse(r.URL.Query().Get("strategy_id"))
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, "Неверный strategy_id")
		return
	}
	list, err := h.Svc.Versions(r.Context(), actor, id)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, map[string]any{"versions": list})
}

// FetchVersion handles GET /api/FetchStrategyVersion.
func (h *Handlers) FetchVersion(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	hash := r.URL.Query().Get("version_hash")
	if hash == "" {
		web.Error(w, http.StatusUnprocessableEntity, "Не указан version_hash")
		return
	}
	v, err := h.Svc.Version(r.Context(), actor, hash)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, v)
}

// FetchIndicators handles GET /api/FetchStrategyIndicators.
func (h *Handlers) FetchIndicators(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	hash := r.URL.Query().Get("version_hash")
	if hash == "" {
		web.Error(w, http.StatusUnprocessableEntity, "Не указан version_hash")
		return
	}
	list, err := h.Svc.Indicators(r.Context(), actor, hash)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, map[string]any{"indicators": list})
}

// Create handles POST /api/CreateStrategy.
func (h *Handlers) Create(w http.ResponseWriter, r *http.Request) {
	var in CreateStrategyInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	v, err := h.Svc.Create(r.Context(), actor, in)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, v)
}

// Update handles PUT /api/UpdateStrategy.
func (h *Handlers) Update(w http.ResponseWriter, r *http.Request) {
	var in UpdateStrategyInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	v, err := h.Svc.Update(r.Context(), actor, in)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, v)
}

// Delete handles POST /api/DeleteStrategy.
func (h *Handlers) Delete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	if err := h.Svc.Delete(r.Context(), actor, in.ID); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Generate handles POST /api/GenerateStrategy.
func (h *Handlers) Generate(w http.ResponseWriter, r *http.Request) {
	var in GenerateInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	out, err := h.Svc.Generate(r.Context(), actor, in)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, out)
}

// FetchGeneration handles GET /api/FetchStrategyGeneration.
func (h *Handlers) FetchGeneration(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	id, err := uuid.Parse(r.URL.Query().Get("task_id"))
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, "Неверный task_id")
		return
	}
	g, err := h.Svc.FetchGeneration(r.Context(), actor, id)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, g)
}

// CancelGeneration handles POST /api/CancelStrategyGeneration.
func (h *Handlers) CancelGeneration(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TaskID uuid.UUID `json:"task_id"`
	}
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	if err := h.Svc.CancelGeneration(r.Context(), actor, in.TaskID); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
