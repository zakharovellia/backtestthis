package indicators

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

var (
	ErrNotFound  = errors.New("indicator not found")
	ErrForbidden = errors.New("forbidden")
	codeRe       = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)
)

// ValidationError carries a user-facing 422 message.
type ValidationError struct{ Detail string }

func (e *ValidationError) Error() string { return e.Detail }

func isSystemCode(code string) bool {
	switch strings.TrimSpace(strings.ToLower(code)) {
	case "sma", "ema", "wma", "rma", "smma", "dema", "tema",
		"vwap", "session_vwap", "bbands", "bollinger", "donchian", "sar", "supertrend",
		"rsi", "macd", "atr", "adx", "cci", "mfi", "obv",
		"stoch", "stochastic", "willr", "williams_r", "aroon", "roc", "mom":
		return true
	}
	return false
}

// UpsertInput describes a custom Luau indicator version to create or update.
type UpsertInput struct {
	Code         string           `json:"code"`
	Name         string           `json:"name" presence:"optional"`
	Description  string           `json:"description" presence:"optional"`
	Source       string           `json:"source"`
	Scale        string           `json:"scale" presence:"optional"`
	OutputType   string           `json:"output_type" presence:"optional"`
	Outputs      []any            `json:"outputs" presence:"optional"`
	ParamsSchema []map[string]any `json:"params_schema" presence:"optional"`
	Parameters   []map[string]any `json:"parameters" presence:"optional"`
	Params       []map[string]any `json:"params" presence:"optional"`
	MinBars      int              `json:"min_bars" presence:"optional"`
	IsPublic     *bool            `json:"is_public" presence:"optional"`
}

// CustomIndicatorView is returned by CreateIndicator and FetchIndicatorVersion.
type CustomIndicatorView struct {
	ID           uuid.UUID        `json:"id"`
	Code         string           `json:"code"`
	Name         string           `json:"name"`
	Description  string           `json:"description"`
	IsPublic     bool             `json:"is_public"`
	VersionHash  string           `json:"version_hash"`
	Source       string           `json:"source"`
	Language     string           `json:"language"`
	Scale        string           `json:"scale"`
	OutputType   string           `json:"output_type"`
	Outputs      []map[string]any `json:"outputs"`
	ParamsSchema []map[string]any `json:"params_schema"`
	MinBars      int              `json:"min_bars"`
	CreatedAt    web.Timestamp    `json:"created_at"`
}

// Store persists custom Luau indicators and their immutable versions.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore wraps a pgxpool for custom indicator CRUD.
func NewStore(pool *pgxpool.Pool) *Store {
	if pool == nil {
		return nil
	}
	return &Store{pool: pool}
}

func validateUpsert(in UpsertInput) (UpsertInput, error) {
	in.Code = strings.TrimSpace(strings.ToLower(in.Code))
	if !codeRe.MatchString(in.Code) {
		return in, &ValidationError{"Код индикатора должен состоять из латиницы в нижнем регистре, цифр и _ (2–64 символа, начинается с буквы)"}
	}
	if isSystemCode(in.Code) {
		return in, &ValidationError{"Код " + in.Code + " занят встроенным системным индикатором"}
	}
	if strings.TrimSpace(in.Source) == "" {
		return in, &ValidationError{"Исходный код индикатора не может быть пустым"}
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		in.Name = in.Code
	}
	if len([]rune(in.Name)) > 120 {
		return in, &ValidationError{"Название индикатора не должно превышать 120 символов"}
	}
	in.Scale = strings.TrimSpace(strings.ToLower(in.Scale))
	if in.Scale == "" {
		in.Scale = "price"
	}
	if in.Scale != "price" && in.Scale != "separate" {
		return in, &ValidationError{"scale должен быть price или separate"}
	}
	in.OutputType = strings.TrimSpace(strings.ToLower(in.OutputType))
	if in.OutputType == "" {
		in.OutputType = "line"
	}
	switch in.OutputType {
	case "line", "histogram", "band", "composite", "segments":
	default:
		return in, &ValidationError{"output_type должен быть line, histogram, band, composite или segments"}
	}
	if in.MinBars < 0 {
		return in, &ValidationError{"min_bars не может быть отрицательным"}
	}
	return in, nil
}

func hashIndicatorVersion(indicatorID uuid.UUID, source, scale, outputType string, outputsJSON, paramsJSON []byte, minBars int) string {
	h := sha256.New()
	h.Write([]byte(indicatorID.String()))
	h.Write([]byte{0})
	h.Write([]byte(source))
	h.Write([]byte{0})
	h.Write([]byte(scale))
	h.Write([]byte{0})
	h.Write([]byte(outputType))
	h.Write([]byte{0})
	h.Write(outputsJSON)
	h.Write([]byte{0})
	h.Write(paramsJSON)
	h.Write([]byte(fmt.Sprintf("%d", minBars)))
	return hex.EncodeToString(h.Sum(nil))
}

// UpsertForUser creates a custom indicator or appends and activates a new
// immutable version on an existing indicator owned by user (or any for admin).
func (s *Store) UpsertForUser(ctx context.Context, user auth.User, in UpsertInput) (CustomIndicatorView, error) {
	if s == nil || s.pool == nil {
		return CustomIndicatorView{}, errors.New("indicator store is not configured")
	}
	valid, err := validateUpsert(in)
	if err != nil {
		return CustomIndicatorView{}, err
	}
	normOutputs := normalizeOutputs(valid.Outputs)
	if len(normOutputs) == 0 {
		if valid.OutputType == "segments" {
			normOutputs = []map[string]any{{"key": "segments", "name": "segments"}}
		} else {
			normOutputs = []map[string]any{{"key": "value", "name": "value"}}
		}
	}
	rawParams := valid.ParamsSchema
	if len(rawParams) == 0 && len(valid.Parameters) > 0 {
		rawParams = valid.Parameters
	}
	if len(rawParams) == 0 && len(valid.Params) > 0 {
		rawParams = valid.Params
	}
	anyParams := make([]any, 0, len(rawParams))
	for _, p := range rawParams {
		anyParams = append(anyParams, p)
	}
	normParams := normalizeParameters(anyParams)
	outputsJSON, _ := json.Marshal(normOutputs)
	paramsJSON, _ := json.Marshal(normParams)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CustomIndicatorView{}, err
	}
	defer tx.Rollback(ctx)

	var indicatorID uuid.UUID
	var ownerID *uuid.UUID
	var existingPublic bool
	err = tx.QueryRow(ctx, `
		SELECT id, owner_user_id, is_public
		FROM backtestthis.indicators WHERE code = $1 FOR UPDATE`, valid.Code).
		Scan(&indicatorID, &ownerID, &existingPublic)
	isPublic := false
	if valid.IsPublic != nil {
		isPublic = *valid.IsPublic
	}
	if errors.Is(err, pgx.ErrNoRows) {
		indicatorID = uuid.New()
		_, err = tx.Exec(ctx, `
			INSERT INTO backtestthis.indicators (id, code, name, description, owner_user_id, is_public)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			indicatorID, valid.Code, valid.Name, valid.Description, user.ID, isPublic)
		if err != nil {
			return CustomIndicatorView{}, err
		}
	} else if err != nil {
		return CustomIndicatorView{}, err
	} else {
		if user.Role != "admin" && (ownerID == nil || *ownerID != user.ID) {
			return CustomIndicatorView{}, ErrForbidden
		}
		if valid.IsPublic == nil {
			isPublic = existingPublic
		}
	}

	versionHash := hashIndicatorVersion(indicatorID, valid.Source, valid.Scale, valid.OutputType, outputsJSON, paramsJSON, valid.MinBars)
	_, err = tx.Exec(ctx, `
		INSERT INTO backtestthis.indicator_versions
			(version_hash, indicator_id, source, language, scale, output_type, outputs, params_schema, min_bars)
		VALUES ($1, $2, $3, 'luau', $4, $5, $6, $7, $8)
		ON CONFLICT (version_hash) DO NOTHING`,
		versionHash, indicatorID, valid.Source, valid.Scale, valid.OutputType,
		json.RawMessage(outputsJSON), json.RawMessage(paramsJSON), valid.MinBars)
	if err != nil {
		return CustomIndicatorView{}, err
	}
	_, err = tx.Exec(ctx, `
		UPDATE backtestthis.indicators
		SET name = $2, description = $3, is_public = $4, active_version_hash = $5, updated_at = now()
		WHERE id = $1`,
		indicatorID, valid.Name, valid.Description, isPublic, versionHash)
	if err != nil {
		return CustomIndicatorView{}, err
	}
	var created time.Time
	_ = tx.QueryRow(ctx, `SELECT created_at FROM backtestthis.indicator_versions WHERE version_hash = $1`, versionHash).Scan(&created)
	if err := tx.Commit(ctx); err != nil {
		return CustomIndicatorView{}, err
	}
	return CustomIndicatorView{
		ID:           indicatorID,
		Code:         valid.Code,
		Name:         valid.Name,
		Description:  valid.Description,
		IsPublic:     isPublic,
		VersionHash:  versionHash,
		Source:       valid.Source,
		Language:     "luau",
		Scale:        valid.Scale,
		OutputType:   valid.OutputType,
		Outputs:      normOutputs,
		ParamsSchema: normParams,
		MinBars:      valid.MinBars,
		CreatedAt:    web.Timestamp(created),
	}, nil
}

// FetchVersion returns the active (by code) or specific (by version_hash)
// custom indicator version if readable by actor.
func (s *Store) FetchVersion(ctx context.Context, actor auth.Actor, code, versionHash string) (CustomIndicatorView, error) {
	if s == nil || s.pool == nil {
		return CustomIndicatorView{}, ErrNotFound
	}
	var v CustomIndicatorView
	var ownerID *uuid.UUID
	var outputsRaw, paramsRaw json.RawMessage
	var created time.Time
	var err error
	if strings.TrimSpace(versionHash) != "" {
		err = s.pool.QueryRow(ctx, `
			SELECT i.id, i.code, i.name, i.description, i.owner_user_id, i.is_public,
			       iv.version_hash, iv.source, iv.language, iv.scale, iv.output_type,
			       iv.outputs, iv.params_schema, iv.min_bars, iv.created_at
			FROM backtestthis.indicator_versions iv
			JOIN backtestthis.indicators i ON i.id = iv.indicator_id
			WHERE iv.version_hash = $1`, strings.TrimSpace(versionHash)).Scan(
			&v.ID, &v.Code, &v.Name, &v.Description, &ownerID, &v.IsPublic,
			&v.VersionHash, &v.Source, &v.Language, &v.Scale, &v.OutputType,
			&outputsRaw, &paramsRaw, &v.MinBars, &created)
	} else {
		err = s.pool.QueryRow(ctx, `
			SELECT i.id, i.code, i.name, i.description, i.owner_user_id, i.is_public,
			       iv.version_hash, iv.source, iv.language, iv.scale, iv.output_type,
			       iv.outputs, iv.params_schema, iv.min_bars, iv.created_at
			FROM backtestthis.indicators i
			JOIN backtestthis.indicator_versions iv ON iv.version_hash = i.active_version_hash
			WHERE i.code = $1`, strings.TrimSpace(strings.ToLower(code))).Scan(
			&v.ID, &v.Code, &v.Name, &v.Description, &ownerID, &v.IsPublic,
			&v.VersionHash, &v.Source, &v.Language, &v.Scale, &v.OutputType,
			&outputsRaw, &paramsRaw, &v.MinBars, &created)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomIndicatorView{}, ErrNotFound
	}
	if err != nil {
		return CustomIndicatorView{}, err
	}
	if actor.Kind == auth.KindSession && actor.User != nil {
		canRead := v.IsPublic || actor.User.Role == "admin" || (ownerID != nil && *ownerID == actor.User.ID)
		if !canRead {
			return CustomIndicatorView{}, ErrNotFound
		}
	} else if !v.IsPublic {
		return CustomIndicatorView{}, ErrNotFound
	}
	var outAny any
	_ = json.Unmarshal(outputsRaw, &outAny)
	v.Outputs = normalizeOutputs(outAny)
	var paramsAny any
	_ = json.Unmarshal(paramsRaw, &paramsAny)
	v.ParamsSchema = normalizeParameters(paramsAny)
	v.CreatedAt = web.Timestamp(created)
	return v, nil
}

// ListVisible returns active versions of every custom indicator readable by actor.
func (s *Store) ListVisible(ctx context.Context, actor auth.Actor) ([]CustomIndicatorView, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	isAdmin := actor.Kind == auth.KindSession && actor.User != nil && actor.User.Role == "admin"
	var userID *uuid.UUID
	if actor.Kind == auth.KindSession && actor.User != nil {
		id := actor.User.ID
		userID = &id
	}
	rows, err := s.pool.Query(ctx, `
		SELECT i.id, i.code, i.name, i.description, i.is_public,
		       iv.version_hash, iv.source, iv.language, iv.scale, iv.output_type,
		       iv.outputs, iv.params_schema, iv.min_bars, iv.created_at
		FROM backtestthis.indicators i
		JOIN backtestthis.indicator_versions iv ON iv.version_hash = i.active_version_hash
		WHERE $1::bool OR i.is_public OR ($2::uuid IS NOT NULL AND i.owner_user_id = $2)
		ORDER BY i.code`, isAdmin, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CustomIndicatorView{}
	for rows.Next() {
		var v CustomIndicatorView
		var outputsRaw, paramsRaw json.RawMessage
		var created time.Time
		if err := rows.Scan(
			&v.ID, &v.Code, &v.Name, &v.Description, &v.IsPublic,
			&v.VersionHash, &v.Source, &v.Language, &v.Scale, &v.OutputType,
			&outputsRaw, &paramsRaw, &v.MinBars, &created,
		); err != nil {
			return nil, err
		}
		var outAny any
		_ = json.Unmarshal(outputsRaw, &outAny)
		v.Outputs = normalizeOutputs(outAny)
		var paramsAny any
		_ = json.Unmarshal(paramsRaw, &paramsAny)
		v.ParamsSchema = normalizeParameters(paramsAny)
		v.CreatedAt = web.Timestamp(created)
		out = append(out, v)
	}
	return out, rows.Err()
}

// Delete removes a custom indicator owned by user (or any for admin).
func (s *Store) Delete(ctx context.Context, user auth.User, code string) error {
	if s == nil || s.pool == nil {
		return ErrNotFound
	}
	code = strings.TrimSpace(strings.ToLower(code))
	if code == "" {
		return &ValidationError{"Не указан code индикатора"}
	}
	var err error
	if user.Role == "admin" {
		_, err = s.pool.Exec(ctx, `DELETE FROM backtestthis.indicators WHERE code = $1`, code)
	} else {
		_, err = s.pool.Exec(ctx, `DELETE FROM backtestthis.indicators WHERE code = $1 AND owner_user_id = $2`, code, user.ID)
	}
	return err
}
