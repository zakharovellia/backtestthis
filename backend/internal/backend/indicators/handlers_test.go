package indicators_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicators"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/runtimeclient"
)

// catalogStub serves the runtime /internal/v1/catalog answer with the
// system indicators plus three custom ones: public, owned by the caller,
// and owned by another user.
func catalogStub(t *testing.T) *httptest.Server {
	t.Helper()
	body := `{
		"system_indicators": [
			{"code": "sma", "name": "SMA", "kind": "system"},
			{"code": "rsi", "name": "RSI", "kind": "system"}
		],
		"user_indicators": [
			{"code": "shared_band", "name": "Shared band", "kind": "user", "is_public": true},
			{"code": "mine_only", "name": "Mine only", "kind": "user", "is_public": false},
			{"code": "stranger_secret", "name": "Stranger secret", "kind": "user", "is_public": false}
		]
	}`
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/v1/catalog" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(stub.Close)
	return stub
}

// fakeScope is the indicator visibility read over a fixed code set.
type fakeScope struct {
	visible map[string]bool
	erred   error
	asked   *uuid.UUID
}

func (f *fakeScope) VisibleIndicators(_ context.Context, userID *uuid.UUID) (map[string]bool, error) {
	f.asked = userID
	if f.erred != nil {
		return nil, f.erred
	}
	return f.visible, nil
}

func definitions(t *testing.T, h *indicators.Handlers, actor auth.Actor, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req = req.WithContext(auth.WithActor(req.Context(), actor))
	rec := httptest.NewRecorder()
	h.FetchDefinitions(rec, req)
	return rec
}

func codes(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	var body struct {
		Indicators []struct {
			Code string `json:"code"`
			Kind string `json:"kind"`
		} `json:"indicators"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("definitions body %q: %v", rec.Body.String(), err)
	}
	out := make([]string, 0, len(body.Indicators))
	for _, def := range body.Indicators {
		out = append(out, def.Kind+":"+def.Code)
	}
	sort.Strings(out)
	return out
}

func TestFetchDefinitionsKeepsOnlyVisibleCustomIndicators(t *testing.T) {
	stub := catalogStub(t)
	caller := auth.User{ID: uuid.New(), Login: "trader", Role: "trader"}
	scope := &fakeScope{visible: map[string]bool{"shared_band": true, "mine_only": true}}
	h := &indicators.Handlers{Runtime: runtimeclient.New(stub.URL), Scope: scope}

	rec := definitions(t, h, auth.Actor{Kind: auth.KindSession, User: &caller}, "/api/FetchIndicatorDefinitions")
	if rec.Code != http.StatusOK {
		t.Fatalf("definitions %d: %s", rec.Code, rec.Body.String())
	}
	got := codes(t, rec)
	want := []string{"system:rsi", "system:sma", "user:mine_only", "user:shared_band"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("definitions %v, want %v", got, want)
	}
	if scope.asked == nil || *scope.asked != caller.ID {
		t.Fatalf("visibility asked for %v, want the caller %s", scope.asked, caller.ID)
	}

	t.Run("include_user=false hides every custom indicator", func(t *testing.T) {
		scope.asked = nil
		rec := definitions(t, h, auth.Actor{Kind: auth.KindSession, User: &caller}, "/api/FetchIndicatorDefinitions?include_user=false")
		if rec.Code != http.StatusOK {
			t.Fatalf("definitions %d: %s", rec.Code, rec.Body.String())
		}
		got := codes(t, rec)
		if strings.Join(got, ",") != "system:rsi,system:sma" {
			t.Fatalf("definitions %v, want only the system ones", got)
		}
		if scope.asked != nil {
			t.Fatalf("visibility read despite include_user=false")
		}
	})

	t.Run("a service actor sees public custom indicators only", func(t *testing.T) {
		scope.asked = nil
		scope.visible = map[string]bool{"shared_band": true}
		rec := definitions(t, h, auth.Actor{Kind: auth.KindService}, "/api/FetchIndicatorDefinitions")
		if rec.Code != http.StatusOK {
			t.Fatalf("definitions %d: %s", rec.Code, rec.Body.String())
		}
		got := codes(t, rec)
		if strings.Join(got, ",") != "system:rsi,system:sma,user:shared_band" {
			t.Fatalf("definitions %v, want public custom indicators only", got)
		}
		if scope.asked != nil {
			t.Fatalf("service actor asked for user %v, want no user scope", *scope.asked)
		}
	})

	t.Run("missing scope hides every custom indicator", func(t *testing.T) {
		bare := &indicators.Handlers{Runtime: runtimeclient.New(stub.URL)}
		rec := definitions(t, bare, auth.Actor{Kind: auth.KindSession, User: &caller}, "/api/FetchIndicatorDefinitions")
		if rec.Code != http.StatusOK {
			t.Fatalf("definitions %d: %s", rec.Code, rec.Body.String())
		}
		if got := codes(t, rec); strings.Join(got, ",") != "system:rsi,system:sma" {
			t.Fatalf("definitions %v, want only the system ones", got)
		}
	})

	t.Run("an admin sees every custom indicator", func(t *testing.T) {
		admin := auth.User{ID: uuid.New(), Login: "boss", Role: "admin"}
		scope.asked = nil
		scope.visible = map[string]bool{"shared_band": true}
		rec := definitions(t, h, auth.Actor{Kind: auth.KindSession, User: &admin}, "/api/FetchIndicatorDefinitions")
		if rec.Code != http.StatusOK {
			t.Fatalf("definitions %d: %s", rec.Code, rec.Body.String())
		}
		got := codes(t, rec)
		want := []string{"system:rsi", "system:sma", "user:mine_only", "user:shared_band", "user:stranger_secret"}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("admin definitions %v, want %v", got, want)
		}
	})

	t.Run("a failing visibility read answers 503", func(t *testing.T) {
		broken := &indicators.Handlers{
			Runtime: runtimeclient.New(stub.URL),
			Scope:   &fakeScope{erred: context.Canceled},
		}
		rec := definitions(t, broken, auth.Actor{Kind: auth.KindSession, User: &caller}, "/api/FetchIndicatorDefinitions")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("definitions %d, want 503: %s", rec.Code, rec.Body.String())
		}
	})
}
