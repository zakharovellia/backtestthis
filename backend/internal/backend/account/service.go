package account

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Providers is what the account service needs from the providers module.
type Providers interface {
	Accounts(ctx context.Context, actor auth.Actor) ([]providers.Account, error)
	VisibleAccount(ctx context.Context, actor auth.Actor, id uuid.UUID) (providers.Account, error)
	AccountState(ctx context.Context, account providers.Account) (providers.StateResult, error)
}

// historyWindow is the span of one summary's equity history.
const historyWindow = 24 * time.Hour

// historyLimit caps the points of one equity history.
const historyLimit = 100

// Service owns the account summary rules between HTTP, the cache, the
// provider state readers, and the snapshot store.
type Service struct {
	providers        Providers
	store            Store
	cache            Cache
	cacheTTL         time.Duration
	snapshotInterval time.Duration
}

// NewService wires the service over its dependencies. A non-positive
// cacheTTL switches the cache off.
func NewService(p Providers, store Store, cache Cache, cacheTTL, snapshotInterval time.Duration) *Service {
	return &Service{
		providers:        p,
		store:            store,
		cache:            cache,
		cacheTTL:         cacheTTL,
		snapshotInterval: snapshotInterval,
	}
}

// Summaries lists the summary of every account the actor may see. A
// provider failure for one account degrades that summary to zero
// metrics and never fails the list.
func (s *Service) Summaries(ctx context.Context, actor auth.Actor) ([]Summary, error) {
	accounts, err := s.providers.Accounts(ctx, actor)
	if err != nil {
		return nil, err
	}
	summaries := make([]Summary, 0, len(accounts))
	for _, account := range accounts {
		summary, err := s.summaryOf(ctx, account, false)
		if err != nil {
			return nil, err
		}
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

// Summary answers one visible account's summary with strict metrics:
// provider failures propagate to the status mapping.
func (s *Service) Summary(ctx context.Context, actor auth.Actor, id uuid.UUID) (Summary, error) {
	account, err := s.providers.VisibleAccount(ctx, actor, id)
	if err != nil {
		return Summary{}, err
	}
	return s.summaryOf(ctx, account, true)
}

// summaryOf builds one summary; strict controls whether a provider
// failure propagates or degrades to zero metrics. The snapshot is
// considered before the history is read, so a fresh read sees its own
// point.
func (s *Service) summaryOf(ctx context.Context, account providers.Account, strict bool) (Summary, error) {
	metrics, err := s.readMetrics(ctx, account, strict)
	if err != nil {
		return Summary{}, err
	}
	history := s.historyOf(ctx, account.ID)
	return Summary{
		AccountID:         account.ID.String(),
		Provider:          account.ProviderCode,
		Label:             account.Label,
		ExternalAccountID: account.ExternalAccountID,
		Currency:          account.Currency,
		Equity:            metrics.Equity,
		DayPnl:            metrics.DayPnl,
		OpenPnl:           metrics.OpenPnl,
		MarginPct:         metrics.MarginPct,
		EquityHistory:     history,
	}, nil
}

// readMetrics reads one account's live metrics: the cache first, then
// the provider, and the snapshot after every fresh read. In strict
// mode every provider failure propagates to the status mapping;
// otherwise every failure degrades to zero metrics, silently for the
// unsupported-provider outcome.
func (s *Service) readMetrics(ctx context.Context, account providers.Account, strict bool) (Metrics, error) {
	if s.cacheTTL > 0 {
		cached, hit, err := s.cache.Get(ctx, account.ID)
		if err != nil {
			slog.Warn("account: cache unavailable", "account_id", account.ID, "error", err)
		} else if hit {
			return cached, nil
		}
	}
	state, err := s.providers.AccountState(ctx, account)
	if err != nil {
		if strict {
			return Metrics{}, err
		}
		if !errors.Is(err, providers.ErrStateUnsupported) {
			slog.Warn("account: provider state unavailable",
				"account_id", account.ID, "provider", account.ProviderCode, "error", err)
		}
		return Metrics{}, nil
	}
	m := Metrics{Equity: state.Equity, DayPnl: state.DayPnl, OpenPnl: state.OpenPnl, MarginPct: state.MarginPct}
	if s.cacheTTL > 0 {
		if err := s.cache.Set(ctx, account.ID, m); err != nil {
			slog.Warn("account: metrics not cached", "account_id", account.ID, "error", err)
		}
	}
	s.considerSnapshot(ctx, account.ID, m)
	return m, nil
}

// considerSnapshot inserts one snapshot when the account has none or
// the newest one is at least the interval old. A failure warns and
// never fails the read.
func (s *Service) considerSnapshot(ctx context.Context, accountID uuid.UUID, m Metrics) {
	last, exists, err := s.store.LatestSnapshotAt(ctx, accountID)
	if err != nil {
		slog.Warn("account: snapshot check unavailable", "account_id", accountID, "error", err)
		return
	}
	now := time.Now().UTC()
	if exists && now.Sub(last) < s.snapshotInterval {
		return
	}
	if err := s.store.InsertSnapshot(ctx, accountID, m); err != nil {
		slog.Warn("account: snapshot not stored", "account_id", accountID, "error", err)
	}
}

// historyOf reads the 24-hour history of one account from the store,
// oldest point first; a store failure degrades to an empty history.
func (s *Service) historyOf(ctx context.Context, accountID uuid.UUID) []HistoryPoint {
	snapshots, err := s.store.History(ctx, accountID, time.Now().UTC().Add(-historyWindow), historyLimit)
	if err != nil {
		slog.Warn("account: history unavailable", "account_id", accountID, "error", err)
		return []HistoryPoint{}
	}
	points := make([]HistoryPoint, 0, len(snapshots))
	for _, snapshot := range snapshots {
		points = append(points, HistoryPoint{At: web.Timestamp(snapshot.CreatedAt), Equity: snapshot.Equity})
	}
	return points
}
