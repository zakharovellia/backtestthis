package templates

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store errors separate the outcomes callers branch on from
// infrastructure failures, which always answer 503.
var (
	ErrNotFound      = errors.New("template not found")
	ErrDuplicateName = errors.New("duplicate template name")
)

// Store reads and writes instrument templates.
type Store interface {
	ListTemplates(ctx context.Context, userID *uuid.UUID) ([]Template, error)
	GetTemplate(ctx context.Context, id uuid.UUID) (Template, error)
	InsertTemplate(ctx context.Context, t Template) (Template, error)
	UpdateTemplate(ctx context.Context, t Template) (Template, error)
	DeleteTemplate(ctx context.Context, id uuid.UUID) error
}

// PgStore is the PostgreSQL Store.
type PgStore struct {
	pool *pgxpool.Pool
}

// NewPgStore wraps a pgxpool as a Store.
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool}
}

const templateColumns = `id, user_id, name, instruments, is_system, created_at, updated_at`

// ListTemplates reads templates visible to one owner: every template for
// a service client (nil userID), own and system templates otherwise.
// System templates come first, then lower(name), then creation order.
func (s *PgStore) ListTemplates(ctx context.Context, userID *uuid.UUID) ([]Template, error) {
	query := `SELECT ` + templateColumns + ` FROM instrument_templates`
	args := []any{}
	if userID != nil {
		query += ` WHERE is_system OR user_id = $1`
		args = append(args, *userID)
	}
	rows, err := s.pool.Query(ctx, query+` ORDER BY is_system DESC, lower(name), created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	templates := []Template{}
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		templates = append(templates, t)
	}
	return templates, rows.Err()
}

// GetTemplate reads one template by id.
func (s *PgStore) GetTemplate(ctx context.Context, id uuid.UUID) (Template, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+templateColumns+` FROM instrument_templates WHERE id = $1`, id)
	t, err := scanTemplate(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Template{}, ErrNotFound
	}
	if err != nil {
		return Template{}, err
	}
	return t, nil
}

// InsertTemplate inserts a template row; a name collision with another
// template of the same owner reports ErrDuplicateName.
func (s *PgStore) InsertTemplate(ctx context.Context, t Template) (Template, error) {
	instruments, err := json.Marshal(t.Instruments)
	if err != nil {
		return Template{}, err
	}
	row := s.pool.QueryRow(ctx, `
		INSERT INTO instrument_templates (user_id, name, instruments, is_system)
		VALUES ($1, $2, $3, $4)
		RETURNING `+templateColumns,
		t.UserID, t.Name, instruments, t.IsSystem)
	created, err := scanTemplate(row)
	if err != nil {
		return Template{}, mapInsertError(err)
	}
	return created, nil
}

// UpdateTemplate writes the name and instruments of one template back.
func (s *PgStore) UpdateTemplate(ctx context.Context, t Template) (Template, error) {
	instruments, err := json.Marshal(t.Instruments)
	if err != nil {
		return Template{}, err
	}
	row := s.pool.QueryRow(ctx, `
		UPDATE instrument_templates SET name = $2, instruments = $3, updated_at = now()
		WHERE id = $1
		RETURNING `+templateColumns,
		t.ID, t.Name, instruments)
	updated, err := scanTemplate(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Template{}, ErrNotFound
	}
	if err != nil {
		return Template{}, mapInsertError(err)
	}
	return updated, nil
}

// DeleteTemplate removes one template; deleting an absent id is a no-op.
func (s *PgStore) DeleteTemplate(ctx context.Context, id uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM instrument_templates WHERE id = $1`, id)
	return err
}

func scanTemplate(row pgx.Row) (Template, error) {
	var t Template
	var raw json.RawMessage
	err := row.Scan(&t.ID, &t.UserID, &t.Name, &raw, &t.IsSystem, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return Template{}, err
	}
	t.Instruments = []Instrument{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &t.Instruments); err != nil {
			return Template{}, err
		}
	}
	return t, nil
}

// uniqueViolation is the PostgreSQL error code for unique constraints.
const uniqueViolation = "23505"

// mapInsertError converts a unique violation on the template name to
// ErrDuplicateName and passes everything else through.
func mapInsertError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ErrDuplicateName
	}
	return err
}
