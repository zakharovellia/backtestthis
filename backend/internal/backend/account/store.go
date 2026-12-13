package account

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store reads and writes the account snapshots.
type Store interface {
	LatestSnapshotAt(ctx context.Context, accountID uuid.UUID) (time.Time, bool, error)
	InsertSnapshot(ctx context.Context, accountID uuid.UUID, m Metrics) error
	History(ctx context.Context, accountID uuid.UUID, since time.Time, limit int) ([]Snapshot, error)
}

// PgStore is the PostgreSQL Store.
type PgStore struct {
	pool *pgxpool.Pool
}

// NewPgStore wraps a pgxpool as a Store.
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool}
}

// LatestSnapshotAt reads the created_at of the account's newest
// snapshot row.
func (s *PgStore) LatestSnapshotAt(ctx context.Context, accountID uuid.UUID) (time.Time, bool, error) {
	var createdAt time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT created_at FROM account_snapshots WHERE account_id = $1
		ORDER BY created_at DESC LIMIT 1`, accountID).Scan(&createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return createdAt, true, nil
}

// InsertSnapshot writes one snapshot row with the fresh metrics.
func (s *PgStore) InsertSnapshot(ctx context.Context, accountID uuid.UUID, m Metrics) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO account_snapshots (account_id, equity, day_pnl, open_pnl, margin_pct)
		VALUES ($1, $2, $3, $4, $5)`,
		accountID, m.Equity, m.DayPnl, m.OpenPnl, m.MarginPct)
	return err
}

// History reads the account's snapshots inside the window, newest
// first, capped by the limit, and returns them oldest first.
func (s *PgStore) History(ctx context.Context, accountID uuid.UUID, since time.Time, limit int) ([]Snapshot, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT account_id, equity, day_pnl, open_pnl, margin_pct, created_at
		FROM account_snapshots WHERE account_id = $1 AND created_at >= $2
		ORDER BY created_at DESC LIMIT $3`,
		accountID, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	snapshots := []Snapshot{}
	for rows.Next() {
		var snapshot Snapshot
		if err := rows.Scan(&snapshot.AccountID, &snapshot.Equity, &snapshot.DayPnl,
			&snapshot.OpenPnl, &snapshot.MarginPct, &snapshot.CreatedAt); err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(snapshots)-1; i < j; i, j = i+1, j-1 {
		snapshots[i], snapshots[j] = snapshots[j], snapshots[i]
	}
	return snapshots, nil
}
