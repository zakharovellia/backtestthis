package indicators

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Scope reports which custom indicator codes one caller may read.
type Scope interface {
	VisibleIndicators(ctx context.Context, userID *uuid.UUID) (map[string]bool, error)
}

// PgScope reads the indicator ownership rows from PostgreSQL.
type PgScope struct {
	pool *pgxpool.Pool
}

// NewPgScope wraps a pgxpool as a Scope.
func NewPgScope(pool *pgxpool.Pool) *PgScope {
	return &PgScope{pool: pool}
}

// VisibleIndicators returns the public custom indicators plus the ones
// owned by userID. A nil userID keeps only the public ones.
func (s *PgScope) VisibleIndicators(ctx context.Context, userID *uuid.UUID) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT code FROM backtestthis.indicators
		WHERE is_public OR ($1::uuid IS NOT NULL AND owner_user_id = $1)`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	codes := map[string]bool{}
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		codes[code] = true
	}
	return codes, rows.Err()
}
