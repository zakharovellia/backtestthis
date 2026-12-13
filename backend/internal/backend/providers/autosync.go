package providers

import (
	"context"
	"log/slog"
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

// StartCatalogSync refreshes the public catalogs once in the background
// and again on every catalogSyncInterval tick until ctx ends. It returns
// at once: the startup path never waits on an exchange, so a slow or
// failing provider cannot keep the backend from serving.
func (s *Service) StartCatalogSync(ctx context.Context) {
	go func() {
		s.SyncPublicCatalogs(ctx)
		ticker := time.NewTicker(catalogSyncInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.SyncPublicCatalogs(ctx)
			}
		}
	}()
}
