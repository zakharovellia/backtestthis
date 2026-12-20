package live

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound says the object does not exist or belongs to another user;
// the two are indistinguishable to the caller.
var ErrNotFound = errors.New("live object not found")

// ErrUnavailable marks an infrastructure failure before a stream opens;
// callers answer 503.
var ErrUnavailable = errors.New("live unavailable")

// JournalFilter narrows the execution journal read. UserID scopes the
// page to the strategies of one owner; nil reads the whole journal and
// belongs to internal callers only, since the HTTP service always scopes
// the read to the actor.
type JournalFilter struct {
	UserID *uuid.UUID
	Kind   *string
	From   *time.Time // inclusive
	To     *time.Time // exclusive
	Limit  int
	Offset int
}

// Store reads the live tables and applies the control mutations.
type Store interface {
	ListStrategies(ctx context.Context, userID uuid.UUID) ([]Strategy, error)
	ActiveStrategies(ctx context.Context, userID uuid.UUID) ([]Strategy, error)
	Strategy(ctx context.Context, userID, id uuid.UUID) (Strategy, error)
	PauseStrategy(ctx context.Context, userID, id uuid.UUID) (Strategy, error)
	ResumeStrategy(ctx context.Context, userID, id uuid.UUID) (Strategy, error)
	RestartStrategy(ctx context.Context, userID, id uuid.UUID) (Strategy, error)
	SetInstruments(ctx context.Context, userID, id uuid.UUID, instruments []Instrument) (Strategy, error)
	PnlPoints(ctx context.Context, ids []uuid.UUID, limit int) (map[uuid.UUID][]PnlPoint, error)
	ListPositions(ctx context.Context, userID uuid.UUID) ([]Position, error)
	Journal(ctx context.Context, filter JournalFilter) ([]JournalEntry, int, error)
}

// strategyReadColumns reads every strategy field without the alias the
// plain read adds; the mutation paths RETURNING it straight off the row.
const strategyReadColumns = `id, user_id, name, status, paused, heartbeat_at,
	error, requires_manual, instruments, created_at, updated_at`

const strategyColumns = `s.id, s.user_id, s.name, s.status, s.paused, s.heartbeat_at,
	s.error, s.requires_manual, s.instruments, s.created_at, s.updated_at`

// PgStore is the PostgreSQL Store over the live tables.
type PgStore struct {
	pool *pgxpool.Pool
}

// NewPgStore wraps a pgxpool as a Store.
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool}
}

func scanStrategy(row pgx.Row) (Strategy, error) {
	var (
		s           Strategy
		instruments []byte
	)
	err := row.Scan(&s.ID, &s.UserID, &s.Name, &s.Status, &s.Paused, &s.HeartbeatAt,
		&s.Error, &s.RequiresManual, &instruments, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return Strategy{}, err
	}
	if err := json.Unmarshal(instruments, &s.Instruments); err != nil {
		return Strategy{}, err
	}
	return s, nil
}

// ListStrategies reads every strategy of the user ordered by creation.
func (s *PgStore) ListStrategies(ctx context.Context, userID uuid.UUID) ([]Strategy, error) {
	return s.queryStrategies(ctx,
		`SELECT `+strategyColumns+` FROM strategy_runtime s WHERE s.user_id = $1 ORDER BY s.created_at, s.id`, userID)
}

// ActiveStrategies reads the running and paused strategies of the user.
func (s *PgStore) ActiveStrategies(ctx context.Context, userID uuid.UUID) ([]Strategy, error) {
	return s.queryStrategies(ctx,
		`SELECT `+strategyColumns+` FROM strategy_runtime s
		WHERE s.user_id = $1 AND s.status IN ('running', 'paused')
		ORDER BY s.created_at, s.id`, userID)
}

func (s *PgStore) queryStrategies(ctx context.Context, query string, args ...any) ([]Strategy, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	strategies := []Strategy{}
	for rows.Next() {
		strategy, err := scanStrategy(rows)
		if err != nil {
			return nil, err
		}
		strategies = append(strategies, strategy)
	}
	return strategies, rows.Err()
}

// Strategy reads one strategy owned by the user.
func (s *PgStore) Strategy(ctx context.Context, userID, id uuid.UUID) (Strategy, error) {
	return s.oneStrategy(ctx, userID, id, "")
}

// PauseStrategy flags the strategy paused. Unknown or foreign ids stay
// ErrNotFound.
func (s *PgStore) PauseStrategy(ctx context.Context, userID, id uuid.UUID) (Strategy, error) {
	return s.mutate(ctx, userID, id, `paused = true, status = 'paused'`)
}

// ResumeStrategy clears the pause and sets the status running.
func (s *PgStore) ResumeStrategy(ctx context.Context, userID, id uuid.UUID) (Strategy, error) {
	return s.mutate(ctx, userID, id, `paused = false, status = 'running'`)
}

// RestartStrategy clears the error and the manual gate, refreshes the
// heartbeat, and sets the status running.
func (s *PgStore) RestartStrategy(ctx context.Context, userID, id uuid.UUID) (Strategy, error) {
	return s.mutate(ctx, userID, id,
		`error = NULL, requires_manual = false, heartbeat_at = now(), paused = false, status = 'running'`)
}

// mutate applies one control mutation and returns the updated row.
func (s *PgStore) mutate(ctx context.Context, userID, id uuid.UUID, assignments string) (Strategy, error) {
	return s.oneStrategy(ctx, userID, id,
		`UPDATE strategy_runtime SET `+assignments+`, updated_at = now() WHERE id = $1 AND user_id = $2`)
}

// oneStrategy applies an optional mutation and reads the strategy row.
func (s *PgStore) oneStrategy(ctx context.Context, userID, id uuid.UUID, update string) (Strategy, error) {
	var query string
	if update == "" {
		query = `SELECT ` + strategyReadColumns + ` FROM strategy_runtime WHERE id = $1 AND user_id = $2`
	} else {
		query = update + ` RETURNING ` + strategyReadColumns
	}
	strategy, err := scanStrategy(s.pool.QueryRow(ctx, query, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Strategy{}, ErrNotFound
	}
	if err != nil {
		return Strategy{}, err
	}
	return strategy, nil
}

// SetInstruments replaces the instrument set of the strategy.
func (s *PgStore) SetInstruments(ctx context.Context, userID, id uuid.UUID, instruments []Instrument) (Strategy, error) {
	payload, err := json.Marshal(instruments)
	if err != nil {
		return Strategy{}, err
	}
	query := `UPDATE strategy_runtime SET instruments = $3::jsonb, updated_at = now()
		WHERE id = $1 AND user_id = $2 RETURNING ` + strategyReadColumns
	strategy, err := scanStrategy(s.pool.QueryRow(ctx, query, id, userID, payload))
	if errors.Is(err, pgx.ErrNoRows) {
		return Strategy{}, ErrNotFound
	}
	if err != nil {
		return Strategy{}, err
	}
	return strategy, nil
}

// PnlPoints reads the newest limit pnl points of every named strategy,
// oldest first.
func (s *PgStore) PnlPoints(ctx context.Context, ids []uuid.UUID, limit int) (map[uuid.UUID][]PnlPoint, error) {
	points := map[uuid.UUID][]PnlPoint{}
	if len(ids) == 0 {
		return points, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT strategy_id, at, pnl_pct FROM (
			SELECT strategy_id, at, pnl_pct,
				row_number() OVER (PARTITION BY strategy_id ORDER BY at DESC, id DESC) rn
			FROM strategy_pnl_points WHERE strategy_id = ANY($1)
		) ranked
		WHERE rn <= $2
		ORDER BY strategy_id, at`, ids, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var point PnlPoint
		if err := rows.Scan(&id, &point.At, &point.PnlPct); err != nil {
			return nil, err
		}
		points[id] = append(points[id], point)
	}
	return points, rows.Err()
}

// ListPositions reads the positions that ride on the user's strategies.
// A position whose strategy row was deleted keeps no owner and never
// appears.
func (s *PgStore) ListPositions(ctx context.Context, userID uuid.UUID) ([]Position, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT p.id, p.status, p.symbol, p.strategy_id, p.strategy_name, p.side,
			p.qty, p.entry_price, p.current_price, p.pnl, p.stop_loss, p.take_profit,
			p.stopped, p.opened_at, p.requires_manual
		FROM positions p JOIN strategy_runtime s ON s.id = p.strategy_id
		WHERE s.user_id = $1
		ORDER BY p.opened_at DESC, p.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	positions := []Position{}
	for rows.Next() {
		p := Position{}
		if err := rows.Scan(&p.ID, &p.Status, &p.Symbol, &p.StrategyID, &p.StrategyName, &p.Side,
			&p.Qty, &p.EntryPrice, &p.CurrentPrice, &p.Pnl, &p.StopLoss, &p.TakeProfit,
			&p.Stopped, &p.OpenedAt, &p.RequiresManual); err != nil {
			return nil, err
		}
		positions = append(positions, p)
	}
	return positions, rows.Err()
}

// Journal reads one page of the journal newest first, with the total
// count of the unpaginated filter. A nil kind, owner, or bound stays a
// wildcard.
func (s *PgStore) Journal(ctx context.Context, filter JournalFilter) ([]JournalEntry, int, error) {
	where := ` WHERE (@user_id::uuid IS NULL OR strategy_id IN (
			SELECT id FROM strategy_runtime WHERE user_id = @user_id::uuid))
		AND (@kind::text IS NULL OR kind = @kind::text)
		AND (@from::timestamptz IS NULL OR created_at >= @from)
		AND (@to::timestamptz IS NULL OR created_at < @to)`
	params := pgx.NamedArgs{
		"user_id": filter.UserID,
		"kind":    filter.Kind, "from": filter.From, "to": filter.To,
		"limit": filter.Limit, "offset": filter.Offset,
	}
	entries := []JournalEntry{}
	rows, err := s.pool.Query(ctx,
		`SELECT id, kind, strategy_id, symbol, message, created_at FROM execution_journal`+where+`
		ORDER BY created_at DESC, id DESC LIMIT @limit OFFSET @offset`, params)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		e := JournalEntry{}
		if err := rows.Scan(&e.ID, &e.Kind, &e.StrategyID, &e.Symbol, &e.Message, &e.CreatedAt); err != nil {
			return nil, 0, err
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var total int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM execution_journal`+where, params).Scan(&total); err != nil {
		return nil, 0, err
	}
	return entries, total, nil
}
