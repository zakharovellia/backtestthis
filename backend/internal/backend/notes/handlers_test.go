package notes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/notes"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
)

const (
	adminCookieToken      = "admin-cookie-token-0123456789"
	traderCookieToken     = "trader-cookie-token-012345678"
	researcherCookieToken = "researcher-cookie-token-01234"
	bearerToken           = "svc-workspace-token-01234567"
	otherCookieToken      = "other-cookie-token-012345678"
)

type noteView struct {
	ID        uuid.UUID `json:"id"`
	NoteDate  string    `json:"note_date"`
	Symbol    *string   `json:"symbol"`
	Author    string    `json:"author"`
	NoteText  string    `json:"note_text"`
	Tags      []string  `json:"tags"`
	Rating    *int      `json:"rating"`
	DayType   *string   `json:"day_type"`
	CreatedAt string    `json:"created_at"`
	UpdatedAt string    `json:"updated_at"`
}

type notesView struct {
	Notes []noteView `json:"notes"`
}

// testServer is the route table over fakes plus the handles the tests
// need: the fake store and the seeded users.
type testServer struct {
	handler http.Handler
	store   *fakeStore
	users   map[string]auth.User
}

// newNotesServer builds the full route table over fakes, with three
// session cookies plus one service token.
func newNotesServer(store *fakeStore) *testServer {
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
			Auth:  auth.NewService(authStore, nil, nil, auth.ServiceConfig{}),
			Notes: notes.NewService(store, newFakeCatalog()),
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

// seedNote stores a note directly, skipping the API.
func seedNote(store *fakeStore, n notes.Note) notes.Note {
	if n.ID == uuid.Nil {
		n.ID = uuid.New()
	}
	if n.CreatedAt.IsZero() {
		n.CreatedAt = store.now()
		n.UpdatedAt = n.CreatedAt
	}
	if n.Tags == nil {
		n.Tags = []string{}
	}
	store.notes = append(store.notes, n)
	return n
}

func TestNotesRoleMatrix(t *testing.T) {
	id := uuid.NewString()
	tests := []struct {
		name     string
		method   string
		target   string
		body     string
		opts     []func(*http.Request)
		wantCode int
	}{
		{"admin fetch", "GET", "/api/FetchSessionNotes", "", []func(*http.Request){withCookie(adminCookieToken)}, 200},
		{"trader fetch", "GET", "/api/FetchSessionNotes", "", []func(*http.Request){withCookie(traderCookieToken)}, 200},
		{"researcher fetch", "GET", "/api/FetchSessionNotes", "", []func(*http.Request){withCookie(researcherCookieToken)}, 200},
		{"bearer fetch", "GET", "/api/FetchSessionNotes", "", []func(*http.Request){withBearer(bearerToken)}, 200},
		{"anonymous fetch", "GET", "/api/FetchSessionNotes", "", nil, 401},
		{"admin create", "POST", "/api/CreateSessionNote", `{"note_date":"2026-05-01","note_text":"x"}`, []func(*http.Request){withCookie(adminCookieToken)}, 200},
		{"researcher create", "POST", "/api/CreateSessionNote", `{"note_date":"2026-05-01","note_text":"x"}`, []func(*http.Request){withCookie(researcherCookieToken)}, 200},
		{"bearer create", "POST", "/api/CreateSessionNote", `{"note_date":"2026-05-01","note_text":"x"}`, []func(*http.Request){withBearer(bearerToken)}, 403},
		{"anonymous create", "POST", "/api/CreateSessionNote", `{"note_date":"2026-05-01","note_text":"x"}`, nil, 401},
		{"bearer create with broken body", "POST", "/api/CreateSessionNote", "{broken", []func(*http.Request){withBearer(bearerToken)}, 403},
		{"trader update", "PUT", "/api/UpdateSessionNote", `{"id":"` + id + `","note_text":"x"}`, []func(*http.Request){withCookie(traderCookieToken)}, 404},
		{"bearer update", "PUT", "/api/UpdateSessionNote", `{"id":"` + id + `","note_text":"x"}`, []func(*http.Request){withBearer(bearerToken)}, 404},
		{"anonymous update", "PUT", "/api/UpdateSessionNote", `{"id":"` + id + `","note_text":"x"}`, nil, 401},
		{"trader delete", "POST", "/api/DeleteSessionNote", `{"id":"` + id + `"}`, []func(*http.Request){withCookie(traderCookieToken)}, 204},
		{"anonymous delete", "POST", "/api/DeleteSessionNote", `{"id":"` + id + `"}`, nil, 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newNotesServer(nil)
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

func TestFetchNotesEmptyArray(t *testing.T) {
	srv := newNotesServer(nil)
	rec := doRequest(t, srv.handler, "GET", "/api/FetchSessionNotes", withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	if rec.Body.String() != `{"notes":[]}`+"\n" {
		t.Fatalf("empty list is not an empty array: %s", rec.Body.String())
	}
}

func TestCreateNote(t *testing.T) {
	srv := newNotesServer(nil)
	rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateSessionNote",
		`{"note_date":"2026-05-01","symbol":"SBER","author":"hacker","note_text":"  Хорошая сессия  ","tags":["  Тренд ","","Тренд"],"rating":3,"day_type":"green"}`,
		withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view noteView
	decodeBody(t, rec, &view)
	if view.Author != "worker" {
		t.Errorf("author %q, want the actor login %q", view.Author, "worker")
	}
	if view.NoteText != "Хорошая сессия" {
		t.Errorf("note_text %q, want trimmed", view.NoteText)
	}
	if view.Symbol == nil || *view.Symbol != "SBER" {
		t.Errorf("symbol %v, want SBER", view.Symbol)
	}
	if strings.Join(view.Tags, ",") != "Тренд" {
		t.Errorf("tags %v, want trimmed, deduped, empties dropped", view.Tags)
	}
	if view.Rating == nil || *view.Rating != 3 {
		t.Errorf("rating %v, want 3", view.Rating)
	}
	if view.DayType != nil {
		t.Errorf("day_type %v, want null: the API never writes it", view.DayType)
	}
	if view.ID == uuid.Nil {
		t.Error("create response carries no id")
	}
	if _, err := time.Parse(time.RFC3339, view.CreatedAt); err != nil {
		t.Errorf("created_at %q is not RFC3339: %v", view.CreatedAt, err)
	}
}

func TestCreateNoteAmbiguousSymbolAllowed(t *testing.T) {
	srv := newNotesServer(nil)
	rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateSessionNote",
		`{"note_date":"2026-05-01","note_text":"x","symbol":"SBER"}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
}

func TestCreateNoteValidationTable(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"date not strict", `{"note_date":"2026-5-1","note_text":"x"}`, "Дата заметки должна быть в формате ГГГГ-ММ-ДД"},
		{"date garbage", `{"note_date":"завтра","note_text":"x"}`, "Дата заметки должна быть в формате ГГГГ-ММ-ДД"},
		{"impossible date", `{"note_date":"2026-02-30","note_text":"x"}`, "Дата заметки должна быть в формате ГГГГ-ММ-ДД"},
		{"blank text", `{"note_date":"2026-05-01","note_text":"   "}`, "Текст заметки не может быть пустым"},
		{"missing text", `{"note_date":"2026-05-01"}`, `Failed to deserialize body: field "note_text" is required`},
		{"long text", `{"note_date":"2026-05-01","note_text":"` + strings.Repeat("ж", 10001) + `"}`, "Текст заметки не может превышать 10000 символов"},
		{"rating over max", `{"note_date":"2026-05-01","note_text":"x","rating":6}`, "Оценка должна быть от 1 до 5 или 0"},
		{"rating negative", `{"note_date":"2026-05-01","note_text":"x","rating":-1}`, "Оценка должна быть от 1 до 5 или 0"},
		{"unknown symbol", `{"note_date":"2026-05-01","note_text":"x","symbol":"FOO"}`, "Символ FOO не найден в каталоге"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newNotesServer(nil)
			rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateSessionNote", tt.body, withCookie(traderCookieToken))
			assertStatus(t, rec, 422)
			assertDetail(t, rec, tt.want)
		})
	}
}

func TestCreateNoteTagCap(t *testing.T) {
	tags := []string{}
	for i := range 21 {
		tags = append(tags, "тег "+strings.Repeat("x", i+1))
	}
	body, _ := json.Marshal(map[string]any{"note_date": "2026-05-01", "note_text": "x", "tags": tags})
	srv := newNotesServer(nil)
	rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateSessionNote", string(body), withCookie(traderCookieToken))
	assertStatus(t, rec, 422)
	assertDetail(t, rec, "В заметке не может быть больше 20 тегов")

	// Twenty tags after dropping duplicates and empties pass.
	dup := []string{}
	for range 20 {
		dup = append(dup, "тег", " ", "тег")
	}
	body, _ = json.Marshal(map[string]any{"note_date": "2026-05-01", "note_text": "x", "tags": dup})
	rec = doJSONRequest(t, srv.handler, "POST", "/api/CreateSessionNote", string(body), withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view noteView
	decodeBody(t, rec, &view)
	if strings.Join(view.Tags, ",") != "тег" {
		t.Errorf("tags %v, want one deduped entry", view.Tags)
	}
}

func TestCreateNoteRatingZeroClears(t *testing.T) {
	srv := newNotesServer(nil)
	rec := doJSONRequest(t, srv.handler, "POST", "/api/CreateSessionNote",
		`{"note_date":"2026-05-01","note_text":"x","rating":0}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view noteView
	decodeBody(t, rec, &view)
	if view.Rating != nil {
		t.Errorf("rating %v, want null", view.Rating)
	}
	rec = doJSONRequest(t, srv.handler, "POST", "/api/CreateSessionNote",
		`{"note_date":"2026-05-01","note_text":"x","rating":null}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	decodeBody(t, rec, &view)
	if view.Rating != nil {
		t.Errorf("rating %v, want null", view.Rating)
	}
}

func TestFetchNotesOrderAndFilters(t *testing.T) {
	srv := newNotesServer(nil)
	srv.store.setClock(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	worker := srv.users["worker"].ID
	other := srv.users["other"].ID
	seedNote(srv.store, notes.Note{NoteDate: "2026-05-01", AuthorUserID: worker, Author: "worker", NoteText: "early", Rating: ptr(3)})
	seedNote(srv.store, notes.Note{NoteDate: "2026-05-01", AuthorUserID: worker, Author: "worker", NoteText: "late"})
	seedNote(srv.store, notes.Note{NoteDate: "2026-04-30", AuthorUserID: worker, Author: "worker", NoteText: "older", Tags: []string{"Тренд"}})
	seedNote(srv.store, notes.Note{NoteDate: "2026-04-01", AuthorUserID: other, Author: "other", NoteText: "foreign", Symbol: ptrStr("SBER")})

	rec := doRequest(t, srv.handler, "GET", "/api/FetchSessionNotes", withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view notesView
	decodeBody(t, rec, &view)
	if len(view.Notes) != 4 {
		t.Fatalf("notes %d, want 4: notes are shared", len(view.Notes))
	}
	texts := []string{}
	for _, n := range view.Notes {
		texts = append(texts, n.NoteText)
	}
	if strings.Join(texts, ",") != "late,early,older,foreign" {
		t.Fatalf("order %v, want note_date DESC then created_at DESC", texts)
	}
	if view.Notes[0].DayType != nil {
		t.Errorf("day_type %v, want null: the API never writes it", view.Notes[0].DayType)
	}
	if !strings.Contains(rec.Body.String(), `"day_type":null`) {
		t.Error("response omits day_type")
	}

	rec = doRequest(t, srv.handler, "GET", "/api/FetchSessionNotes?date_from=2026-05-01", withCookie(traderCookieToken))
	decodeBody(t, rec, &view)
	if len(view.Notes) != 2 || view.Notes[0].NoteText != "late" {
		t.Fatalf("date_from filter %v, want the two May notes", view.Notes)
	}

	rec = doRequest(t, srv.handler, "GET", "/api/FetchSessionNotes?date_from=2026-04-01&date_to=2026-04-30", withCookie(traderCookieToken))
	decodeBody(t, rec, &view)
	if len(view.Notes) != 2 || view.Notes[0].NoteText != "older" {
		t.Fatalf("date range filter %v, want the two April notes", view.Notes)
	}

	rec = doRequest(t, srv.handler, "GET", "/api/FetchSessionNotes?symbol=SBER", withCookie(traderCookieToken))
	decodeBody(t, rec, &view)
	if len(view.Notes) != 1 || view.Notes[0].NoteText != "foreign" {
		t.Fatalf("symbol filter %v, want the SBER note", view.Notes)
	}

	rec = doRequest(t, srv.handler, "GET", "/api/FetchSessionNotes?author=other", withCookie(traderCookieToken))
	decodeBody(t, rec, &view)
	if len(view.Notes) != 1 || view.Notes[0].Author != "other" {
		t.Fatalf("author filter %v, want the other note", view.Notes)
	}

	rec = doRequest(t, srv.handler, "GET", "/api/FetchSessionNotes?tag=Тренд", withCookie(traderCookieToken))
	decodeBody(t, rec, &view)
	if len(view.Notes) != 1 || view.Notes[0].NoteText != "older" {
		t.Fatalf("tag filter %v, want the tagged note", view.Notes)
	}

	rec = doRequest(t, srv.handler, "GET", "/api/FetchSessionNotes?date_from=not-a-date", withCookie(traderCookieToken))
	assertStatus(t, rec, 422)
	assertDetail(t, rec, "Некорректный формат даты: not-a-date")
}

func TestUpdateNotePartial(t *testing.T) {
	srv := newNotesServer(nil)
	worker := srv.users["worker"].ID
	seeded := seedNote(srv.store, notes.Note{
		NoteDate: "2026-05-01", AuthorUserID: worker, Author: "worker",
		NoteText: "old", Tags: []string{"Тренд"}, Rating: ptr(3), Symbol: ptrStr("SBER"),
	})

	rec := doJSONRequest(t, srv.handler, "PUT", "/api/UpdateSessionNote",
		`{"id":"`+seeded.ID.String()+`","note_text":"  new  ","rating":null}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view noteView
	decodeBody(t, rec, &view)
	if view.NoteText != "new" {
		t.Errorf("note_text %q, want new", view.NoteText)
	}
	if view.Rating != nil {
		t.Errorf("rating %v, want null after the null patch", view.Rating)
	}
	if strings.Join(view.Tags, ",") != "Тренд" {
		t.Errorf("tags %v, want untouched", view.Tags)
	}
	if view.Symbol == nil || *view.Symbol != "SBER" {
		t.Errorf("symbol %v, want untouched", view.Symbol)
	}
	if view.NoteDate != "2026-05-01" {
		t.Errorf("note_date %q, want untouched", view.NoteDate)
	}
}

func TestUpdateNoteRatingZeroClears(t *testing.T) {
	srv := newNotesServer(nil)
	worker := srv.users["worker"].ID
	seeded := seedNote(srv.store, notes.Note{NoteDate: "2026-05-01", AuthorUserID: worker, Author: "worker", NoteText: "x", Rating: ptr(3)})

	rec := doJSONRequest(t, srv.handler, "PUT", "/api/UpdateSessionNote",
		`{"id":"`+seeded.ID.String()+`","rating":0}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
	var view noteView
	decodeBody(t, rec, &view)
	if view.Rating != nil {
		t.Errorf("rating %v, want null after 0", view.Rating)
	}
}

func TestUpdateNoteImmutableFields(t *testing.T) {
	srv := newNotesServer(nil)
	worker := srv.users["worker"].ID
	seeded := seedNote(srv.store, notes.Note{
		NoteDate: "2026-05-01", AuthorUserID: worker, Author: "worker",
		NoteText: "x", Symbol: ptrStr("SBER"),
	})

	tests := []struct {
		name string
		body string
		want string
	}{
		{"date same accepted", `{"id":"` + seeded.ID.String() + `","note_date":"2026-05-01","note_text":"y"}`, ""},
		{"date different", `{"id":"` + seeded.ID.String() + `","note_date":"2026-05-02"}`, "Дата заметки неизменяема"},
		{"date null", `{"id":"` + seeded.ID.String() + `","note_date":null}`, "Дата заметки неизменяема"},
		{"symbol same accepted", `{"id":"` + seeded.ID.String() + `","symbol":"SBER","note_text":"y"}`, ""},
		{"symbol different", `{"id":"` + seeded.ID.String() + `","symbol":"GAZP"}`, "Символ заметки неизменяем"},
		{"symbol null", `{"id":"` + seeded.ID.String() + `","symbol":null}`, "Символ заметки неизменяем"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := doJSONRequest(t, srv.handler, "PUT", "/api/UpdateSessionNote", tt.body, withCookie(traderCookieToken))
			if tt.want == "" {
				assertStatus(t, rec, 200)
				return
			}
			assertStatus(t, rec, 422)
			assertDetail(t, rec, tt.want)
		})
	}
}

func TestUpdateNoteRevalidation(t *testing.T) {
	srv := newNotesServer(nil)
	worker := srv.users["worker"].ID
	seeded := seedNote(srv.store, notes.Note{NoteDate: "2026-05-01", AuthorUserID: worker, Author: "worker", NoteText: "x"})

	tests := []struct {
		name string
		body string
		want string
	}{
		{"blank text", `{"id":"` + seeded.ID.String() + `","note_text":"  "}`, "Текст заметки не может быть пустым"},
		{"long text", `{"id":"` + seeded.ID.String() + `","note_text":"` + strings.Repeat("ж", 10001) + `"}`, "Текст заметки не может превышать 10000 символов"},
		{"tag cap", `{"id":"` + seeded.ID.String() + `","tags":["a","b","c","d","e","f","g","h","i","j","k","l","m","n","o","p","q","r","s","t","u"]}`, "В заметке не может быть больше 20 тегов"},
		{"rating range", `{"id":"` + seeded.ID.String() + `","rating":9}`, "Оценка должна быть от 1 до 5 или 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := doJSONRequest(t, srv.handler, "PUT", "/api/UpdateSessionNote", tt.body, withCookie(traderCookieToken))
			assertStatus(t, rec, 422)
			assertDetail(t, rec, tt.want)
		})
	}
}

func TestUpdateNoteOwnership(t *testing.T) {
	srv := newNotesServer(nil)
	worker := srv.users["worker"].ID
	other := srv.users["other"].ID
	seeded := seedNote(srv.store, notes.Note{NoteDate: "2026-05-01", AuthorUserID: other, Author: "other", NoteText: "foreign"})

	rec := doJSONRequest(t, srv.handler, "PUT", "/api/UpdateSessionNote",
		`{"id":"`+seeded.ID.String()+`","note_text":"x"}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 403)
	assertDetail(t, rec, "Доступ запрещён")

	// The bearer may edit any note, including a foreign one.
	rec = doJSONRequest(t, srv.handler, "PUT", "/api/UpdateSessionNote",
		`{"id":"`+seeded.ID.String()+`","note_text":"edited"}`, withBearer(bearerToken))
	assertStatus(t, rec, 200)

	// The author edits through the API.
	own := seedNote(srv.store, notes.Note{NoteDate: "2026-05-01", AuthorUserID: worker, Author: "worker", NoteText: "own"})
	rec = doJSONRequest(t, srv.handler, "PUT", "/api/UpdateSessionNote",
		`{"id":"`+own.ID.String()+`","note_text":"mine"}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 200)
}

func TestUpdateNoteUnknown(t *testing.T) {
	srv := newNotesServer(nil)
	rec := doJSONRequest(t, srv.handler, "PUT", "/api/UpdateSessionNote",
		`{"id":"`+uuid.NewString()+`","note_text":"x"}`, withCookie(traderCookieToken))
	assertStatus(t, rec, 404)
	assertDetail(t, rec, "Заметка не найдена")
}

func TestDeleteNote(t *testing.T) {
	srv := newNotesServer(nil)
	worker := srv.users["worker"].ID
	other := srv.users["other"].ID
	seeded := seedNote(srv.store, notes.Note{NoteDate: "2026-05-01", AuthorUserID: worker, Author: "worker", NoteText: "x"})
	foreign := seedNote(srv.store, notes.Note{NoteDate: "2026-05-01", AuthorUserID: other, Author: "other", NoteText: "foreign"})

	tests := []struct {
		name       string
		id         string
		opts       []func(*http.Request)
		wantStatus int
	}{
		{"own", seeded.ID.String(), []func(*http.Request){withCookie(traderCookieToken)}, 204},
		{"own again", seeded.ID.String(), []func(*http.Request){withCookie(traderCookieToken)}, 204},
		{"unknown", uuid.NewString(), []func(*http.Request){withCookie(traderCookieToken)}, 204},
		{"foreign", foreign.ID.String(), []func(*http.Request){withCookie(traderCookieToken)}, 403},
		{"foreign via bearer", foreign.ID.String(), []func(*http.Request){withBearer(bearerToken)}, 204},
		{"unknown via bearer", uuid.NewString(), []func(*http.Request){withBearer(bearerToken)}, 204},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := doJSONRequest(t, srv.handler, "POST", "/api/DeleteSessionNote", `{"id":"`+tt.id+`"}`, tt.opts...)
			assertStatus(t, rec, tt.wantStatus)
		})
	}
}

func ptr(v int) *int          { return &v }
func ptrStr(v string) *string { return &v }
