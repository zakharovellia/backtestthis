package templates_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/templates"
)

const (
	adminCookieToken      = "admin-cookie-token-0123456789"
	traderCookieToken     = "trader-cookie-token-012345678"
	researcherCookieToken = "researcher-cookie-token-01234"
	bearerToken           = "svc-workspace-token-01234567"
	otherCookieToken      = "other-cookie-token-012345678"
)

type instrumentView struct {
	Symbol   string `json:"symbol"`
	Exchange string `json:"exchange"`
}

type templateView struct {
	ID          uuid.UUID        `json:"id"`
	Name        string           `json:"name"`
	Instruments []instrumentView `json:"instruments"`
	IsSystem    bool             `json:"is_system"`
	CreatedAt   string           `json:"created_at"`
	UpdatedAt   string           `json:"updated_at"`
}

type templatesView struct {
	Templates []templateView `json:"templates"`
}

// testServer is the route table over fakes plus the handles the tests
// need: the fake store and the seeded users.
type testServer struct {
	handler http.Handler
	store   *fakeStore
	users   map[string]auth.User
}

// newTemplatesServer builds the full route table over fakes, with three
// session cookies plus one service token.
func newTemplatesServer(store *fakeStore) *testServer {
	if store == nil {
		store = newFakeStore()
	}
	authStore := newFakeAuthStore()
	users := map[string]auth.User{
		"boss":    seedAuthUser(authStore, "boss", "admin", adminCookieToken),
		"worker":  seedAuthUser(authStore, "worker", "trader", traderCookieToken),
		"watcher": seedAuthUser(authStore, "watcher", "researcher", researcherCookieToken),
		"other":   seedAuthUser(authStore, "other", "trader", otherCookieToken),
	}
	authStore.tokens[auth.HashToken(bearerToken)] = auth.ServiceToken{Label: "workspace", Scopes: []string{"workspace"}}
	return &testServer{
		handler: server.New(server.Deps{
			Auth:      auth.NewService(authStore, nil, nil, auth.ServiceConfig{}),
			Templates: templates.NewService(store, newFakeCatalog()),
		}),
		store: store,
		users: users,
	}
}

func doRequest(t *testing.T, handler http.Handler, method, target string, opts ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for _, opt := range opts {
		opt(req)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func doJSONRequest(t *testing.T, handler http.Handler, method, target, body string, opts ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, opt := range opts {
		opt(req)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func withCookie(token string) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token}) }
}

func withBearer(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

func assertStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status %d, want %d (body: %s)", rec.Code, want, rec.Body.String())
	}
}

func assertDetail(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not the error shape: %v", rec.Body.String(), err)
	}
	if body.Detail != want {
		t.Errorf("detail %q, want %q", body.Detail, want)
	}
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("body %q does not decode: %v", rec.Body.String(), err)
	}
}

// seedTemplate stores a template directly, skipping the API.
func seedTemplate(store *fakeStore, t templates.Template) templates.Template {
	if t.ID == uuid.Nil {
		t.ID = uuid.New()
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = store.now()
		t.UpdatedAt = t.CreatedAt
	}
	if t.Instruments == nil {
		t.Instruments = []templates.Instrument{}
	}
	store.templates = append(store.templates, t)
	return t
}

func TestTemplatesRoleMatrix(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		target   string
		body     string
		opts     []func(*http.Request)
		wantCode int
	}{
		{"admin fetch", "GET", "/api/FetchInstrumentTemplates", "", []func(*http.Request){withCookie(adminCookieToken)}, 200},
		{"trader fetch", "GET", "/api/FetchInstrumentTemplates", "", []func(*http.Request){withCookie(traderCookieToken)}, 200},
		{"researcher fetch", "GET", "/api/FetchInstrumentTemplates", "", []func(*http.Request){withCookie(researcherCookieToken)}, 200},
		{"bearer fetch", "GET", "/api/FetchInstrumentTemplates", "", []func(*http.Request){withBearer(bearerToken)}, 200},
		{"anonymous fetch", "GET", "/api/FetchInstrumentTemplates", "", nil, 401},
		{"admin create", "POST", "/api/CreateInstrumentTemplate", `{"name":"a","instruments":[]}`, []func(*http.Request){withCookie(adminCookieToken)}, 200},
		{"researcher create", "POST", "/api/CreateInstrumentTemplate", `{"name":"a","instruments":[]}`, []func(*http.Request){withCookie(researcherCookieToken)}, 200},
		{"bearer create", "POST", "/api/CreateInstrumentTemplate", `{"name":"a","instruments":[]}`, []func(*http.Request){withBearer(bearerToken)}, 403},
		{"anonymous create", "POST", "/api/CreateInstrumentTemplate", `{"name":"a","instruments":[]}`, nil, 401},
		{"bearer create with broken body", "POST", "/api/CreateInstrumentTemplate", "{broken", []func(*http.Request){withBearer(bearerToken)}, 403},
		{"trader update", "PUT", "/api/UpdateInstrumentTemplate", `{"id":"` + uuid.NewString() + `"}`, []func(*http.Request){withCookie(traderCookieToken)}, 404},
		{"bearer update", "PUT", "/api/UpdateInstrumentTemplate", `{"id":"` + uuid.NewString() + `"}`, []func(*http.Request){withBearer(bearerToken)}, 404},
		{"anonymous update", "PUT", "/api/UpdateInstrumentTemplate", `{"id":"` + uuid.NewString() + `"}`, nil, 401},
		{"trader delete", "POST", "/api/DeleteInstrumentTemplate", `{"id":"` + uuid.NewString() + `"}`, []func(*http.Request){withCookie(traderCookieToken)}, 204},
		{"anonymous delete", "POST", "/api/DeleteInstrumentTemplate", `{"id":"` + uuid.NewString() + `"}`, nil, 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTemplatesServer(nil)
			var rec *httptest.ResponseRecorder
			if tt.method == "GET" {
				rec = doRequest(t, srv.handler, tt.method, tt.target, tt.opts...)
			} else {
				rec = doJSONRequest(t, srv.handler, tt.method, tt.target, tt.body, tt.opts...)
			}
			assertStatus(t, rec, tt.wantCode)
		})
	}
}

func TestFetchTemplatesEmptyArray(t *testing.T) {
	srv := newTemplatesServer(nil)
	rec := doRequest(t, srv.handler, "GET", "/api/FetchInstrumentTemplates", withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	if rec.Body.String() != `{"templates":[]}`+"\n" {
		t.Fatalf("empty list is not an empty array: %s", rec.Body.String())
	}
}

func TestCreateTemplate(t *testing.T) {
	srv := newTemplatesServer(nil)
	rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateInstrumentTemplate",
		`{"name":"  Breakout pair  ","instruments":[{"symbol":" SBER ","exchange":" moex "},{"symbol":"GAZP"}]}`,
		withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view templateView
	decodeBody(t, rec, &view)
	if view.Name != "Breakout pair" {
		t.Errorf("name %q, want trimmed %q", view.Name, "Breakout pair")
	}
	if view.ID == uuid.Nil {
		t.Error("create response carries no id")
	}
	if view.IsSystem {
		t.Error("created template must not be system")
	}
	if len(view.Instruments) != 2 {
		t.Fatalf("instruments %v, want 2 canonical entries", view.Instruments)
	}
	if view.Instruments[0].Symbol != "SBER" || view.Instruments[0].Exchange != "MOEX" {
		t.Errorf("first instrument %+v, want SBER on canonical MOEX", view.Instruments[0])
	}
	if view.Instruments[1].Symbol != "GAZP" || view.Instruments[1].Exchange != "MOEX" {
		t.Errorf("second instrument %+v, want GAZP resolved to MOEX", view.Instruments[1])
	}
	if _, err := time.Parse(time.RFC3339, view.CreatedAt); err != nil {
		t.Errorf("created_at %q is not RFC3339: %v", view.CreatedAt, err)
	}
}

func TestCreateTemplateInstrumentsRequired(t *testing.T) {
	srv := newTemplatesServer(nil)
	rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateInstrumentTemplate",
		`{"name":"solo"}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 422)
	assertDetail(t, rec, `Failed to deserialize body: field "instruments" is required`)
}

func TestCreateTemplateEmptyInstruments(t *testing.T) {
	srv := newTemplatesServer(nil)
	rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateInstrumentTemplate",
		`{"name":"empty","instruments":[]}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view templateView
	decodeBody(t, rec, &view)
	if len(view.Instruments) != 0 {
		t.Errorf("instruments %v, want an empty array", view.Instruments)
	}
}

func TestCreateTemplateNameValidation(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{"blank", `   `, "Имя шаблона должно быть от 1 до 60 символов после обрезки пробелов"},
		{"long", strings.Repeat("ж", 61), "Имя шаблона должно быть от 1 до 60 символов после обрезки пробелов"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTemplatesServer(nil)
			body, _ := json.Marshal(map[string]any{"name": tt.value, "instruments": []any{}})
			rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateInstrumentTemplate", string(body), withCookie(traderCookieToken))
			assertStatus(t, rec, 422)
			assertDetail(t, rec, tt.want)
		})
	}
}

func TestCreateTemplateDuplicateName(t *testing.T) {
	srv := newTemplatesServer(nil)
	owner := srv.users["worker"].ID
	seedTemplate(srv.store, templates.Template{Name: "Breakout", UserID: &owner})
	rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateInstrumentTemplate",
		`{"name":"  breakout ","instruments":[]}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 409)
	assertDetail(t, rec, "Шаблон с таким именем уже существует")
}

func TestCreateTemplateCatalogValidation(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantDetail string
	}{
		{"ambiguous without exchange", `{"name":"a","instruments":[{"symbol":"SBER"}]}`, 422, "Символ есть на нескольких биржах: MOEX, SPB"},
		{"unknown symbol", `{"name":"a","instruments":[{"symbol":"FOO"}]}`, 422, "Символ FOO не найден в каталоге"},
		{"inactive without exchange", `{"name":"a","instruments":[{"symbol":"OLD"}]}`, 422, "Символ OLD не найден в каталоге"},
		{"unknown exchange", `{"name":"a","instruments":[{"symbol":"SBER","exchange":"XXX"}]}`, 422, "Символ SBER не найден на бирже XXX"},
		{"empty symbol", `{"name":"a","instruments":[{"symbol":"   "}]}`, 422, "Символ инструмента не может быть пустым"},
		{"unambiguous without exchange", `{"name":"a","instruments":[{"symbol":"GAZP"}]}`, 200, ""},
		{"explicit exchange case-insensitive", `{"name":"a","instruments":[{"symbol":"SBER","exchange":"spb"}]}`, 200, ""},
		{"explicit inactive exchange", `{"name":"a","instruments":[{"symbol":"OLD","exchange":"MOEX"}]}`, 200, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTemplatesServer(nil)
			rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateInstrumentTemplate", tt.body, withCookie(traderCookieToken))
			assertStatus(t, rec, tt.wantStatus)
			if tt.wantDetail != "" {
				assertDetail(t, rec, tt.wantDetail)
			}
		})
	}
}

func TestCreateTemplateDedupsCanonicalPairs(t *testing.T) {
	srv := newTemplatesServer(nil)
	rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateInstrumentTemplate",
		`{"name":"dup","instruments":[{"symbol":"SBER","exchange":"moex"},{"symbol":"SBER","exchange":"MOEX"}]}`,
		withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view templateView
	decodeBody(t, rec, &view)
	if len(view.Instruments) != 1 || view.Instruments[0].Exchange != "MOEX" {
		t.Fatalf("instruments %v, want one canonical SBER/MOEX entry", view.Instruments)
	}
}

func TestCreateTemplateInstrumentCap(t *testing.T) {
	instruments := func(n int) string {
		items := make([]string, 0, n)
		for range n {
			items = append(items, `{"symbol":"SBER","exchange":"MOEX"}`)
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	srv := newTemplatesServer(nil)
	rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateInstrumentTemplate",
		`{"name":"cap","instruments":`+instruments(51)+`}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 422)
	assertDetail(t, rec, "Шаблон не может содержать более 50 инструментов")

	rec = doJSONRequest(t, srv.handler, "POST", "/api/CreateInstrumentTemplate",
		`{"name":"cap","instruments":`+instruments(50)+`}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view templateView
	decodeBody(t, rec, &view)
	if len(view.Instruments) != 1 {
		t.Errorf("instruments %v, want 50 duplicates deduped to one", view.Instruments)
	}
}

func TestFetchTemplatesVisibilityAndOrder(t *testing.T) {
	srv := newTemplatesServer(nil)
	owner := srv.users["worker"].ID
	other := srv.users["other"].ID
	seedTemplate(srv.store, templates.Template{Name: "zeta", UserID: &owner})
	seedTemplate(srv.store, templates.Template{Name: "Alpha", UserID: &owner})
	seedTemplate(srv.store, templates.Template{Name: "Системный", IsSystem: true, Instruments: []templates.Instrument{{Symbol: "SBER", Exchange: "MOEX"}}})
	seedTemplate(srv.store, templates.Template{Name: "foreign", UserID: &other})

	rec := doRequest(t, srv.handler, "GET", "/api/FetchInstrumentTemplates", withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view templatesView
	decodeBody(t, rec, &view)
	names := []string{}
	for _, tpl := range view.Templates {
		names = append(names, tpl.Name)
	}
	if strings.Join(names, ",") != "Системный,Alpha,zeta" {
		t.Fatalf("session order %v, want system first then lower(name)", names)
	}
	for _, tpl := range view.Templates {
		if tpl.Name == "foreign" {
			t.Error("session user sees a foreign template")
		}
		if tpl.IsSystem && len(tpl.Instruments) != 1 {
			t.Errorf("system template instruments %v, want one entry", tpl.Instruments)
		}
	}

	rec = doRequest(t, srv.handler, "GET", "/api/FetchInstrumentTemplates", withBearer(bearerToken))
	assertStatus(t, rec, 200)
	decodeBody(t, rec, &view)
	if len(view.Templates) != 4 {
		t.Fatalf("bearer sees %d templates, want all 4", len(view.Templates))
	}
}

func TestUpdateTemplatePartial(t *testing.T) {
	srv := newTemplatesServer(nil)
	owner := srv.users["worker"].ID
	seeded := seedTemplate(srv.store, templates.Template{
		Name: "Breakout", UserID: &owner,
		Instruments: []templates.Instrument{{Symbol: "SBER", Exchange: "MOEX"}},
	})

	rec := doJSONRequest(t, srv.handler, "PUT", "/api/UpdateInstrumentTemplate",
		`{"id":"`+seeded.ID.String()+`","name":"  Renamed  "}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view templateView
	decodeBody(t, rec, &view)
	if view.Name != "Renamed" {
		t.Errorf("name %q, want %q", view.Name, "Renamed")
	}
	if len(view.Instruments) != 1 || view.Instruments[0].Symbol != "SBER" {
		t.Errorf("instruments %v, want the stored ones untouched", view.Instruments)
	}
}

func TestUpdateTemplateInstrumentsOnly(t *testing.T) {
	srv := newTemplatesServer(nil)
	owner := srv.users["worker"].ID
	seeded := seedTemplate(srv.store, templates.Template{Name: "Breakout", UserID: &owner})

	rec := doJSONRequest(t, srv.handler, "PUT", "/api/UpdateInstrumentTemplate",
		`{"id":"`+seeded.ID.String()+`","instruments":[{"symbol":"GAZP"}]}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view templateView
	decodeBody(t, rec, &view)
	if view.Name != "Breakout" {
		t.Errorf("name %q, want %q untouched", view.Name, "Breakout")
	}
	if len(view.Instruments) != 1 || view.Instruments[0].Exchange != "MOEX" {
		t.Errorf("instruments %v, want GAZP resolved to MOEX", view.Instruments)
	}
}

func TestUpdateTemplateNoopBody(t *testing.T) {
	srv := newTemplatesServer(nil)
	owner := srv.users["worker"].ID
	seeded := seedTemplate(srv.store, templates.Template{Name: "Breakout", UserID: &owner})

	rec := doJSONRequest(t, srv.handler, "PUT", "/api/UpdateInstrumentTemplate",
		`{"id":"`+seeded.ID.String()+`"}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
}

func TestUpdateTemplateValidation(t *testing.T) {
	srv := newTemplatesServer(nil)
	owner := srv.users["worker"].ID
	seeded := seedTemplate(srv.store, templates.Template{Name: "Breakout", UserID: &owner})
	seedTemplate(srv.store, templates.Template{Name: "Taken", UserID: &owner})
	system := seedTemplate(srv.store, templates.Template{Name: "Системный", IsSystem: true})

	tests := []struct {
		name       string
		body       string
		opts       []func(*http.Request)
		wantStatus int
		wantDetail string
	}{
		{"blank name", `{"id":"` + seeded.ID.String() + `","name":"  "}`, []func(*http.Request){withCookie(traderCookieToken)}, 422, "Имя шаблона должно быть от 1 до 60 символов после обрезки пробелов"},
		{"duplicate name", `{"id":"` + seeded.ID.String() + `","name":"taken"}`, []func(*http.Request){withCookie(traderCookieToken)}, 409, "Шаблон с таким именем уже существует"},
		{"bad instruments", `{"id":"` + seeded.ID.String() + `","instruments":[{"symbol":"FOO"}]}`, []func(*http.Request){withCookie(traderCookieToken)}, 422, "Символ FOO не найден в каталоге"},
		{"unknown id", `{"id":"` + uuid.NewString() + `"}`, []func(*http.Request){withCookie(traderCookieToken)}, 404, "Шаблон не найден"},
		{"foreign id", `{"id":"` + seeded.ID.String() + `","name":"x"}`, []func(*http.Request){withCookie(otherCookieToken)}, 404, "Шаблон не найден"},
		{"system id", `{"id":"` + system.ID.String() + `","name":"x"}`, []func(*http.Request){withCookie(traderCookieToken)}, 409, "Системный шаблон доступен только для чтения"},
		{"system id via bearer", `{"id":"` + system.ID.String() + `","name":"x"}`, []func(*http.Request){withBearer(bearerToken)}, 409, "Системный шаблон доступен только для чтения"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := doJSONRequest(t, srv.handler, "PUT", "/api/UpdateInstrumentTemplate", tt.body, tt.opts...)
			assertStatus(t, rec, tt.wantStatus)
			assertDetail(t, rec, tt.wantDetail)
		})
	}
}

func TestDeleteTemplate(t *testing.T) {
	srv := newTemplatesServer(nil)
	owner := srv.users["worker"].ID
	other := srv.users["other"].ID
	seeded := seedTemplate(srv.store, templates.Template{Name: "Breakout", UserID: &owner})
	foreign := seedTemplate(srv.store, templates.Template{Name: "foreign", UserID: &other})
	system := seedTemplate(srv.store, templates.Template{Name: "Системный", IsSystem: true})
	systemID := system.ID.String()
	foreignID := foreign.ID.String()
	seededID := seeded.ID.String()

	foreign2 := seedTemplate(srv.store, templates.Template{Name: "foreign2", UserID: &other})
	foreign2ID := foreign2.ID.String()

	tests := []struct {
		name       string
		id         string
		opts       []func(*http.Request)
		wantStatus int
	}{
		{"own", seededID, []func(*http.Request){withCookie(traderCookieToken)}, 204},
		{"own again", seededID, []func(*http.Request){withCookie(traderCookieToken)}, 204},
		{"unknown", uuid.NewString(), []func(*http.Request){withCookie(traderCookieToken)}, 204},
		{"foreign", foreignID, []func(*http.Request){withCookie(traderCookieToken)}, 404},
		{"system", systemID, []func(*http.Request){withCookie(traderCookieToken)}, 409},
		{"system via bearer", systemID, []func(*http.Request){withBearer(bearerToken)}, 409},
		{"foreign via bearer", foreignID, []func(*http.Request){withBearer(bearerToken)}, 204},
		{"foreign2 via bearer", foreign2ID, []func(*http.Request){withBearer(bearerToken)}, 204},
		{"unknown via bearer", uuid.NewString(), []func(*http.Request){withBearer(bearerToken)}, 204},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := doJSONRequest(t, srv.handler, "POST", "/api/DeleteInstrumentTemplate", `{"id":"`+tt.id+`"}`, tt.opts...)
			assertStatus(t, rec, tt.wantStatus)
		})
	}
}
