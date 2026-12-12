package notes

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound says the note does not exist.
var ErrNotFound = errors.New("note not found")

// Filter narrows a ListNotes query. Every field is optional.
type Filter struct {
	DateFrom *string
	DateTo   *string
	Symbol   *string
	Author   *string
	Tag      *string
}

// Store reads and writes session notes.
type Store interface {
	ListNotes(ctx context.Context, filter Filter) ([]Note, error)
	GetNote(ctx context.Context, id uuid.UUID) (Note, error)
	InsertNote(ctx context.Context, n Note) (Note, error)
	UpdateNote(ctx context.Context, n Note) (Note, error)
	DeleteNote(ctx context.Context, id uuid.UUID) error
}

// PgStore is the PostgreSQL Store.
type PgStore struct {
	pool *pgxpool.Pool
}

// NewPgStore wraps a pgxpool as a Store.
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool}
}

// noteColumns reads every note field; note_date renders as the
// calendar date string the API contract promises.
const noteColumns = `id, to_char(note_date, 'YYYY-MM-DD') AS note_date, symbol,
	author_user_id, author, note_text, tags, rating, day_type, created_at, updated_at`

// ListNotes reads notes newest first: note_date DESC, created_at DESC.
func (s *PgStore) ListNotes(ctx context.Context, filter Filter) ([]Note, error) {
	query := `SELECT ` + noteColumns + ` FROM session_notes WHERE TRUE`
	args := []any{}
	if filter.DateFrom != nil {
		args = append(args, *filter.DateFrom)
		query += ` AND note_date >= $` + strconv.Itoa(len(args))
	}
	if filter.DateTo != nil {
		args = append(args, *filter.DateTo)
		query += ` AND note_date <= $` + strconv.Itoa(len(args))
	}
	if filter.Symbol != nil {
		args = append(args, *filter.Symbol)
		query += ` AND symbol = $` + strconv.Itoa(len(args))
	}
	if filter.Author != nil {
		args = append(args, *filter.Author)
		query += ` AND author = $` + strconv.Itoa(len(args))
	}
	if filter.Tag != nil {
		args = append(args, *filter.Tag)
		query += ` AND $` + strconv.Itoa(len(args)) + ` = ANY(tags)`
	}
	query += ` ORDER BY note_date DESC, created_at DESC`

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	notes := []Note{}
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		notes = append(notes, n)
	}
	return notes, rows.Err()
}

// GetNote reads one note by id.
func (s *PgStore) GetNote(ctx context.Context, id uuid.UUID) (Note, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+noteColumns+` FROM session_notes WHERE id = $1`, id)
	n, err := scanNote(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Note{}, ErrNotFound
	}
	if err != nil {
		return Note{}, err
	}
	return n, nil
}

// InsertNote inserts a note row and returns it as stored.
func (s *PgStore) InsertNote(ctx context.Context, n Note) (Note, error) {
	date, err := parseDate(n.NoteDate)
	if err != nil {
		return Note{}, err
	}
	row := s.pool.QueryRow(ctx, `
		INSERT INTO session_notes (note_date, symbol, author_user_id, author, note_text, tags, rating)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING `+noteColumns,
		date, n.Symbol, n.AuthorUserID, n.Author, n.NoteText, n.Tags, n.Rating)
	return scanNote(row)
}

// UpdateNote writes the note text, tags, and rating back. The note date
// and symbol are immutable and never written.
func (s *PgStore) UpdateNote(ctx context.Context, n Note) (Note, error) {
	row := s.pool.QueryRow(ctx, `
		UPDATE session_notes SET note_text = $2, tags = $3, rating = $4, updated_at = now()
		WHERE id = $1
		RETURNING `+noteColumns,
		n.ID, n.NoteText, n.Tags, n.Rating)
	updated, err := scanNote(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Note{}, ErrNotFound
	}
	if err != nil {
		return Note{}, err
	}
	return updated, nil
}

// DeleteNote removes one note; deleting an absent id is a no-op.
func (s *PgStore) DeleteNote(ctx context.Context, id uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM session_notes WHERE id = $1`, id)
	return err
}

func scanNote(row pgx.Row) (Note, error) {
	var n Note
	err := row.Scan(&n.ID, &n.NoteDate, &n.Symbol, &n.AuthorUserID, &n.Author, &n.NoteText,
		&n.Tags, &n.Rating, &n.DayType, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		return Note{}, err
	}
	return n, nil
}

// parseDate converts a validated YYYY-MM-DD string into the value the
// date column expects.
func parseDate(raw string) (time.Time, error) {
	return time.ParseInLocation(dateLayout, raw, time.UTC)
}
