package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Service limits of the module.
const (
	maxStreamSymbols = 20
	maxInstruments   = 20
	pnlHistoryLimit  = 100
	defaultJournal   = 100
	maxJournalLimit  = 500
)

// ServiceConfig carries the live tunables from the environment.
type ServiceConfig struct {
	Quota    int           // concurrent streams per user
	MaxHz    int           // frame send rate cap
	Refresh  time.Duration // watch/session/quota renewal cadence
	EntryTTL time.Duration // quota slot expiry
}

// Service owns the live business rules between HTTP, the stores, and the
// hot layer.
type Service struct {
	store    Store
	hot      market.Hot
	catalog  market.Store
	redis    Redis
	sessions Sessions
	accounts AccountSource
	cfg      ServiceConfig
	timing   streamTiming
	now      func() time.Time
}

// Sessions re-checks one session token for the stream revocation rule.
type Sessions interface {
	SessionActor(ctx context.Context, token string) (auth.Actor, error)
}

// AccountSource resolves the actor's primary account and builds its
// summary through the account service.
type AccountSource interface {
	PrimaryAccount(ctx context.Context, actor auth.Actor) (providers.Account, bool, error)
	Summary(ctx context.Context, actor auth.Actor, id uuid.UUID) (account.Summary, error)
}

// NewService wires the service over its dependencies.
func NewService(store Store, hot market.Hot, catalog market.Store, rdb Redis,
	sessions Sessions, accounts AccountSource, cfg ServiceConfig) *Service {
	return &Service{
		store: store, hot: hot, catalog: catalog, redis: rdb,
		sessions: sessions, accounts: accounts, cfg: cfg,
		timing: StreamTiming{Heartbeat: heartbeatSilence},
		now:    time.Now,
	}
}

// WithTiming overrides the stream cadence, for tests.
func (s *Service) WithTiming(timing streamTiming) *Service {
	s.timing = timing
	return s
}

// WithClock overrides the clock the watch marks and quota scores derive
// from, for tests.
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

// ValidationError carries a Russian 422 detail.
type ValidationError struct{ Detail string }

// Error returns the detail message.
func (e *ValidationError) Error() string { return e.Detail }

// resolveSymbols turns the query symbols or, without them, the
// instruments of the actor's active strategies into the deduplicated
// stream symbol list, validated against the active catalog.
func (s *Service) resolveSymbols(ctx context.Context, actor auth.Actor, raw []string) ([]string, error) {
	symbols := raw
	if len(symbols) == 0 {
		strategies, err := s.store.ActiveStrategies(ctx, actor.User.ID)
		if err != nil {
			return nil, err
		}
		for _, strategy := range strategies {
			for _, instrument := range strategy.Instruments {
				symbols = append(symbols, instrument.Symbol)
			}
		}
	}
	out := make([]string, 0, len(symbols))
	seen := map[string]struct{}{}
	for _, symbol := range symbols {
		if _, dup := seen[symbol]; dup {
			continue
		}
		seen[symbol] = struct{}{}
		out = append(out, symbol)
	}
	if len(out) > maxStreamSymbols {
		return nil, &ValidationError{fmt.Sprintf("Поток не может содержать более %d тикеров", maxStreamSymbols)}
	}
	resolver := market.SymbolResolver{Store: activeCatalog{s.catalog}}
	for _, symbol := range out {
		if _, err := resolver.Resolve(ctx, symbol, ""); err != nil {
			return nil, symbolError(symbol, err)
		}
	}
	return out, nil
}

// activeCatalog serves the resolver an active-only view of the catalog:
// the stream carries live quotes, so inactive symbols cannot resolve.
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

// symbolError renders a resolver outcome as a Russian 422 detail.
func symbolError(symbol string, err error) error {
	var ambiguous market.ErrAmbiguous
	switch {
	case errors.As(err, &ambiguous):
		return &ValidationError{ambiguous.Error()}
	case errors.Is(err, market.ErrNotFound):
		return &ValidationError{"Символ " + symbol + " не найден в каталоге или не активен"}
	}
	return err
}

// parseQuerySymbols splits the comma-separated symbols query and holds
// every ticker to the stream cap.
func parseQuerySymbols(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	symbols := []string{}
	for _, symbol := range strings.Split(raw, ",") {
		symbol = strings.TrimSpace(symbol)
		if symbol == "" {
			return nil, &ValidationError{"Список symbols содержит пустой тикер"}
		}
		symbols = append(symbols, symbol)
	}
	if len(symbols) > maxStreamSymbols {
		return nil, &ValidationError{fmt.Sprintf("Поток не может содержать более %d тикеров", maxStreamSymbols)}
	}
	return symbols, nil
}

// State answers the live showcase: the primary account summary, the
// strategies with their pnl history, and the open positions.
func (s *Service) State(ctx context.Context, actor auth.Actor) (*stateView, error) {
	strategies, err := s.store.ListStrategies(ctx, actor.User.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(strategies))
	for _, strategy := range strategies {
		ids = append(ids, strategy.ID)
	}
	points, err := s.store.PnlPoints(ctx, ids, pnlHistoryLimit)
	if err != nil {
		return nil, err
	}
	positions, err := s.store.ListPositions(ctx, actor.User.ID)
	if err != nil {
		return nil, err
	}
	view := stateView{
		Account:    s.accountJSON(ctx, actor),
		Strategies: []strategyView{},
		Positions:  []positionView{},
		UpdatedAt:  web.Timestamp(s.now()),
	}
	for _, strategy := range strategies {
		view.Strategies = append(view.Strategies, strategyViewOf(strategy, points[strategy.ID]))
	}
	for _, p := range positions {
		view.Positions = append(view.Positions, positionViewOf(p))
	}
	return &view, nil
}

// accountJSON marshals the primary active account summary, or nil when
// the actor has no account or the provider state is unavailable.
func (s *Service) accountJSON(ctx context.Context, actor auth.Actor) json.RawMessage {
	selected, ok, err := s.accounts.PrimaryAccount(ctx, actor)
	if err != nil {
		slog.Error("live state account lookup failed", "error", err)
		return nil
	}
	if !ok {
		return nil
	}
	summary, err := s.accounts.Summary(ctx, actor, selected.ID)
	if err != nil {
		slog.Error("live state account summary failed", "account_id", selected.ID, "error", err)
		return nil
	}
	payload, err := json.Marshal(summary)
	if err != nil {
		slog.Error("live state account summary did not marshal", "error", err)
		return nil
	}
	return payload
}

// strategyViewOf projects a strategy onto its JSON card.
func strategyViewOf(strategy Strategy, history []PnlPoint) strategyView {
	view := strategyView{
		ID:             strategy.ID,
		Name:           strategy.Name,
		Instruments:    strategy.Instruments,
		Status:         strategy.Status,
		RequiresManual: strategy.RequiresManual,
		Error:          strategy.Error,
		PnlHistory:     []pnlPointView{},
	}
	if strategy.Instruments == nil {
		view.Instruments = []Instrument{}
	}
	if strategy.HeartbeatAt != nil {
		heartbeat := web.Timestamp(*strategy.HeartbeatAt)
		view.HeartbeatAt = &heartbeat
	}
	for _, point := range history {
		view.PnlHistory = append(view.PnlHistory, pnlPointView{At: web.Timestamp(point.At), PnlPct: point.PnlPct})
	}
	return view
}

// positionViewOf projects a position onto its JSON card.
func positionViewOf(p Position) positionView {
	view := positionView{
		ID: p.ID, Status: p.Status, Symbol: p.Symbol, StrategyName: p.StrategyName,
		Side: p.Side, Qty: p.Qty, EntryPrice: p.EntryPrice,
		CurrentPrice: p.CurrentPrice, Pnl: p.Pnl, StopLoss: p.StopLoss, TakeProfit: p.TakeProfit,
		OpenedAt: web.Timestamp(p.OpenedAt), RequiresManual: p.RequiresManual,
	}
	if p.StrategyID != nil {
		view.StrategyID = *p.StrategyID
	}
	return view
}

// Journal answers one page of the execution journal of the actor's own
// strategies, the way every other live read is scoped to actor.User.ID.
func (s *Service) Journal(ctx context.Context, actor auth.Actor, filter JournalFilter) (*journalView, error) {
	if actor.User != nil {
		id := actor.User.ID
		filter.UserID = &id
	}
	entries, total, err := s.store.Journal(ctx, filter)
	if err != nil {
		return nil, err
	}
	view := journalView{Entries: []journalEntryView{}, Total: total}
	for _, entry := range entries {
		view.Entries = append(view.Entries, journalEntryView{
			ID: entry.ID, Kind: entry.Kind, At: web.Timestamp(entry.CreatedAt),
			StrategyID: entry.StrategyID, Symbol: entry.Symbol, Message: entry.Message,
		})
	}
	return &view, nil
}

func (s *Service) notifyControl(ctx context.Context, id uuid.UUID) {
	if n, ok := s.redis.(interface {
		NotifyControl(context.Context, string)
	}); ok {
		n.NotifyControl(ctx, id.String())
	}
}

// Pause flags one owned strategy paused.
func (s *Service) Pause(ctx context.Context, actor auth.Actor, id uuid.UUID) (Strategy, error) {
	st, err := s.store.PauseStrategy(ctx, actor.User.ID, id)
	if err == nil {
		s.notifyControl(ctx, id)
	}
	return st, err
}

// Resume clears the pause of one owned strategy.
func (s *Service) Resume(ctx context.Context, actor auth.Actor, id uuid.UUID) (Strategy, error) {
	st, err := s.store.ResumeStrategy(ctx, actor.User.ID, id)
	if err == nil {
		s.notifyControl(ctx, id)
	}
	return st, err
}

// Restart clears the error, refreshes the heartbeat, and resumes one
// owned strategy.
func (s *Service) Restart(ctx context.Context, actor auth.Actor, id uuid.UUID) (Strategy, error) {
	st, err := s.store.RestartStrategy(ctx, actor.User.ID, id)
	if err == nil {
		s.notifyControl(ctx, id)
	}
	return st, err
}

// SetInstruments validates and replaces the instrument set of one owned
// strategy.
func (s *Service) SetInstruments(ctx context.Context, actor auth.Actor, id uuid.UUID, in []InstrumentInput) (Strategy, error) {
	instruments, err := s.validateInstruments(ctx, in)
	if err != nil {
		return Strategy{}, err
	}
	st, err := s.store.SetInstruments(ctx, actor.User.ID, id, instruments)
	if err == nil {
		s.notifyControl(ctx, id)
	}
	return st, err
}

// card renders the strategy card with its pnl history.
func (s *Service) card(ctx context.Context, strategy Strategy) strategyView {
	points, err := s.store.PnlPoints(ctx, []uuid.UUID{strategy.ID}, pnlHistoryLimit)
	if err != nil {
		slog.Error("live strategy history read failed", "error", err)
		points = nil
	}
	return strategyViewOf(strategy, points[strategy.ID])
}

// SetInstrumentsInput is the body of SetLiveStrategyInstruments.
type SetInstrumentsInput struct {
	StrategyID  uuid.UUID
	Instruments []InstrumentInput
}

// InstrumentInput is one requested instrument with its optional
// exchange, whose spelling is canonicalized case-insensitively.
type InstrumentInput struct {
	Symbol   string `json:"symbol"`
	Exchange string `json:"exchange"`
}

// validateInstruments resolves every entry against the active catalog,
// canonicalizes the exchange, dedups by symbol, and keeps the stored
// shape without the exchange.
func (s *Service) validateInstruments(ctx context.Context, in []InstrumentInput) ([]Instrument, error) {
	if len(in) > maxInstruments {
		return nil, &ValidationError{fmt.Sprintf("Набор не может содержать более %d инструментов", maxInstruments)}
	}
	resolver := market.SymbolResolver{Store: activeCatalog{s.catalog}}
	out := []Instrument{}
	seen := map[string]struct{}{}
	for _, item := range in {
		symbol := strings.TrimSpace(item.Symbol)
		if symbol == "" {
			return nil, &ValidationError{"Символ инструмента не может быть пустым"}
		}
		exchange := strings.TrimSpace(item.Exchange)
		row, err := s.resolveInstrument(ctx, resolver, symbol, exchange)
		if err != nil {
			return nil, symbolErrorNamed(symbol, exchange, err)
		}
		if _, dup := seen[row.Symbol]; dup {
			continue
		}
		seen[row.Symbol] = struct{}{}
		out = append(out, Instrument{Symbol: row.Symbol})
	}
	return out, nil
}

// resolveInstrument matches one instrument to a catalog row. With no
// exchange the symbol must sit on exactly one active exchange; with one,
// the spelling is matched case-insensitively.
func (s *Service) resolveInstrument(ctx context.Context, resolver market.SymbolResolver, symbol, exchange string) (market.Symbol, error) {
	if exchange == "" {
		return resolver.Resolve(ctx, symbol, "")
	}
	rows, err := s.catalog.SymbolsByName(ctx, symbol)
	if err != nil {
		return market.Symbol{}, err
	}
	for _, row := range rows {
		if strings.EqualFold(row.Exchange, exchange) && row.IsActive {
			return row, nil
		}
	}
	return market.Symbol{}, market.ErrNotFound
}

// symbolErrorNamed renders an instrument resolution outcome, naming the
// requested exchange when there was one.
func symbolErrorNamed(symbol, exchange string, err error) error {
	var ambiguous market.ErrAmbiguous
	var detail string
	if errors.As(err, &ambiguous) {
		detail = ambiguous.Error()
	} else if errors.Is(err, market.ErrNotFound) {
		if exchange == "" {
			detail = "Символ " + symbol + " не найден в каталоге или не активен"
		} else {
			detail = "Символ " + symbol + " не найден на бирже " + exchange
		}
	} else {
		return err
	}
	return &ValidationError{detail}
}
