package notes

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
)

// Service errors separate the outcomes callers branch on from
// infrastructure failures, which always answer 503.
var (
	ErrForbidden = errors.New("note creation needs a session")
)

// ValidationError carries a Russian 422 detail.
type ValidationError struct{ Detail string }

// Error returns the detail message.
func (e *ValidationError) Error() string { return e.Detail }

// Limits of the note body.
const (
	noteMaxRunes = 10000
	maxTags      = 20
	ratingMin    = 1
	ratingMax    = 5
)

// dateLayout is the strict calendar date format of the API contract.
const dateLayout = "2006-01-02"

// Service owns the note business rules between HTTP and the store.
type Service struct {
	store   Store
	catalog market.Store
}

// NewService wires the service over its store and the symbol catalog.
func NewService(store Store, catalog market.Store) *Service {
	return &Service{store: store, catalog: catalog}
}

// List answers every note matching the filter, newest first. Notes are
// shared: every authenticated caller sees all of them.
func (s *Service) List(ctx context.Context, filter Filter) ([]Note, error) {
	return s.store.ListNotes(ctx, filter)
}

// Create validates the body and inserts a note authored by the session
// user's login. A service token carries no login, so creation answers
// 403.
func (s *Service) Create(ctx context.Context, actor auth.Actor, in CreateInput) (Note, error) {
	if actor.Kind != auth.KindSession || actor.User == nil {
		return Note{}, ErrForbidden
	}
	noteDate, err := validNoteDate(in.NoteDate)
	if err != nil {
		return Note{}, err
	}
	noteText, err := validNoteText(in.NoteText)
	if err != nil {
		return Note{}, err
	}
	symbol, err := s.optionalSymbol(ctx, in.Symbol)
	if err != nil {
		return Note{}, err
	}
	tags, err := validTags(tagsOf(in.Tags))
	if err != nil {
		return Note{}, err
	}
	rating, err := validRating(ratingOf(in.Rating))
	if err != nil {
		return Note{}, err
	}
	return s.store.InsertNote(ctx, Note{
		NoteDate: noteDate, Symbol: symbol,
		AuthorUserID: actor.User.ID, Author: actor.User.Login,
		NoteText: noteText, Tags: tags, Rating: rating,
	})
}

// Update merges a partial body into one note. Only the author or a
// service client may edit; the note date and symbol are immutable.
func (s *Service) Update(ctx context.Context, actor auth.Actor, in UpdateInput) (Note, error) {
	n, err := s.store.GetNote(ctx, in.ID)
	if err != nil {
		return Note{}, err
	}
	if actor.Kind == auth.KindSession {
		if actor.User == nil || n.AuthorUserID != actor.User.ID {
			return Note{}, ErrForbidden
		}
	}
	if in.NoteDate.Provided() {
		if in.NoteDate.IsNull() || in.NoteDate.Value() != n.NoteDate {
			return Note{}, &ValidationError{"Дата заметки неизменяема"}
		}
	}
	if in.Symbol.Provided() {
		symbol := ""
		if !in.Symbol.IsNull() {
			symbol = strings.TrimSpace(in.Symbol.Value())
		}
		if symbol != deref(n.Symbol) {
			return Note{}, &ValidationError{"Символ заметки неизменяем"}
		}
	}
	if v, ok := valueIfSet(in.NoteText); ok {
		noteText, err := validNoteText(v)
		if err != nil {
			return Note{}, err
		}
		n.NoteText = noteText
	}
	if v, ok := valueIfSet(in.Tags); ok {
		tags, err := validTags(v)
		if err != nil {
			return Note{}, err
		}
		n.Tags = tags
	}
	switch {
	case in.Rating.Provided() && in.Rating.IsNull():
		n.Rating = nil
	case in.Rating.Provided():
		rating, err := validRating(in.Rating.Value())
		if err != nil {
			return Note{}, err
		}
		n.Rating = rating
	}
	return s.store.UpdateNote(ctx, n)
}

// Delete removes one note; deleting an absent id is a no-op.
func (s *Service) Delete(ctx context.Context, actor auth.Actor, id uuid.UUID) error {
	n, err := s.store.GetNote(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if actor.Kind == auth.KindSession && (actor.User == nil || n.AuthorUserID != actor.User.ID) {
		return ErrForbidden
	}
	return s.store.DeleteNote(ctx, id)
}

// optionalSymbol validates an optional note symbol against the catalog:
// it must exist on at least one exchange; an ambiguous symbol is fine.
// Empty text and null both mean no symbol.
func (s *Service) optionalSymbol(ctx context.Context, symbol Optional[string]) (*string, error) {
	if !symbol.Provided() || symbol.IsNull() {
		return nil, nil
	}
	trimmed := strings.TrimSpace(symbol.Value())
	if trimmed == "" {
		return nil, nil
	}
	rows, err := s.catalog.SymbolsByName(ctx, trimmed)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, &ValidationError{"Символ " + trimmed + " не найден в каталоге"}
	}
	return &trimmed, nil
}

// validNoteDate holds the note date to the strict YYYY-MM-DD form.
func validNoteDate(raw string) (string, error) {
	_, err := time.ParseInLocation(dateLayout, raw, time.UTC)
	if err != nil {
		return "", &ValidationError{"Дата заметки должна быть в формате ГГГГ-ММ-ДД"}
	}
	return raw, nil
}

// validNoteText trims the note text and holds it to 1..10000 runes.
func validNoteText(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	switch n := utf8.RuneCountInString(text); {
	case n < 1:
		return "", &ValidationError{"Текст заметки не может быть пустым"}
	case n > noteMaxRunes:
		return "", &ValidationError{"Текст заметки не может превышать 10000 символов"}
	}
	return text, nil
}

// validTags trims every tag, drops empties, dedups keeping the first,
// and holds the list to 20 entries.
func validTags(in []string) ([]string, error) {
	tags := make([]string, 0, len(in))
	seen := map[string]struct{}{}
	for _, tag := range in {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		tags = append(tags, tag)
	}
	if len(tags) > maxTags {
		return nil, &ValidationError{"В заметке не может быть больше 20 тегов"}
	}
	return tags, nil
}

// validRating holds the rating to 1..5; 0 means no rating.
func validRating(value int) (*int, error) {
	if value == 0 {
		return nil, nil
	}
	if value < ratingMin || value > ratingMax {
		return nil, &ValidationError{"Оценка должна быть от 1 до 5 или 0"}
	}
	return &value, nil
}

// tagsOf reads the create body's tag list: absent or null means none.
func tagsOf(in Optional[[]string]) []string {
	if v, ok := valueIfSet(in); ok {
		return v
	}
	return nil
}

// ratingOf reads the create body's rating: absent or null means none.
func ratingOf(in Optional[int]) int {
	if v, ok := valueIfSet(in); ok {
		return v
	}
	return 0
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
