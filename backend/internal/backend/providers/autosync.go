package providers

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// catalogSyncInterval is how often the backend refreshes the public
// instrument catalogs. A boot-time exchange failure is repaired by the
// next tick, and one listing is a few hundred kilobytes.
const catalogSyncInterval = time.Hour

// catalogSyncTimeout bounds one provider's catalog refresh, so a slow
// exchange cannot hold the tick forever.
const catalogSyncTimeout = 2 * time.Minute

// publicCatalogProviders lists the providers whose catalog sync needs no
// stored connection or secret: the registry flags them, so adding a
// provider there is enough.
func publicCatalogProviders() []Spec {
	public := []Spec{}
	for _, spec := range Specs() {
		if spec.Sync && spec.PublicCatalog {
			public = append(public, spec)
		}
	}
	return public
}

// SyncPublicCatalogs refreshes the catalog of every public provider once.
// A failing exchange is logged and skipped: the others still sync, and
// the next tick retries. The counters are keyed by provider code.
func (s *Service) SyncPublicCatalogs(ctx context.Context) map[string]SyncCounters {
	results := map[string]SyncCounters{}
	for _, spec := range publicCatalogProviders() {
		if ctx.Err() != nil {
			return results
		}
		syncCtx, cancel := context.WithTimeout(ctx, catalogSyncTimeout)
		counters, err := s.SyncInstruments(syncCtx, spec.Code)
		cancel()
		if err != nil {
			slog.Warn("providers: catalog sync failed", "provider", spec.Code, "error", err)
			continue
		}
		slog.Info("providers: catalog synced", "provider", spec.Code,
			"total", counters.Total, "created", counters.Created,
			"updated", counters.Updated, "deactivated", counters.Deactivated)
		results[spec.Code] = counters
	}
	return results
}

type moexSpecUpdater interface {
	UpdateMOEXSpecs(ctx context.Context, equities, futures map[string]moexInstrumentSpec) (int, error)
}

// SyncMOEXSpecs refreshes tick_size, point_value, and lot_size for active
// MOEX symbols directly from public MOEX ISS boards (TQBR equities + FORTS
// futures). No Finam token is needed; failures are non-fatal.
func (s *Service) SyncMOEXSpecs(ctx context.Context) (int, error) {
	updater, ok := s.store.(moexSpecUpdater)
	if !ok || strings.TrimSpace(s.moexISSBase) == "" {
		return 0, nil
	}
	equities, eqErr := fetchMOEXISSSpecs(ctx, s.http, joinURL(s.moexISSBase,
		"/iss/engines/stock/markets/shares/boards/TQBR/securities.json?iss.meta=off&iss.only=securities&securities.columns=SECID,MINSTEP,LOTSIZE"),
		"", "LOTSIZE")
	if eqErr != nil {
		slog.Warn("providers: MOEX ISS TQBR specs unavailable", "error", eqErr)
		equities = map[string]moexInstrumentSpec{}
	}
	futures, futErr := fetchMOEXISSSpecs(ctx, s.http, joinURL(s.moexISSBase,
		"/iss/engines/futures/markets/forts/securities.json?iss.meta=off&iss.only=securities&securities.columns=SECID,MINSTEP,STEPPRICE,LOTVOLUME"),
		"STEPPRICE", "LOTVOLUME")
	if futErr != nil {
		slog.Warn("providers: MOEX ISS FORTS specs unavailable", "error", futErr)
		futures = map[string]moexInstrumentSpec{}
	}
	if len(equities) == 0 && len(futures) == 0 {
		if eqErr != nil {
			return 0, eqErr
		}
		return 0, futErr
	}
	updated, err := updater.UpdateMOEXSpecs(ctx, equities, futures)
	if err != nil {
		return 0, err
	}
	slog.Info("providers: MOEX ISS specs synced", "equities", len(equities), "futures", len(futures), "updated", updated)
	return updated, nil
}

// StartCatalogSync refreshes the public catalogs and MOEX ISS specs once in
// the background and again on every catalogSyncInterval tick until ctx ends.
// It returns at once: the startup path never waits on an exchange, so a slow
// or failing provider cannot keep the backend from serving.
func (s *Service) StartCatalogSync(ctx context.Context) {
	go func() {
		refresh := func() {
			s.SyncPublicCatalogs(ctx)
			syncCtx, cancel := context.WithTimeout(ctx, catalogSyncTimeout)
			if _, err := s.SyncMOEXSpecs(syncCtx); err != nil {
				slog.Warn("providers: MOEX specs sync failed", "error", err)
			}
			cancel()
		}
		refresh()
		ticker := time.NewTicker(catalogSyncInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refresh()
			}
		}
	}()
}
