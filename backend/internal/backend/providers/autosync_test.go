package providers

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/vault"
)

// recordingStore is a Service Store that records the syncs it receives.
// The other methods are unreachable on the paths under test.
type recordingStore struct {
	Store

	mu        sync.Mutex
	endpoints map[string]string
	synced    map[string][]FetchedInstrument
	syncs     map[string]int
}

func newRecordingStore(endpoints map[string]string) *recordingStore {
	return &recordingStore{
		endpoints: endpoints,
		synced:    map[string][]FetchedInstrument{},
		syncs:     map[string]int{},
	}
}

func (s *recordingStore) ActiveEndpoint(_ context.Context, providerCode, channel string) (string, bool, error) {
	url, ok := s.endpoints[providerCode+"/"+channel]
	return url, ok, nil
}

func (s *recordingStore) SyncInstruments(_ context.Context, providerCode string, instruments []FetchedInstrument) (SyncCounters, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.synced[providerCode] = instruments
	s.syncs[providerCode]++
	return SyncCounters{Total: len(instruments), Created: len(instruments)}, nil
}

// syncCount reports how many syncs one provider received.
func (s *recordingStore) syncCount(providerCode string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.syncs[providerCode]
}

func testCatalogVault(t *testing.T) *vault.Vault {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	v, err := vault.NewFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// bybitAndHyperliquidStubs serves both public listings: one Bybit page and
// the Hyperliquid meta universe.
func bybitAndHyperliquidStubs(t *testing.T) (bybitURL, hyperliquidURL string) {
	t.Helper()
	bybit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(bybitListingPage2))
	}))
	hyperliquid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(hyperliquidMetaLive))
	}))
	t.Cleanup(bybit.Close)
	t.Cleanup(hyperliquid.Close)
	return bybit.URL, hyperliquid.URL
}

// TestSyncPublicCatalogsRefreshesBothProviders proves one pass fetches and
// applies the catalog of every public provider and touches nothing else.
func TestSyncPublicCatalogsRefreshesBothProviders(t *testing.T) {
	bybitURL, hyperliquidURL := bybitAndHyperliquidStubs(t)
	store := newRecordingStore(map[string]string{
		"bybit/trading":       bybitURL,
		"hyperliquid/trading": hyperliquidURL,
		// Finam needs a secret and must never be auto-synced.
		"finam/trading": httptest.NewServer(http.NewServeMux()).URL,
	})
	svc := NewService(store, testCatalogVault(t), nil, nil)

	results := svc.SyncPublicCatalogs(context.Background())

	if got := store.synced["bybit"]; len(got) != 1 || got[0].Symbol != "SOLUSDT" || got[0].Exchange != "BYBIT" {
		t.Fatalf("bybit catalog = %v", got)
	}
	if got := store.synced["hyperliquid"]; len(got) != 2 || got[0].Symbol != "BTC" || got[1].Symbol != "ETH" {
		t.Fatalf("hyperliquid catalog = %v", got)
	}
	if store.syncCount("finam") != 0 {
		t.Fatal("finam was synced without a service connection")
	}
	if len(results) != 2 || results["bybit"].Total != 1 || results["hyperliquid"].Total != 2 {
		t.Fatalf("results = %v", results)
	}
}

// TestSyncPublicCatalogsIsolatesFailures proves a failing exchange is
// logged and skipped while the other one still lands, so the periodic tick
// recovers on its own.
func TestSyncPublicCatalogsIsolatesFailures(t *testing.T) {
	_, hyperliquidURL := bybitAndHyperliquidStubs(t)
	dead := httptest.NewServer(http.NewServeMux())
	deadURL := dead.URL
	dead.Close()
	store := newRecordingStore(map[string]string{
		"bybit/trading":       deadURL,
		"hyperliquid/trading": hyperliquidURL,
	})
	svc := NewService(store, testCatalogVault(t), nil, nil)

	results := svc.SyncPublicCatalogs(context.Background())

	if store.syncCount("bybit") != 0 {
		t.Fatal("the dead exchange reached the store")
	}
	if store.syncCount("hyperliquid") != 1 {
		t.Fatal("the reachable exchange was skipped")
	}
	if _, ok := results["bybit"]; ok {
		t.Fatalf("results report a failed provider: %v", results)
	}
}

// TestSyncPublicCatalogsUnconfiguredEndpoint proves a provider without the
// trading endpoint row fails that provider only; the 002 migration seeds
// the missing bybit row, and the tick retries.
func TestSyncPublicCatalogsUnconfiguredEndpoint(t *testing.T) {
	bybitURL, _ := bybitAndHyperliquidStubs(t)
	store := newRecordingStore(map[string]string{"bybit/trading": bybitURL})
	svc := NewService(store, testCatalogVault(t), nil, nil)

	results := svc.SyncPublicCatalogs(context.Background())

	if store.syncCount("bybit") != 1 {
		t.Fatal("the configured provider was skipped")
	}
	if _, ok := results["hyperliquid"]; ok {
		t.Fatalf("results report the unconfigured provider: %v", results)
	}
}

// TestStartCatalogSyncDoesNotBlockAndStops proves the startup path returns
// at once and syncs without waiting for listeners. The ticker goroutine is
// only checkable through the context: it exits when the context ends.
func TestStartCatalogSyncDoesNotBlockAndStops(t *testing.T) {
	bybitURL, hyperliquidURL := bybitAndHyperliquidStubs(t)
	store := newRecordingStore(map[string]string{
		"bybit/trading":       bybitURL,
		"hyperliquid/trading": hyperliquidURL,
	})
	svc := NewService(store, testCatalogVault(t), nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		svc.StartCatalogSync(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("StartCatalogSync blocked the caller")
	}

	// The first pass runs in the background and syncs both providers.
	deadline := time.Now().Add(5 * time.Second)
	for store.syncCount("bybit") == 0 || store.syncCount("hyperliquid") == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("first pass did not sync: bybit=%d hyperliquid=%d",
				store.syncCount("bybit"), store.syncCount("hyperliquid"))
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
}
