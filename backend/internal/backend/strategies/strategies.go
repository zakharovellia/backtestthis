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
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicators"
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
	URL      string
	Token    string
	Repo     string
	ReposDir string
}

// Service owns strategy CRUD and generation tasks.
type Service struct {
	pool       *pgxpool.Pool
	indicators *indicators.Store
	code418    Code418Config
	reposDir   string
	http       *http.Client
}

// NewService builds the strategy service.
func NewService(pool *pgxpool.Pool, cfg Code418Config) *Service {
	if cfg.Repo == "" {
		cfg.Repo = "backtestthis"
	}
	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	return &Service{
		pool:       pool,
		indicators: indicators.NewStore(pool),
		code418:    cfg,
		reposDir:   cfg.ReposDir,
		http:       &http.Client{Timeout: 15 * time.Second},
	}
}

func nativeIndicator(code string) bool {
	switch code {
	case "sma", "ema", "wma", "rma", "dema", "tema", "vwap", "bbands", "donchian",
		"sar", "supertrend", "rsi", "macd", "atr", "adx", "cci", "mfi", "obv",
		"stoch", "willr", "aroon", "roc", "mom",
		// Legacy aliases kept for older manifests.
		"smma", "bollinger", "williams_r", "stochastic", "session_vwap", "keltner", "swings":
		return true
	}
	return false
}

type StrategyView struct {
	ID                uuid.UUID  `json:"id"`
	Name              string     `json:"name"`
	Description       string     `json:"description"`
	Classname         *string    `json:"classname"`
	Owner             *string    `json:"owner"`
	IsPublic          bool       `json:"is_public"`
	ActiveVersionHash *string    `json:"active_version_hash"`
	IsLiveTradingOn   bool       `json:"islivetradingon"`
	IsExecutionOn     bool       `json:"isexecutionon"`
	IsActive          bool       `json:"isactive"`
	GenerationStatus  *string    `json:"generation_status"`
	GenerationTaskID  *uuid.UUID `json:"generation_task_id"`
}

type VersionSummary struct {
	VersionHash string        `json:"version_hash"`
	StrategyID  *uuid.UUID    `json:"strategy_id"`
	CreatedAt   web.Timestamp `json:"created_at"`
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

type CreateStrategyVersionInput struct {
	StrategyID           uuid.UUID              `json:"strategy_id"`
	Source               string                 `json:"source"`
	StrategyParamsSchema []map[string]any       `json:"strategy_params_schema" presence:"optional"`
	Indicators           []CreateIndicatorInput `json:"indicators" presence:"optional"`
	WarmupBars           *int                   `json:"warmup_bars" presence:"optional"`
	Activate             *bool                  `json:"activate" presence:"optional"`
	Name                 *string                `json:"name" presence:"optional"`
	Description          *string                `json:"description" presence:"optional"`
}

type ActivateStrategyVersionInput struct {
	StrategyID  uuid.UUID `json:"strategy_id"`
	VersionHash string    `json:"version_hash"`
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
	if userID != nil {
		s.syncActiveGenerations(ctx, *userID)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT s.id, s.name, s.description, s.owner_user_id, s.is_public, s.active_version_hash,
		       s.is_active, u.login,
		       EXISTS(SELECT 1 FROM backtestthis.strategy_runtime sr WHERE sr.strategy_id = s.id AND sr.status = 'running') AS live,
		       EXISTS(SELECT 1 FROM backtestthis.strategy_runtime sr WHERE sr.strategy_id = s.id AND sr.status = 'running' AND sr.execution_mode = 'autopilot') AS exec,
		       gen.status AS gen_status,
		       gen.task_id AS gen_task_id
		FROM backtestthis.strategies s
		LEFT JOIN backtestthis.users u ON u.id = s.owner_user_id
		LEFT JOIN LATERAL (
			SELECT g.status, g.task_id
			FROM backtestthis.strategy_generations g
			WHERE g.strategy_id = s.id AND g.status IN ('pending', 'running', 'done')
			ORDER BY CASE WHEN g.status IN ('pending', 'running') THEN 0 ELSE 1 END, g.updated_at DESC
			LIMIT 1
		) gen ON true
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
		var genStatus *string
		var genTaskID *uuid.UUID
		if err := rows.Scan(&v.ID, &v.Name, &v.Description, &ownerID, &v.IsPublic,
			&v.ActiveVersionHash, &v.IsActive, &login, &v.IsLiveTradingOn, &v.IsExecutionOn, &genStatus, &genTaskID); err != nil {
			return nil, err
		}
		v.Owner = login
		if genStatus != nil {
			switch *genStatus {
			case "pending", "running":
				status := "implementing"
				v.GenerationStatus = &status
				v.GenerationTaskID = genTaskID
			case "done":
				status := "implemented"
				v.GenerationStatus = &status
			}
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Show in-flight and cancelled generations as cards in the strategy bank.
	genRows, err := s.pool.Query(ctx, `
		SELECT g.task_id, g.prompt, g.status, g.draft, g.created_at, u.login
		FROM backtestthis.strategy_generations g
		JOIN backtestthis.users u ON u.id = g.user_id
		WHERE ($1::uuid IS NULL OR g.user_id = $1 OR $2::bool)
		  AND g.strategy_id IS NULL
		  AND g.status IN ('pending', 'running', 'cancelled', 'error')
		ORDER BY g.created_at DESC
		LIMIT 30`, userID, includeAll)
	if err == nil {
		defer genRows.Close()
		pseudo := []StrategyView{}
		for genRows.Next() {
			var taskID uuid.UUID
			var prompt, status string
			var draft json.RawMessage
			var created time.Time
			var login *string
			if err := genRows.Scan(&taskID, &prompt, &status, &draft, &created, &login); err != nil {
				continue
			}
			var genStatus string
			switch status {
			case "pending", "running":
				genStatus = "implementing"
			case "cancelled":
				genStatus = "cancelled"
			default:
				genStatus = "failed"
			}
			name := firstLine(prompt, 80)
			desc := strings.TrimSpace(prompt)
			if len([]rune(desc)) > 240 {
				desc = truncateRunes(desc, 240)
			}
			if len(draft) > 0 && string(draft) != "null" {
				var obj map[string]any
				if json.Unmarshal(draft, &obj) == nil {
					if n, ok := obj["name"].(string); ok && strings.TrimSpace(n) != "" {
						name = n
					}
				}
			}
			pseudo = append(pseudo, StrategyView{
				ID: taskID, Name: name, Description: desc, Owner: login,
				IsActive: false, GenerationStatus: &genStatus, GenerationTaskID: &taskID,
			})
		}
		out = append(pseudo, out...)
	}
	return out, nil
}

func firstLine(text string, max int) string {
	line := strings.TrimSpace(strings.SplitN(strings.TrimSpace(text), "\n", 2)[0])
	if line == "" {
		line = "Новая стратегия"
	}
	return truncateRunes(line, max)
}

// canReadStrategy reports whether the actor may read one strategy row.
// Session users pass for their own and for public strategies; a foreign
// private strategy reads as not found. Service actors keep the bank-wide
// read List already grants them.
func canReadStrategy(actor auth.Actor, owner *uuid.UUID, isPublic bool) bool {
	if actor.Kind != auth.KindSession || actor.User == nil {
		return true
	}
	return isPublic || actor.User.Role == "admin" || (owner != nil && *owner == actor.User.ID)
}

func (s *Service) Versions(ctx context.Context, actor auth.Actor, strategyID uuid.UUID) ([]VersionSummary, error) {
	var active *string
	var owner *uuid.UUID
	var isPublic bool
	err := s.pool.QueryRow(ctx, `
		SELECT active_version_hash, owner_user_id, is_public
		FROM backtestthis.strategies WHERE id = $1`, strategyID).Scan(&active, &owner, &isPublic)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !canReadStrategy(actor, owner, isPublic) {
		return nil, ErrNotFound
	}
	rows, err := s.pool.Query(ctx, `
		SELECT version_hash, strategy_id, created_at
		FROM backtestthis.strategy_versions WHERE strategy_id = $1 ORDER BY created_at DESC`, strategyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VersionSummary{}
	for rows.Next() {
		var v VersionSummary
		var created time.Time
		if err := rows.Scan(&v.VersionHash, &v.StrategyID, &created); err != nil {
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
	var owner *uuid.UUID
	var isPublic bool
	var warmup int
	err := s.pool.QueryRow(ctx, `
		SELECT sv.version_hash, sv.strategy_id, sv.source, sv.language,
		       sv.warmup_bars, sv.params_schema, sv.indicators_manifest, sv.created_at,
		       s.active_version_hash, s.owner_user_id, s.is_public
		FROM backtestthis.strategy_versions sv
		JOIN backtestthis.strategies s ON s.id = sv.strategy_id
		WHERE sv.version_hash = $1`, hash).Scan(
		&v.VersionHash, &v.StrategyID, &source, &v.Language,
		&warmup, &paramsRaw, &manifestRaw, &created, &active, &owner, &isPublic)
	if errors.Is(err, pgx.ErrNoRows) {
		return VersionView{}, ErrNotFound
	}
	if err != nil {
		return VersionView{}, err
	}
	if !canReadStrategy(actor, owner, isPublic) {
		return VersionView{}, ErrNotFound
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
	return s.createForUser(ctx, user, in)
}

func buildIndicatorManifest(items []CreateIndicatorInput) []IndicatorManifest {
	indicators := make([]IndicatorManifest, 0, len(items))
	for i, item := range items {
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
	return indicators
}

func canWriteStrategy(user auth.User, owner *uuid.UUID) bool {
	return user.Role == "admin" || (owner != nil && *owner == user.ID)
}

func (s *Service) createForUser(ctx context.Context, user auth.User, in CreateStrategyInput) (StrategyView, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 120 {
		return StrategyView{}, &ValidationError{"Имя стратегии должно быть от 1 до 120 символов"}
	}
	if strings.TrimSpace(in.InitialVersion.Source) == "" {
		return StrategyView{}, &ValidationError{"Исходный код стратегии не может быть пустым"}
	}
	if in.InitialVersion.WarmupBars < 0 {
		return StrategyView{}, &ValidationError{"warmup_bars не может быть отрицательным"}
	}
	indicators := buildIndicatorManifest(in.InitialVersion.Indicators)
	schemaArray := in.InitialVersion.StrategyParamsSchema
	if schemaArray == nil {
		schemaArray = []map[string]any{}
	}
	paramsSchema, _ := json.Marshal(map[string]any{"strategy": schemaArray})
	manifestJSON, _ := json.Marshal(indicators)
	strategyID := uuid.New()
	versionHash := hashVersion(strategyID, in.InitialVersion.Source, paramsSchema, manifestJSON, in.InitialVersion.WarmupBars)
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
			(version_hash, strategy_id, source, language, warmup_bars, params_schema, indicators_manifest)
		VALUES ($1, $2, $3, 'luau', $4, $5, $6)`,
		versionHash, strategyID, in.InitialVersion.Source,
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

// CreateVersion appends a new version to an existing strategy owned by the
// actor (or any strategy for an admin) and activates it by default.
func (s *Service) CreateVersion(ctx context.Context, actor auth.Actor, in CreateStrategyVersionInput) (VersionView, error) {
	user, err := sessionUser(actor)
	if err != nil {
		return VersionView{}, err
	}
	if in.StrategyID == uuid.Nil {
		return VersionView{}, &ValidationError{"Не указан strategy_id"}
	}
	var owner *uuid.UUID
	var curName, curDesc string
	var activeHash *string
	err = s.pool.QueryRow(ctx, `
		SELECT owner_user_id, name, description, active_version_hash
		FROM backtestthis.strategies WHERE id = $1`, in.StrategyID).Scan(&owner, &curName, &curDesc, &activeHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return VersionView{}, ErrNotFound
	}
	if err != nil {
		return VersionView{}, err
	}
	if !canWriteStrategy(user, owner) {
		return VersionView{}, ErrNotFound
	}
	if strings.TrimSpace(in.Source) == "" {
		return VersionView{}, &ValidationError{"Исходный код стратегии не может быть пустым"}
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" || len([]rune(trimmed)) > 120 {
			return VersionView{}, &ValidationError{"Имя стратегии должно быть от 1 до 120 символов"}
		}
		curName = trimmed
	}
	if in.Description != nil {
		curDesc = *in.Description
	}
	var prevWarmup int
	var prevParams, prevManifest json.RawMessage
	if activeHash != nil && *activeHash != "" {
		_ = s.pool.QueryRow(ctx, `
			SELECT warmup_bars, params_schema, indicators_manifest
			FROM backtestthis.strategy_versions WHERE version_hash = $1 AND strategy_id = $2`,
			*activeHash, in.StrategyID).Scan(&prevWarmup, &prevParams, &prevManifest)
	}
	warmup := prevWarmup
	if in.WarmupBars != nil {
		if *in.WarmupBars < 0 {
			return VersionView{}, &ValidationError{"warmup_bars не может быть отрицательным"}
		}
		warmup = *in.WarmupBars
	}
	var paramsSchema []byte
	if in.StrategyParamsSchema != nil {
		paramsSchema, _ = json.Marshal(map[string]any{"strategy": in.StrategyParamsSchema})
	} else if len(prevParams) > 0 && string(prevParams) != "null" {
		paramsSchema = prevParams
	} else {
		paramsSchema, _ = json.Marshal(map[string]any{"strategy": []map[string]any{}})
	}
	var manifestJSON []byte
	if in.Indicators != nil {
		manifestJSON, _ = json.Marshal(buildIndicatorManifest(in.Indicators))
	} else if len(prevManifest) > 0 && string(prevManifest) != "null" {
		manifestJSON = prevManifest
	} else {
		manifestJSON = []byte("[]")
	}
	activate := true
	if in.Activate != nil {
		activate = *in.Activate
	}
	versionHash, err := s.insertStrategyVersion(ctx, in.StrategyID, in.Source, paramsSchema, manifestJSON, warmup, activate, in.Name != nil || in.Description != nil, curName, curDesc)
	if err != nil {
		return VersionView{}, err
	}
	return s.Version(ctx, actor, versionHash)
}

func (s *Service) insertStrategyVersion(
	ctx context.Context,
	strategyID uuid.UUID,
	source string,
	paramsSchema, manifestJSON []byte,
	warmup int,
	activate bool,
	updateMeta bool,
	name, desc string,
) (string, error) {
	versionHash := hashVersion(strategyID, source, paramsSchema, manifestJSON, warmup)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `
		INSERT INTO backtestthis.strategy_versions
			(version_hash, strategy_id, source, language, warmup_bars, params_schema, indicators_manifest)
		VALUES ($1, $2, $3, 'luau', $4, $5, $6)
		ON CONFLICT (version_hash) DO NOTHING`,
		versionHash, strategyID, source, warmup, json.RawMessage(paramsSchema), json.RawMessage(manifestJSON))
	if err != nil {
		return "", err
	}
	if activate && updateMeta {
		_, err = tx.Exec(ctx, `
			UPDATE backtestthis.strategies
			SET active_version_hash = $2, name = $3, description = $4, updated_at = now()
			WHERE id = $1`, strategyID, versionHash, name, desc)
	} else if activate {
		_, err = tx.Exec(ctx, `
			UPDATE backtestthis.strategies
			SET active_version_hash = $2, updated_at = now()
			WHERE id = $1`, strategyID, versionHash)
	} else if updateMeta {
		_, err = tx.Exec(ctx, `
			UPDATE backtestthis.strategies
			SET name = $2, description = $3, updated_at = now()
			WHERE id = $1`, strategyID, name, desc)
	}
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return versionHash, nil
}

// ActivateVersion switches the active_version_hash of a strategy to an existing version.
func (s *Service) ActivateVersion(ctx context.Context, actor auth.Actor, in ActivateStrategyVersionInput) (StrategyView, error) {
	user, err := sessionUser(actor)
	if err != nil {
		return StrategyView{}, err
	}
	hash := strings.TrimSpace(in.VersionHash)
	if in.StrategyID == uuid.Nil || hash == "" {
		return StrategyView{}, &ValidationError{"Укажите strategy_id и version_hash"}
	}
	var owner *uuid.UUID
	var view StrategyView
	err = s.pool.QueryRow(ctx, `
		SELECT owner_user_id, name, description, is_public, active_version_hash, is_active
		FROM backtestthis.strategies WHERE id = $1`, in.StrategyID).
		Scan(&owner, &view.Name, &view.Description, &view.IsPublic, &view.ActiveVersionHash, &view.IsActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return StrategyView{}, ErrNotFound
	}
	if err != nil {
		return StrategyView{}, err
	}
	if !canWriteStrategy(user, owner) {
		return StrategyView{}, ErrNotFound
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM backtestthis.strategy_versions WHERE strategy_id = $1 AND version_hash = $2)`,
		in.StrategyID, hash).Scan(&exists); err != nil {
		return StrategyView{}, err
	}
	if !exists {
		return StrategyView{}, ErrNotFound
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE backtestthis.strategies SET active_version_hash = $2, updated_at = now() WHERE id = $1`,
		in.StrategyID, hash); err != nil {
		return StrategyView{}, err
	}
	view.ID = in.StrategyID
	view.ActiveVersionHash = &hash
	login := user.Login
	view.Owner = &login
	return view, nil
}

func hashVersion(id uuid.UUID, source string, paramsSchema, manifest []byte, warmup int) string {
	h := sha256.New()
	h.Write([]byte(id.String()))
	h.Write([]byte{0})
	h.Write([]byte(source))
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
	Prompt          string  `json:"prompt"`
	StrategyID      *string `json:"strategy_id" presence:"optional"`
	BaseVersionHash *string `json:"base_version_hash" presence:"optional"`
	Symbol          *string `json:"symbol" presence:"optional"`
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

func generationPrompt(prompt string, taskID uuid.UUID) string {
	rel := "strategies/" + taskID.String()
	return fmt.Sprintf(`Ты создаёшь торговую стратегию для платформы backtestthis на языке Luau.

Идея пользователя:
%s

Встроенные системные индикаторы (indicator-runtime):
sma, ema, wma, rma, dema, tema, vwap, bbands, donchian, sar, supertrend, rsi, macd, atr, adx, cci, mfi, obv, stoch, willr, aroon, roc, mom.

Автоматическое выделение кастомного индикатора:
- Если стратегия опирается на авторский/нестандартный индикатор, геометрический паттерн, волны, уровни или каналы, которых нет среди встроенных, вынеси расчёт в отдельный кастомный Luau-индикатор (%s/indicator.luau + %s/indicator_manifest.json или %s/indicators/<code>.luau + %s/indicators/<code>.json), продублируй в массиве "custom_indicators" в manifest.json и объяви его в meta.indicators стратегии.
- Контракт кастомного индикатора (глобальные определения, без return M):
  meta = { code = "snake_case", name = "...", description = "...", scale = "price"|"separate", output_type = "line"|"histogram"|"band"|"composite", min_bars = 50, inputs = { ... }, outputs = { { key = "value", name = "..." } } }
  function init(params) return { ... } end
  function on_bar(state, bar, draw) ... return value_or_table end

Контракт стратегии (единый для backtest-runtime и live-runtime; глобальные определения, без return M):
1. Создай в корне репозитория %s/strategy.luau и %s/manifest.json. Другие файлы репозитория не трогай. Сделай коммит.
2. В strategy.luau объяви глобальные meta, init(params) и on_tick(state, bar, ind, ctx):
   meta = {
       name = "...",
       description = "...",
       timeframe = "5min",              -- рабочий ТФ: 1min, 5min, 15min, 30min, 1h, 4h, 1D
       timeframes = { "1h" },           -- доп. старшие ТФ (опционально)
       warmup_bars = 50,                -- глубина прогрева до начала окна
       params = { fast = 10, slow = 30 },
       indicators = {
           ema_fast = { code = "ema", period = 10 },
           ema_h1   = { code = "ema", period = 50, timeframe = "1h" },
       },
   }
   function init(params) return { ... } end
   function on_tick(state, bar, ind, ctx) ... end
3. Поля bar: index, ts (миллисекунды UTC!), open, high, low, close, volume, trading_date ("YYYY-MM-DD"), is_session_start, is_session_end, seconds_to_session_end, in_session, is_closed (true на закрытии свечи рабочего ТФ и всегда true в бектесте; для логики по закрытым свечам пиши в начале: if not bar.is_closed then return end), bar.htf["1h"] (последняя закрытая свеча старшего ТФ).
4. Поля ind: значения всех объявленных в meta.indicators индикаторов по алиасам (ind.ema_fast -> число или nil до прогрева; для мульти-выходных вроде macd/bbands/stoch — таблица { ... }). Все значения старших ТФ строго по закрытым барам без lookahead.
5. Методы ctx:
   - ctx.buy({ qty?, size_pct?, risk_pct?, sl?, tp?, reason? })
   - ctx.sell({ qty?, size_pct?, risk_pct?, sl?, tp?, reason? })
   - ctx.close({ qty?, close_pct?, reason? })
   - ctx.set_sl_tp({ sl?, tp? })
   - ctx.draw({ id?, kind, t1, p1, t2?, p2?, color?, label?, style? })
   - ctx.position() -> { side, qty, avg_price, stop_loss, take_profit, bars } | nil
   - ctx.instrument() -> { symbol, exchange, tick_size, point_value, lot_size, price_unit_value }
   - ctx.equity() -> число
6. manifest.json содержит JSON:
{"name":"...","description":"...","warmup_bars":50,"strategy_params_schema":[],"indicators":[],"custom_indicators":[],"smoke_summary":{}}
7. В конце своего отчёта дополнительно верни JSON-блок с тем же содержимым и полем "source" (полный текст strategy.luau).
`, prompt, rel, rel, rel, rel, rel, rel)
}

func revisionPrompt(name, description, baseHash, baseSource, changes string, taskID uuid.UUID) string {
	rel := "strategies/" + taskID.String()
	return fmt.Sprintf(`Ты дорабатываешь существующую торговую стратегию «%s» для платформы backtestthis на языке Luau (создание новой версии на основе версии %s).

Текущее описание стратегии:
%s

Текущий исходный код (strategy.luau):
`+"```lua\n%s\n```"+`

Запрошенные изменения пользователя:
%s

Встроенные системные индикаторы (indicator-runtime):
sma, ema, wma, rma, dema, tema, vwap, bbands, donchian, sar, supertrend, rsi, macd, atr, adx, cci, mfi, obv, stoch, willr, aroon, roc, mom.

Требования к результату (новый единый контракт для backtest-runtime и live-runtime):
1. Создай в корне репозитория %s/strategy.luau и %s/manifest.json. Другие файлы репозитория не трогай. Сделай коммит.
2. Если нужен кастомный индикатор (новый или обновлённый), оформи его отдельным файлом %s/indicator.luau + %s/indicator_manifest.json (или %s/indicators/<code>.luau + %s/indicators/<code>.json), продублируй в массиве "custom_indicators" в manifest.json. Контракт кастомного индикатора: глобальные meta, init(params), on_bar(state, bar, draw).
3. Если старый код написан в legacy-формате (local M = {}; M.on_bar; ctx.indicator; handle:at(0); ctx.enter_market), обязательно переведи его на новый глобальный контракт:
   - глобальные meta = { name, description, timeframe, timeframes, warmup_bars, params, indicators }, init(params), on_tick(state, bar, ind, ctx);
   - bar.ts в миллисекундах UTC, bar.is_closed (для логики по закрытым барам: if not bar.is_closed then return end), bar.htf["1h"];
   - индикаторы читаются напрямую из ind.<alias> (число / таблица / nil);
   - торговые команды: ctx.buy / ctx.sell / ctx.close / ctx.set_sl_tp / ctx.draw, чтение состояния: ctx.position() (avg_price), ctx.instrument(), ctx.equity().
4. Сохрани рабочую логику и параметры стратегии, внеся запрошенные изменения.
5. manifest.json содержит JSON:
{"name":"...","description":"...","warmup_bars":50,"strategy_params_schema":[],"indicators":[],"custom_indicators":[],"smoke_summary":{}}
6. В конце своего отчёта дополнительно верни JSON-блок с тем же содержимым и полем "source" (полный текст обновлённого strategy.luau).
`, name, baseHash, description, baseSource, changes, rel, rel, rel, rel, rel, rel)
}

type code418Task struct {
	Key        string `json:"key"`
	State      string `json:"state"`
	Attempts   int    `json:"attempts"`
	LastReport string `json:"last_report"`
}

func extractDraft(report string) (json.RawMessage, error) {
	candidates := []string{}
	// Collect all fenced blocks (```json ... ``` or ``` ... ```), preferring later blocks
	// because agents often put small snippets earlier and the final draft JSON at the end.
	var fenced []string
	rest := report
	for {
		idx := strings.Index(rest, "```")
		if idx < 0 {
			break
		}
		after := rest[idx+3:]
		nl := strings.IndexByte(after, '\n')
		if nl < 0 {
			break
		}
		lang := strings.ToLower(strings.TrimSpace(after[:nl]))
		body := after[nl+1:]
		end := strings.Index(body, "```")
		if end < 0 {
			break
		}
		if lang == "" || lang == "json" {
			fenced = append(fenced, strings.TrimSpace(body[:end]))
		}
		rest = body[end+3:]
	}
	for i := len(fenced) - 1; i >= 0; i-- {
		candidates = append(candidates, fenced[i])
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
			"warmup_bars":            obj["warmup_bars"],
			"strategy_params_schema": obj["strategy_params_schema"],
			"indicators":             obj["indicators"],
			"custom_indicators":      obj["custom_indicators"],
			"smoke_summary":          obj["smoke_summary"],
		}
		if normalized["strategy_params_schema"] == nil {
			normalized["strategy_params_schema"] = []any{}
		}
		if normalized["indicators"] == nil {
			normalized["indicators"] = []any{}
		}
		if normalized["custom_indicators"] == nil {
			delete(normalized, "custom_indicators")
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
	var revName, revDesc, revHash, revSource string
	if in.StrategyID != nil && strings.TrimSpace(*in.StrategyID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(*in.StrategyID))
		if err != nil {
			return nil, &ValidationError{"Неверный strategy_id"}
		}
		var owner *uuid.UUID
		var activeHash *string
		err = s.pool.QueryRow(ctx, `
			SELECT owner_user_id, name, description, active_version_hash
			FROM backtestthis.strategies WHERE id = $1`, id).
			Scan(&owner, &revName, &revDesc, &activeHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if !canWriteStrategy(user, owner) {
			return nil, ErrNotFound
		}
		targetHash := ""
		if in.BaseVersionHash != nil && strings.TrimSpace(*in.BaseVersionHash) != "" {
			targetHash = strings.TrimSpace(*in.BaseVersionHash)
		} else if activeHash != nil {
			targetHash = *activeHash
		}
		if targetHash != "" {
			err = s.pool.QueryRow(ctx, `
				SELECT version_hash, source FROM backtestthis.strategy_versions
				WHERE strategy_id = $1 AND version_hash = $2`, id, targetHash).
				Scan(&revHash, &revSource)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrNotFound
			}
			if err != nil {
				return nil, err
			}
		}
		strategyID = &id
	}
	taskID := uuid.New()
	expires := time.Now().UTC().Add(time.Hour)
	_, err = s.pool.Exec(ctx, `
		INSERT INTO backtestthis.strategy_generations
			(task_id, user_id, strategy_id, symbol, prompt, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, 'pending', $6)`,
		taskID, user.ID, strategyID, in.Symbol, prompt, expires)
	if err != nil {
		return nil, err
	}
	title := "Strategy draft: " + truncateRunes(prompt, 60)
	body := generationPrompt(prompt, taskID)
	if strategyID != nil {
		title = "Strategy revision (" + truncateRunes(revName, 32) + "): " + truncateRunes(prompt, 48)
		body = revisionPrompt(revName, revDesc, revHash, revSource, prompt, taskID)
	}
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
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM backtestthis.strategy_generations WHERE task_id=$1 AND user_id=$2)`, taskID, user.ID).Scan(&exists); err != nil {
		return Generation{}, err
	}
	if !exists {
		return Generation{}, ErrNotFound
	}
	s.syncGeneration(ctx, taskID)
	var g Generation
	var draft, errPayload json.RawMessage
	var created, expires time.Time
	err = s.pool.QueryRow(ctx, `
		SELECT task_id, status, attempt, max_attempts, draft, error, created_at, expires_at
		FROM backtestthis.strategy_generations WHERE task_id = $1`, taskID).Scan(
		&g.TaskID, &g.Status, &g.Attempt, &g.MaxAttempts, &draft, &errPayload, &created, &expires)
	if err != nil {
		return Generation{}, err
	}
	g.CreatedAt = web.Timestamp(created)
	g.ExpiresAt = web.Timestamp(expires)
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

func (s *Service) syncActiveGenerations(ctx context.Context, userID uuid.UUID) {
	rows, err := s.pool.Query(ctx, `
		SELECT task_id FROM backtestthis.strategy_generations
		WHERE user_id = $1 AND status IN ('pending', 'running') AND external_task_key IS NOT NULL
		ORDER BY created_at DESC LIMIT 20`, userID)
	if err != nil {
		return
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	syncCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for _, id := range ids {
		s.syncGeneration(syncCtx, id)
	}
}

func (s *Service) syncGeneration(ctx context.Context, taskID uuid.UUID) {
	var status string
	var externalKey *string
	var attempt int
	var strategyID *uuid.UUID
	err := s.pool.QueryRow(ctx, `
		SELECT status, external_task_key, attempt, strategy_id
		FROM backtestthis.strategy_generations WHERE task_id = $1`, taskID).Scan(
		&status, &externalKey, &attempt, &strategyID)
	if err != nil || (status != "pending" && status != "running") {
		return
	}
	if externalKey == nil || *externalKey == "" || !s.code418Ready() {
		return
	}
	httpStatus, data, err := s.code418Do(ctx, http.MethodGet, "/api/tasks/"+*externalKey, nil)
	if err != nil || httpStatus < 200 || httpStatus >= 300 {
		return
	}
	var task code418Task
	if json.Unmarshal(data, &task) != nil {
		return
	}
	if task.Attempts > attempt {
		attempt = task.Attempts
	}
	newStatus := status
	var draft, errPayload json.RawMessage
	switch task.State {
	case "queued", "running", "review", "gate", "split":
		newStatus = "running"
	case "failed", "aborted":
		newStatus = "error"
		errPayload, _ = json.Marshal(map[string]any{"kind": "code418", "detail": truncateRunes(task.LastReport, 1000)})
	case "merged":
		parsed, parseErr := s.loadGeneratedDraft(taskID, task.LastReport)
		if parseErr != nil {
			newStatus = "error"
			errPayload, _ = json.Marshal(map[string]any{"kind": "draft_parse", "detail": parseErr.Error()})
		} else if sid, hash, importErr := s.importGenerated(ctx, taskID, parsed); importErr != nil {
			newStatus = "error"
			errPayload, _ = json.Marshal(map[string]any{"kind": "import", "detail": truncateRunes(importErr.Error(), 500)})
		} else {
			newStatus = "done"
			var obj map[string]any
			if json.Unmarshal(parsed, &obj) == nil {
				obj["strategy_id"] = sid.String()
				obj["version_hash"] = hash
				if b, err := json.Marshal(obj); err == nil {
					draft = b
				}
			}
			if len(draft) == 0 {
				draft = parsed
			}
		}
	}
	_, _ = s.pool.Exec(ctx, `
		UPDATE backtestthis.strategy_generations
		SET status=$2, attempt=$3, draft=COALESCE(NULLIF($4::jsonb, 'null'::jsonb), draft),
		    error=$5, updated_at=now()
		WHERE task_id=$1`, taskID, newStatus, attempt, nullableJSON(draft), nullableJSON(errPayload))
	_ = strategyID
}

func nullableJSON(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

var (
	luaCodeRe         = regexp.MustCompile(`\bcode\s*=\s*["']([a-z][a-z0-9_]{1,63})["']`)
	luaNameRe         = regexp.MustCompile(`\bname\s*=\s*["']([^"'\n]{1,120})["']`)
	luaDescRe         = regexp.MustCompile(`\bdescription\s*=\s*["']([^"'\n]{1,500})["']`)
	luaScaleRe        = regexp.MustCompile(`\bscale\s*=\s*["'](price|separate)["']`)
	luaOutputTypeRe   = regexp.MustCompile(`\boutput_type\s*=\s*["'](line|histogram|band|composite|segments)["']`)
	luaMinBarsRe      = regexp.MustCompile(`\bmin_bars\s*=\s*([0-9]+)`)
	luaOutputsBlockRe = regexp.MustCompile(`(?s)\boutputs\s*=\s*\{(.*?)\n\s*\}`)
	luaOutputEntryRe  = regexp.MustCompile(`\{\s*key\s*=\s*["']([^"']+)["'](?:\s*,\s*name\s*=\s*["']([^"']*)["'])?`)
	luaEmbeddedMetaRe = regexp.MustCompile(`M\.indicator\.meta\s*=\s*\{`)
	luaEmbeddedDeclRe = regexp.MustCompile(`M\.indicator\s*=\s*\{`)
	luaEmbeddedUpd    = regexp.MustCompile(`function\s+M\.indicator\.update\b|M\.indicator\.update\s*=`)
	luaCtxIndicatorRe = regexp.MustCompile(`ctx\.indicator\s*\(\s*["']([a-z][a-z0-9_]{1,63})["']`)
)

func parseLuaIndicatorMeta(src string) map[string]any {
	out := map[string]any{}
	if m := luaCodeRe.FindStringSubmatch(src); len(m) == 2 {
		out["code"] = m[1]
	}
	if m := luaNameRe.FindStringSubmatch(src); len(m) == 2 {
		out["name"] = m[1]
	}
	if m := luaDescRe.FindStringSubmatch(src); len(m) == 2 {
		out["description"] = m[1]
	}
	if m := luaScaleRe.FindStringSubmatch(src); len(m) == 2 {
		out["scale"] = m[1]
	}
	if m := luaOutputTypeRe.FindStringSubmatch(src); len(m) == 2 {
		out["output_type"] = m[1]
	}
	if m := luaMinBarsRe.FindStringSubmatch(src); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 {
			out["min_bars"] = n
		}
	}
	if blk := luaOutputsBlockRe.FindStringSubmatch(src); len(blk) == 2 {
		matches := luaOutputEntryRe.FindAllStringSubmatch(blk[1], -1)
		if len(matches) > 0 {
			outputs := make([]any, 0, len(matches))
			for _, em := range matches {
				key := strings.TrimSpace(em[1])
				if key == "" {
					continue
				}
				name := strings.TrimSpace(em[2])
				if name == "" {
					name = key
				}
				outputs = append(outputs, map[string]any{"key": key, "name": name})
			}
			if len(outputs) > 0 {
				out["outputs"] = outputs
			}
		}
	}
	return out
}

func extractEmbeddedIndicator(strategySource string) (map[string]any, bool) {
	if !luaEmbeddedUpd.MatchString(strategySource) {
		return nil, false
	}
	startIdx := -1
	if loc := luaEmbeddedMetaRe.FindStringIndex(strategySource); loc != nil {
		startIdx = loc[0]
	} else if loc := luaEmbeddedDeclRe.FindStringIndex(strategySource); loc != nil {
		startIdx = loc[0]
	} else if idx := strings.Index(strategySource, "M.indicator"); idx >= 0 {
		startIdx = idx
	}
	if startIdx < 0 {
		return nil, false
	}
	tail := strategySource[startIdx:]
	meta := parseLuaIndicatorMeta(tail)
	code, _ := meta["code"].(string)
	if strings.TrimSpace(code) == "" {
		return nil, false
	}
	meta["source"] = "local _bt_parent = (function()\n" + strategySource + "\nend)()\nreturn _bt_parent.indicator\n"
	return meta, true
}

func isLuaExt(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".luau" || ext == ".lua"
}

func loadCustomIndicatorFile(srcPath string, manPaths ...string) (map[string]any, bool) {
	srcBytes, err := os.ReadFile(srcPath)
	if err != nil || strings.TrimSpace(string(srcBytes)) == "" {
		return nil, false
	}
	src := string(srcBytes)
	obj := parseLuaIndicatorMeta(src)
	for _, manPath := range manPaths {
		if manBytes, err := os.ReadFile(manPath); err == nil {
			var man map[string]any
			if json.Unmarshal(manBytes, &man) == nil {
				for k, v := range man {
					obj[k] = v
				}
				break
			}
		}
	}
	obj["source"] = src
	if code, _ := obj["code"].(string); strings.TrimSpace(code) == "" {
		base := strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
		if base != "" && base != "indicator" && base != "strategy" {
			obj["code"] = strings.ToLower(base)
		}
	}
	code, _ := obj["code"].(string)
	if strings.TrimSpace(code) == "" {
		return nil, false
	}
	return obj, true
}

func mergeCustomIndicators(lists ...[]any) []any {
	order := []string{}
	byCode := map[string]map[string]any{}
	for _, list := range lists {
		for _, raw := range list {
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			code, _ := m["code"].(string)
			code = strings.ToLower(strings.TrimSpace(code))
			if code == "" {
				if src, _ := m["source"].(string); src != "" {
					if c, _ := parseLuaIndicatorMeta(src)["code"].(string); c != "" {
						code = c
					}
				}
			}
			if code == "" {
				continue
			}
			cur, exists := byCode[code]
			if !exists {
				cur = map[string]any{"code": code}
				byCode[code] = cur
				order = append(order, code)
			}
			for k, v := range m {
				if v == nil {
					continue
				}
				if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
					continue
				}
				cur[k] = v
			}
			cur["code"] = code
		}
	}
	out := make([]any, 0, len(order))
	for _, code := range order {
		if src, _ := byCode[code]["source"].(string); strings.TrimSpace(src) != "" {
			out = append(out, byCode[code])
		}
	}
	return out
}

func (s *Service) loadGeneratedDraft(taskID uuid.UUID, report string) (json.RawMessage, error) {
	var reportCustoms []any
	if reportDraft, err := extractDraft(report); err == nil {
		var repObj map[string]any
		if json.Unmarshal(reportDraft, &repObj) == nil {
			if arr, ok := repObj["custom_indicators"].([]any); ok {
				reportCustoms = arr
			}
		}
	}
	if s.reposDir != "" {
		repoRoot := filepath.Join(s.reposDir, s.code418.Repo)
		dir := filepath.Join(repoRoot, "strategies", taskID.String())
		srcBytes, srcErr := os.ReadFile(filepath.Join(dir, "strategy.luau"))
		manBytes, manErr := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if srcErr == nil && manErr == nil {
			var obj map[string]any
			if json.Unmarshal(manBytes, &obj) == nil {
				obj["source"] = string(srcBytes)
				if _, ok := obj["indicators"]; !ok {
					obj["indicators"] = []any{}
				}
				if _, ok := obj["strategy_params_schema"]; !ok {
					obj["strategy_params_schema"] = []any{}
				}
				var manifestCustoms []any
				if existing, ok := obj["custom_indicators"].([]any); ok {
					for _, raw := range existing {
						if m, ok := raw.(map[string]any); ok {
							// Resolve optional relative file/path reference to source.
							if src, _ := m["source"].(string); strings.TrimSpace(src) == "" {
								for _, key := range []string{"file", "path", "source_path"} {
									if rel, _ := m[key].(string); strings.TrimSpace(rel) != "" {
										for _, base := range []string{dir, repoRoot} {
											if b, err := os.ReadFile(filepath.Join(base, rel)); err == nil && strings.TrimSpace(string(b)) != "" {
												m["source"] = string(b)
												break
											}
										}
									}
								}
							}
							manifestCustoms = append(manifestCustoms, m)
						}
					}
				}
				var fileCustoms []any
				// Scan all *.luau / *.lua files inside strategies/<task_id>/ (other than strategy.luau).
				if entries, err := os.ReadDir(dir); err == nil {
					for _, entry := range entries {
						if entry.IsDir() || !isLuaExt(entry.Name()) || entry.Name() == "strategy.luau" || entry.Name() == "strategy.lua" {
							continue
						}
						stem := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
						if item, ok := loadCustomIndicatorFile(
							filepath.Join(dir, entry.Name()),
							filepath.Join(dir, stem+"_manifest.json"),
							filepath.Join(dir, stem+".json"),
							filepath.Join(dir, "indicator_manifest.json"),
						); ok {
							fileCustoms = append(fileCustoms, item)
						}
					}
				}
				// Scan strategies/<task_id>/indicators/*.luau (or *.lua).
				if entries, err := os.ReadDir(filepath.Join(dir, "indicators")); err == nil {
					for _, entry := range entries {
						if entry.IsDir() || !isLuaExt(entry.Name()) {
							continue
						}
						stem := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
						if item, ok := loadCustomIndicatorFile(
							filepath.Join(dir, "indicators", entry.Name()),
							filepath.Join(dir, "indicators", stem+".json"),
							filepath.Join(dir, "indicators", stem+"_manifest.json"),
						); ok {
							fileCustoms = append(fileCustoms, item)
						}
					}
				}
				// Also check repo-root indicators/<code>.luau for any non-native indicator
				// referenced in manifest.json -> indicators or ctx.indicator("<code>") calls.
				refCodes := map[string]bool{}
				if arr, ok := obj["indicators"].([]any); ok {
					for _, raw := range arr {
						if m, ok := raw.(map[string]any); ok {
							c := strings.ToLower(strings.TrimSpace(stringOr(m["indicator"], stringOr(m["code"], ""))))
							if c != "" && !nativeIndicator(c) {
								refCodes[c] = true
							}
						}
					}
				}
				for _, match := range luaCtxIndicatorRe.FindAllStringSubmatch(string(srcBytes), -1) {
					if len(match) == 2 && !nativeIndicator(match[1]) {
						refCodes[match[1]] = true
					}
				}
				for _, match := range luaCodeRe.FindAllStringSubmatch(string(srcBytes), -1) {
					if len(match) == 2 && !nativeIndicator(match[1]) {
						refCodes[match[1]] = true
					}
				}
				for code := range refCodes {
					for _, ext := range []string{".luau", ".lua"} {
						p := filepath.Join(repoRoot, "indicators", code+ext)
						if item, ok := loadCustomIndicatorFile(
							p,
							filepath.Join(repoRoot, "indicators", code+".json"),
							filepath.Join(repoRoot, "indicators", code+"_manifest.json"),
						); ok {
							fileCustoms = append(fileCustoms, item)
							break
						}
					}
				}
				merged := mergeCustomIndicators(manifestCustoms, reportCustoms, fileCustoms)
				if len(merged) > 0 {
					obj["custom_indicators"] = merged
				} else {
					delete(obj, "custom_indicators")
				}
				if b, err := json.Marshal(obj); err == nil {
					return b, nil
				}
			}
		}
	}
	return extractDraft(report)
}

func parseCustomIndicatorInput(m map[string]any) indicators.UpsertInput {
	in := indicators.UpsertInput{
		Code:        stringOr(m["code"], ""),
		Name:        stringOr(m["name"], ""),
		Description: stringOr(m["description"], ""),
		Source:      stringOr(m["source"], ""),
		Scale:       stringOr(m["scale"], ""),
		OutputType:  stringOr(m["output_type"], ""),
	}
	if arr, ok := m["outputs"].([]any); ok {
		in.Outputs = arr
	}
	for _, key := range []string{"params_schema", "parameters", "params"} {
		if arr, ok := m[key].([]any); ok && len(in.ParamsSchema) == 0 {
			for _, item := range arr {
				if pm, ok := item.(map[string]any); ok {
					in.ParamsSchema = append(in.ParamsSchema, pm)
				}
			}
		}
	}
	switch v := m["min_bars"].(type) {
	case float64:
		in.MinBars = int(v)
	case int:
		in.MinBars = v
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			in.MinBars = n
		}
	}
	if b, ok := m["is_public"].(bool); ok {
		in.IsPublic = &b
	}
	return in
}

type draftDoc struct {
	Name                 string           `json:"name"`
	Description          string           `json:"description"`
	Source               string           `json:"source"`
	WarmupBars           int              `json:"warmup_bars"`
	StrategyParamsSchema []map[string]any `json:"strategy_params_schema"`
	Indicators           []map[string]any `json:"indicators"`
	CustomIndicators     []map[string]any `json:"custom_indicators"`
	SmokeSummary         any              `json:"smoke_summary"`
}

func (s *Service) importGenerated(ctx context.Context, taskID uuid.UUID, draftRaw json.RawMessage) (uuid.UUID, string, error) {
	var userID uuid.UUID
	var existingStrategy *uuid.UUID
	var genStatus string
	var existingDraft json.RawMessage
	err := s.pool.QueryRow(ctx, `
		SELECT user_id, strategy_id, status, draft
		FROM backtestthis.strategy_generations WHERE task_id = $1`, taskID).
		Scan(&userID, &existingStrategy, &genStatus, &existingDraft)
	if err != nil {
		return uuid.Nil, "", err
	}
	// Idempotent re-sync: if this task already imported a version, return it
	// without overwriting a newer active version.
	if existingStrategy != nil && genStatus == "done" {
		if len(existingDraft) > 0 && string(existingDraft) != "null" {
			var obj map[string]any
			if json.Unmarshal(existingDraft, &obj) == nil {
				if h, ok := obj["version_hash"].(string); ok && h != "" {
					return *existingStrategy, h, nil
				}
			}
		}
		var hash *string
		_ = s.pool.QueryRow(ctx, `SELECT active_version_hash FROM backtestthis.strategies WHERE id = $1`, *existingStrategy).Scan(&hash)
		h := ""
		if hash != nil {
			h = *hash
		}
		return *existingStrategy, h, nil
	}
	var doc draftDoc
	if err := json.Unmarshal(draftRaw, &doc); err != nil {
		return uuid.Nil, "", err
	}
	if strings.TrimSpace(doc.Source) == "" {
		return uuid.Nil, "", errors.New("в черновике нет source")
	}
	indicators := make([]CreateIndicatorInput, 0, len(doc.Indicators))
	for i, item := range doc.Indicators {
		alias, _ := item["alias"].(string)
		indicator, _ := item["indicator"].(string)
		if indicator == "" {
			indicator, _ = item["code"].(string)
		}
		if alias == "" {
			alias = indicator
		}
		params, _ := item["params"].(map[string]any)
		ordinal := i + 1
		if v, ok := item["ordinal"].(float64); ok && v > 0 {
			ordinal = int(v)
		}
		if alias != "" && indicator != "" {
			if params == nil {
				params = map[string]any{}
			}
			indicators = append(indicators, CreateIndicatorInput{
				Alias: alias, Indicator: indicator, Params: params, Ordinal: ordinal,
			})
		}
	}
	var login, role string
	_ = s.pool.QueryRow(ctx, `SELECT login, role FROM backtestthis.users WHERE id = $1`, userID).Scan(&login, &role)
	rawCustoms := doc.CustomIndicators
	if len(rawCustoms) == 0 {
		if embedded, ok := extractEmbeddedIndicator(doc.Source); ok {
			rawCustoms = append(rawCustoms, embedded)
		}
	}
	if len(rawCustoms) > 0 && s.indicators != nil {
		author := auth.User{ID: userID, Login: login, Role: role}
		seenCodes := make(map[string]bool, len(indicators))
		for _, item := range indicators {
			seenCodes[strings.ToLower(strings.TrimSpace(item.Indicator))] = true
		}
		for _, rawCustom := range rawCustoms {
			custom := parseCustomIndicatorInput(rawCustom)
			if strings.TrimSpace(custom.Code) == "" || strings.TrimSpace(custom.Source) == "" {
				continue
			}
			saved, err := s.indicators.UpsertForUser(ctx, author, custom)
			if err != nil {
				return uuid.Nil, "", fmt.Errorf("импорт индикатора %s: %w", custom.Code, err)
			}
			slog.Info("imported custom indicator from strategy generation",
				"task_id", taskID, "code", saved.Code, "version_hash", saved.VersionHash)
			// Ensure every imported custom indicator is linked in the strategy's
			// indicators_manifest so backtest charts draw it automatically.
			if !seenCodes[saved.Code] {
				defaults := map[string]any{}
				for _, p := range saved.ParamsSchema {
					if pname, _ := p["name"].(string); pname != "" && p["default"] != nil {
						defaults[pname] = p["default"]
					}
				}
				indicators = append(indicators, CreateIndicatorInput{
					Alias:     saved.Code,
					Indicator: saved.Code,
					Params:    defaults,
					Ordinal:   len(indicators) + 1,
				})
				seenCodes[saved.Code] = true
			}
		}
	}
	// Revision of an existing strategy: append a new version and activate it.
	if existingStrategy != nil {
		schemaArray := doc.StrategyParamsSchema
		if schemaArray == nil {
			schemaArray = []map[string]any{}
		}
		paramsSchema, _ := json.Marshal(map[string]any{"strategy": schemaArray})
		manifestJSON, _ := json.Marshal(buildIndicatorManifest(indicators))
		warmup := doc.WarmupBars
		if warmup < 0 {
			warmup = 0
		}
		hash, err := s.insertStrategyVersion(ctx, *existingStrategy, doc.Source, paramsSchema, manifestJSON, warmup, true, false, "", "")
		if err != nil {
			return uuid.Nil, "", err
		}
		_, err = s.pool.Exec(ctx, `
			UPDATE backtestthis.strategy_generations
			SET status = 'done', updated_at = now() WHERE task_id = $1`, taskID)
		if err != nil {
			return uuid.Nil, "", err
		}
		return *existingStrategy, hash, nil
	}
	name := strings.TrimSpace(doc.Name)
	if name == "" {
		name = "AI Strategy " + taskID.String()[:8]
	}
	view, err := s.createForUser(ctx, auth.User{ID: userID, Login: login}, CreateStrategyInput{
		Name:        name,
		Description: doc.Description,
		IsPublic:    false,
		InitialVersion: CreateVersionInput{
			Source:               doc.Source,
			StrategyParamsSchema: doc.StrategyParamsSchema,
			Indicators:           indicators,
			WarmupBars:           doc.WarmupBars,
		},
	})
	if err != nil {
		return uuid.Nil, "", err
	}
	hash := ""
	if view.ActiveVersionHash != nil {
		hash = *view.ActiveVersionHash
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE backtestthis.strategy_generations
		SET strategy_id = $2, status = 'done', updated_at = now() WHERE task_id = $1`, taskID, view.ID)
	if err != nil {
		return uuid.Nil, "", err
	}
	return view.ID, hash, nil
}

func (s *Service) DeleteGeneration(ctx context.Context, actor auth.Actor, taskID uuid.UUID) error {
	user, err := sessionUser(actor)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		DELETE FROM backtestthis.strategy_generations
		WHERE task_id = $1 AND user_id = $2 AND status IN ('cancelled', 'error')`, taskID, user.ID)
	return err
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

// DeleteGeneration hides a cancelled or failed generation card.
func (h *Handlers) DeleteGeneration(w http.ResponseWriter, r *http.Request) {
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
	if err := h.Svc.DeleteGeneration(r.Context(), actor, in.TaskID); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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

// CreateVersion handles POST /api/CreateStrategyVersion.
func (h *Handlers) CreateVersion(w http.ResponseWriter, r *http.Request) {
	var in CreateStrategyVersionInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	v, err := h.Svc.CreateVersion(r.Context(), actor, in)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, v)
}

// ActivateVersion handles POST /api/ActivateStrategyVersion.
func (h *Handlers) ActivateVersion(w http.ResponseWriter, r *http.Request) {
	var in ActivateStrategyVersionInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	v, err := h.Svc.ActivateVersion(r.Context(), actor, in)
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
