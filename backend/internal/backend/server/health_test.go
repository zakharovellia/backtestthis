package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/runtimeclient"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
	"github.com/zakharovellia/backtestthis/backend/internal/buildinfo"
)

func TestHealthReportsBackendAndRuntimeVersion(t *testing.T) {
	origVer, origCommit, origBuilt := buildinfo.Version, buildinfo.Commit, buildinfo.BuiltAt
	t.Cleanup(func() {
		buildinfo.Version, buildinfo.Commit, buildinfo.BuiltAt = origVer, origCommit, origBuilt
	})
	buildinfo.Version = "release-20261222-1002-2e1423c"
	buildinfo.Commit = "2e1423c"
	buildinfo.BuiltAt = "2026-12-22T10:03:00Z"

	rt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"healthy","version":"release-20261222-1002-2e1423c","commit":"2e1423c"}`))
	}))
	defer rt.Close()

	h := server.New(server.Deps{Runtime: runtimeclient.New(rt.URL)})
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var body struct {
		Status    string `json:"status"`
		Version   string `json:"version"`
		Commit    string `json:"commit"`
		BuiltAt   string `json:"built_at"`
		StartedAt string `json:"started_at"`
		Runtime   struct {
			Status  string `json:"status"`
			Version string `json:"version"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Status != "healthy" || body.Version != buildinfo.Version || body.Commit != "2e1423c" || body.StartedAt == "" {
		t.Fatalf("unexpected backend health: %+v", body)
	}
	if body.Runtime.Status != "healthy" || body.Runtime.Version != buildinfo.Version {
		t.Fatalf("unexpected runtime health: %+v", body.Runtime)
	}
}
