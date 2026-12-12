package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type nestedBody struct {
	Mode string `json:"mode"`
}

type sampleBody struct {
	UserID uuid.UUID  `json:"user_id"`
	Role   string     `json:"role"`
	Note   *string    `json:"note"`
	Nested nestedBody `json:"nested"`
}

func doReadJSON(t *testing.T, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/UpdateUserRole", strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	called := false
	ok := ReadJSON(rec, req, &sampleBody{})
	if ok {
		called = true
		rec.WriteHeader(http.StatusOK)
	}
	if called != (rec.Code == http.StatusOK) {
		t.Fatalf("handler call %v with status %d", called, rec.Code)
	}
	return rec
}

func readJSONHeaders(contentType string) map[string]string {
	if contentType == "" {
		return nil
	}
	return map[string]string{"Content-Type": contentType}
}

func TestReadJSONRequiresJSONContentType(t *testing.T) {
	for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
		rec := doReadJSON(t, `{"user_id":"`+uuid.NewString()+`","role":"admin"}`, readJSONHeaders(ct))
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("Content-Type %q: status %d, want 415", ct, rec.Code)
		}
		assertDetail(t, rec, "Ожидается Content-Type: application/json")
	}
}

func TestReadJSONRejectsWrongContentType(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	if ReadJSON(rec, req, &sampleBody{}) {
		t.Fatal("ReadJSON accepted a text/plain body")
	}
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("status %d, want 415", rec.Code)
	}
}

func TestReadJSONBodyLimit(t *testing.T) {
	body := `{"note":"` + strings.Repeat("a", MaxBodyBytes) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	if ReadJSON(rec, req, &sampleBody{}) {
		t.Fatal("ReadJSON accepted an oversized body")
	}
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status %d, want 413", rec.Code)
	}
	assertDetail(t, rec, "Тело запроса больше 2 МиБ")
}

func TestReadJSONLimitRejectsWrongContentType(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	if ReadJSONLimit(rec, req, &sampleBody{}, 1<<20) {
		t.Fatal("ReadJSONLimit accepted a text/plain body")
	}
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("status %d, want 415", rec.Code)
	}
	assertDetail(t, rec, "Ожидается Content-Type: application/json")
}

func TestReadJSONLimitNamesItsOwnLimit(t *testing.T) {
	body := `{"note":"` + strings.Repeat("a", 1<<20) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	if ReadJSONLimit(rec, req, &sampleBody{}, 1<<20) {
		t.Fatal("ReadJSONLimit accepted an oversized body")
	}
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status %d, want 413", rec.Code)
	}
	assertDetail(t, rec, "Тело запроса больше 1 МиБ")
}

func TestReadJSONLimitAcceptsBodyUnderLimit(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/x",
		strings.NewReader(`{"user_id":"`+uuid.NewString()+`","role":"admin","nested":{"mode":"m"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	if !ReadJSONLimit(rec, req, &sampleBody{}, 1<<20) {
		t.Fatalf("ReadJSONLimit rejected a body under the limit: status %d", rec.Code)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("status %d, want 200", rec.Code)
	}
}

func TestReadJSONMissingRequiredField(t *testing.T) {
	rec := doReadJSON(t, `{"role":"admin"}`, readJSONHeaders("application/json"))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status %d, want 422", rec.Code)
	}
	assertDetail(t, rec, `Failed to deserialize body: field "user_id" is required`)
}

func TestReadJSONNullRequiredField(t *testing.T) {
	rec := doReadJSON(t, `{"user_id":null,"role":"admin"}`, readJSONHeaders("application/json"))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status %d, want 422", rec.Code)
	}
	assertDetail(t, rec, `Failed to deserialize body: field "user_id" must not be null`)
}

func TestReadJSONWrongFieldType(t *testing.T) {
	rec := doReadJSON(t, `{"user_id":"`+uuid.NewString()+`","role":42}`, readJSONHeaders("application/json"))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status %d, want 422", rec.Code)
	}
	if detail := detailOf(t, rec); !strings.HasPrefix(detail, "Failed to deserialize body: ") {
		t.Errorf("detail %q lacks the deserialize prefix", detail)
	}
}

func TestReadJSONOptionalPointerFields(t *testing.T) {
	id := uuid.NewString()
	for _, body := range []string{
		`{"user_id":"` + id + `","role":"admin","nested":{"mode":"m"}}`,
		`{"user_id":"` + id + `","role":"admin","note":null,"nested":{"mode":"m"}}`,
		`{"user_id":"` + id + `","role":"admin","note":"hi","extra":"ignored","nested":{"mode":"m"}}`,
	} {
		rec := doReadJSON(t, body, readJSONHeaders("application/json"))
		if rec.Code != http.StatusOK {
			t.Errorf("body %s: status %d, want 200", body, rec.Code)
		}
	}
}

func TestReadJSONNullBody(t *testing.T) {
	rec := doReadJSON(t, `null`, readJSONHeaders("application/json"))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status %d, want 422", rec.Code)
	}
	assertDetail(t, rec, `Failed to deserialize body: field "user_id" is required`)
}

func TestReadJSONSyntaxError(t *testing.T) {
	rec := doReadJSON(t, `{"user_id":`, readJSONHeaders("application/json"))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status %d, want 400", rec.Code)
	}
}

func TestReadJSONNestedRequiredField(t *testing.T) {
	rec := doReadJSON(t, `{"user_id":"`+uuid.NewString()+`","role":"admin","nested":{}}`, readJSONHeaders("application/json"))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status %d, want 422", rec.Code)
	}
	assertDetail(t, rec, `Failed to deserialize body: field "nested.mode" is required`)
}

func TestRouterUnknownPathIsEmpty404(t *testing.T) {
	rt := NewRouter(Route{Method: http.MethodGet, Pattern: "/health", Handler: func(w http.ResponseWriter, r *http.Request) {}})
	req := httptest.NewRequest(http.MethodGet, "/nope", nil)
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status %d, want 404", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("body %q, want empty", rec.Body.String())
	}
}

func TestRouterWrongMethodIs405WithSortedAllow(t *testing.T) {
	noop := func(w http.ResponseWriter, r *http.Request) {}
	rt := NewRouter(
		Route{Method: http.MethodPost, Pattern: "/x", Handler: noop},
		Route{Method: http.MethodGet, Pattern: "/x", Handler: noop},
	)
	req := httptest.NewRequest(http.MethodPut, "/x", nil)
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status %d, want 405", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("body %q, want empty", rec.Body.String())
	}
	if allow := rec.Header().Get("Allow"); allow != "GET, POST" {
		t.Errorf("Allow %q, want \"GET, POST\"", allow)
	}
}

func TestTimestampFormat(t *testing.T) {
	value := Timestamp(time.Date(2026, 12, 1, 13, 0, 5, 900_000_000, time.FixedZone("plus3", 3*3600)))
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != `"2026-12-01T10:00:05Z"` {
		t.Errorf("marshaled %s, want \"2026-12-01T10:00:05Z\"", got)
	}
}

func assertDetail(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	if got := detailOf(t, rec); got != want {
		t.Errorf("detail %q, want %q", got, want)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type %q, want application/json", ct)
	}
}

func detailOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body %q is not the error shape: %v", rec.Body.String(), err)
	}
	return body.Detail
}
