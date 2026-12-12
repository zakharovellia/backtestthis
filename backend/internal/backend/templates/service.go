package templates

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
)

// Service errors separate the outcomes callers branch on from
// infrastructure failures, which always answer 503.
var (
	ErrForbidden = errors.New("template creation needs a session")
	ErrSystem    = errors.New("system templates are read-only")
)

// ValidationError carries a Russian 422 detail.
type ValidationError struct{ Detail string }

// Error returns the detail message.
func (e *ValidationError) Error() string { return e.Detail }

// Limits of the template body.
const (
	nameMaxRunes   = 60
	maxInstruments = 50
)

// Service owns the template business rules between HTTP and the store.
type Service struct {
	store   Store
	catalog market.Store
	// resolver resolves a symbol named with an explicit exchange.
	resolver market.SymbolResolver
	// activeResolver resolves a symbol without an exchange over an
	// active-only view of the catalog.
	activeResolver market.SymbolResolver
}

// NewService wires the service over its store and the symbol catalog.
func NewService(store Store, catalog market.Store) *Service {
	return &Service{
		store:          store,
		catalog:        catalog,
		resolver:       market.SymbolResolver{Store: catalog},
		activeResolver: market.SymbolResolver{Store: activeCatalog{catalog}},
	}
}

// activeCatalog serves the resolver an active-only view of the catalog:
// a symbol without an exchange must sit on exactly one active exchange.
type activeCatalog struct {
	market.Store
}

func (a activeCatalog) SymbolsByName(ctx context.Context, symbol string) ([]market.Symbol, error) {
	rows, err := a.Store.SymbolsByName(ctx, symbol)
	if err != nil {
		return nil, err
	}
	active := []market.Symbol{}
	for _, row := range rows {
		if row.IsActive {
			active = append(active, row)
		}
	}
	return active, nil
}

// List answers the templates one caller sees: a session user gets own
// and system templates, a service client gets all of them.
func (s *Service) List(ctx context.Context, actor auth.Actor) ([]Template, error) {
	var userID *uuid.UUID
	if actor.Kind == auth.KindSession && actor.User != nil {
		id := actor.User.ID
		userID = &id
	}
	return s.store.ListTemplates(ctx, userID)
}

// Create validates the body and inserts a template for the session user.
// A service token carries no owner, so creation answers 403.
func (s *Service) Create(ctx context.Context, actor auth.Actor, in CreateInput) (Template, error) {
	if actor.Kind != auth.KindSession || actor.User == nil {
		return Template{}, ErrForbidden
	}
	name, err := validName(in.Name)
	if err != nil {
		return Template{}, err
	}
	instruments, err := s.validateInstruments(ctx, in.Instruments)
	if err != nil {
		return Template{}, err
	}
	userID := actor.User.ID
	return s.store.InsertTemplate(ctx, Template{
		UserID: &userID, Name: name, Instruments: instruments,
	})
}

// Update merges a partial body into one template. System templates are
// read-only; a template of another session user is indistinguishable
// from a missing one.
func (s *Service) Update(ctx context.Context, actor auth.Actor, in UpdateInput) (Template, error) {
	t, err := s.store.GetTemplate(ctx, in.ID)
	if err != nil {
		return Template{}, err
	}
	if err := checkOwnership(actor, t); err != nil {
		return Template{}, err
	}
	if v, ok := valueIfSet(in.Name); ok {
		name, err := validName(v)
		if err != nil {
			return Template{}, err
		}
		t.Name = name
	}
	if v, ok := valueIfSet(in.Instruments); ok {
		instruments, err := s.validateInstruments(ctx, v)
		if err != nil {
			return Template{}, err
		}
		t.Instruments = instruments
	}
	return s.store.UpdateTemplate(ctx, t)
}

// Delete removes one template; deleting an absent id is a no-op.
func (s *Service) Delete(ctx context.Context, actor auth.Actor, id uuid.UUID) error {
	t, err := s.store.GetTemplate(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := checkOwnership(actor, t); err != nil {
		return err
	}
	return s.store.DeleteTemplate(ctx, id)
}

// checkOwnership gates edits: system templates are read-only for every
// caller, a session user may only touch own templates, a service client
// may touch all of them.
func checkOwnership(actor auth.Actor, t Template) error {
	if t.IsSystem {
		return ErrSystem
	}
	if actor.Kind == auth.KindSession {
		if actor.User == nil || t.UserID == nil || *t.UserID != actor.User.ID {
			return ErrNotFound
		}
	}
	return nil
}

// validName trims the template name and holds it to 1..60 runes.
func validName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > nameMaxRunes {
		return "", &ValidationError{"Имя шаблона должно быть от 1 до 60 символов после обрезки пробелов"}
	}
	return name, nil
}

// validateInstruments resolves every entry against the catalog,
// canonicalizes the exchange code, and dedups canonical (symbol,
// exchange) pairs keeping the first.
func (s *Service) validateInstruments(ctx context.Context, in []Instrument) ([]Instrument, error) {
	if len(in) > maxInstruments {
		return nil, &ValidationError{fmt.Sprintf("Шаблон не может содержать более %d инструментов", maxInstruments)}
	}
	out := make([]Instrument, 0, len(in))
	seen := map[Instrument]struct{}{}
	for _, item := range in {
		symbol := strings.TrimSpace(item.Symbol)
		if symbol == "" {
			return nil, &ValidationError{"Символ инструмента не может быть пустым"}
		}
		exchange := strings.TrimSpace(item.Exchange)
		row, err := s.resolveInstrument(ctx, symbol, exchange)
		if err != nil {
			return nil, instrumentError(symbol, exchange, err)
		}
		canonical := Instrument{Symbol: symbol, Exchange: row.Exchange}
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		out = append(out, canonical)
	}
	return out, nil
}

// resolveInstrument matches one instrument to a catalog row. With no
// exchange the symbol must sit on exactly one active exchange; with one,
// the spelling is matched case-insensitively and the catalog's own code
// is returned.
func (s *Service) resolveInstrument(ctx context.Context, symbol, exchange string) (market.Symbol, error) {
	if exchange == "" {
		return s.activeResolver.Resolve(ctx, symbol, "")
	}
	rows, err := s.catalog.SymbolsByName(ctx, symbol)
	if err != nil {
		return market.Symbol{}, err
	}
	for _, row := range rows {
		if strings.EqualFold(row.Exchange, exchange) {
			return s.resolver.Resolve(ctx, symbol, row.Exchange)
		}
	}
	return market.Symbol{}, market.ErrNotFound
}

// instrumentError renders a resolver outcome as a Russian 422 detail.
func instrumentError(symbol, exchange string, err error) error {
	var ambiguous market.ErrAmbiguous
	switch {
	case errors.As(err, &ambiguous):
		return &ValidationError{ambiguous.Error()}
	case errors.Is(err, market.ErrNotFound):
		if exchange == "" {
			return &ValidationError{"Символ " + symbol + " не найден в каталоге"}
		}
		return &ValidationError{"Символ " + symbol + " не найден на бирже " + exchange}
	}
	return err
}
