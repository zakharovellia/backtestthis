package auth_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
)

const callbackURL = "http://callback.example/api/AuthCallback"

func testConfig() auth.ServiceConfig {
	return auth.ServiceConfig{
		StateTTL:    10 * time.Minute,
		SessionDays: 30,
		CallbackURL: callbackURL,
	}
}

// newTestOAuth points the client at an httptest GitHub stub; a non-200
// status makes every stub endpoint fail.
func newTestOAuth(t *testing.T, status int) *auth.OAuth {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		switch r.URL.Path {
		case "/login/oauth/access_token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "test-token"})
		case "/user":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":         42,
				"login":      "octocat",
				"name":       "Octo Cat",
				"avatar_url": "https://example.com/a.png",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return auth.NewOAuth(auth.OAuthConfig{
		ClientID:     "cid",
		Secret:       "csecret",
		AuthorizeURL: "https://github.com/login/oauth/authorize",
		TokenURL:     ts.URL + "/login/oauth/access_token",
		APIURL:       ts.URL,
	})
}

func newUnconfiguredOAuth() *auth.OAuth {
	return auth.NewOAuth(auth.OAuthConfig{
		AuthorizeURL: "https://github.com/login/oauth/authorize",
		TokenURL:     "https://github.com/login/oauth/access_token",
		APIURL:       "https://api.github.com",
	})
}

func newTestServer(store *fakeStore, state *fakeState, oauth *auth.OAuth) http.Handler {
	return server.New(server.Deps{Auth: auth.NewService(store, state, oauth, testConfig())})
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
	return func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
	}
}

func withBearer(token string) func(*http.Request) {
	return func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+token)
	}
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

func assertErrorRedirect(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	assertStatus(t, rec, http.StatusFound)
	if got := rec.Header().Get("Location"); got != "/?auth=error" {
		t.Errorf("Location %q, want /?auth=error", got)
	}
}

func assertClearCookie(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	values := rec.Header().Values("Set-Cookie")
	for _, value := range values {
		if value == auth.ClearSessionCookieHeader() {
			return
		}
	}
	t.Errorf("Set-Cookie %v lacks the clear cookie %q", values, auth.ClearSessionCookieHeader())
}

func seedUser(store *fakeStore, login, role string, allowed bool, created, lastLogin time.Time) auth.User {
	u := auth.User{
		ID:        uuid.New(),
		Provider:  "github",
		Login:     login,
		Role:      role,
		IsAllowed: allowed,
		CreatedAt: created,
	}
	if !lastLogin.IsZero() {
		last := lastLogin
		u.LastLoginAt = &last
	}
	store.users = append(store.users, u)
	return u
}

func seedSession(store *fakeStore, user auth.User, token string, expires time.Time, revoked *time.Time) {
	store.sessions[auth.HashToken(token)] = auth.Session{
		ID:        uuid.New(),
		UserID:    user.ID,
		TokenHash: auth.HashToken(token),
		CreatedAt: time.Now().UTC().Add(-time.Hour),
		ExpiresAt: expires,
		RevokedAt: revoked,
	}
}

// seedAdmin returns the admin user and a live session token for it.
func seedAdmin(store *fakeStore) (auth.User, string) {
	admin := seedUser(store, "boss", "admin", true,
		time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 18, 45, 0, 0, time.UTC))
	name := "boss"
	avatar := "https://avatars.githubusercontent.com/u/1"
	admin.Name = &name
	admin.AvatarURL = &avatar
	store.users[0] = admin
	token := "admin-session-cookie-token"
	seedSession(store, admin, token, time.Now().UTC().Add(24*time.Hour), nil)
	return admin, token
}

// mintState performs a real login to obtain a fresh one-time state.
func mintState(t *testing.T, handler http.Handler, state *fakeState, redirect string) string {
	t.Helper()
	target := "/api/AuthLogin?provider=github"
	if redirect != "" {
		target += "&redirect=" + url.QueryEscape(redirect)
	}
	rec := doRequest(t, handler, http.MethodGet, target)
	assertStatus(t, rec, http.StatusFound)
	parsed, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Query().Get("state")
}

type statePayloadView struct {
	Provider string `json:"provider"`
	Redirect string `json:"redirect"`
}

func TestHealthOK(t *testing.T) {
	handler := newTestServer(newFakeStore(), newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodGet, "/health")
	assertStatus(t, rec, http.StatusOK)
	var body struct {
		Status    string `json:"status"`
		Version   string `json:"version"`
		StartedAt string `json:"started_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode health: %v (%s)", err, rec.Body.String())
	}
	if body.Status != "healthy" || body.Version == "" || body.StartedAt == "" {
		t.Errorf("unexpected health payload: %+v", body)
	}
}

func TestLoginRequiresProvider(t *testing.T) {
	handler := newTestServer(newFakeStore(), newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthLogin")
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertDetail(t, rec, "Не указан провайдер")
}

func TestLoginRejectsUnknownProvider(t *testing.T) {
	handler := newTestServer(newFakeStore(), newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthLogin?provider=vk")
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertDetail(t, rec, "Неизвестный провайдер: vk")
}

func TestLoginRejectsUnconfiguredProvider(t *testing.T) {
	handler := newTestServer(newFakeStore(), newFakeState(), newUnconfiguredOAuth())
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthLogin?provider=github")
	assertStatus(t, rec, http.StatusServiceUnavailable)
	assertDetail(t, rec, "Провайдер github не настроен")
}

func TestLoginRedirectsAndStoresState(t *testing.T) {
	state := newFakeState()
	handler := newTestServer(newFakeStore(), state, newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthLogin?provider=github")
	assertStatus(t, rec, http.StatusFound)

	location := rec.Header().Get("Location")
	parsed, err := url.Parse(location)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "https" || parsed.Host != "github.com" || parsed.Path != "/login/oauth/authorize" {
		t.Errorf("Location %q", location)
	}
	query := parsed.Query()
	if query.Get("client_id") != "cid" {
		t.Errorf("client_id %q", query.Get("client_id"))
	}
	if query.Get("redirect_uri") != callbackURL {
		t.Errorf("redirect_uri %q", query.Get("redirect_uri"))
	}
	if query.Get("scope") != "read:user" {
		t.Errorf("scope %q", query.Get("scope"))
	}
	stateValue := query.Get("state")
	if len(stateValue) != 64 {
		t.Fatalf("state %q is not 64 characters", stateValue)
	}
	raw, ok := state.values["auth:state:"+stateValue]
	if !ok {
		t.Fatal("state key missing in the state store")
	}
	var payload statePayloadView
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Provider != "github" || payload.Redirect != "/" {
		t.Errorf("state payload %s", raw)
	}
	if state.ttl != 10*time.Minute {
		t.Errorf("state TTL %v, want 10m", state.ttl)
	}
}

func TestLoginSanitizesRedirect(t *testing.T) {
	cases := []struct{ input, want string }{
		{"", "/"},
		{"x", "/"},
		{"//evil", "/"},
		{"/#day", "/#day"},
		{"/a?b=1", "/a?b=1"},
	}
	for _, tc := range cases {
		state := newFakeState()
		handler := newTestServer(newFakeStore(), state, newTestOAuth(t, http.StatusOK))
		rec := doRequest(t, handler, http.MethodGet, "/api/AuthLogin?provider=github&redirect="+url.QueryEscape(tc.input))
		assertStatus(t, rec, http.StatusFound)
		if len(state.values) != 1 {
			t.Fatalf("input %q: expected one state value, got %d", tc.input, len(state.values))
		}
		for _, raw := range state.values {
			var payload statePayloadView
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Redirect != tc.want {
				t.Errorf("input %q: redirect %q, want %q", tc.input, payload.Redirect, tc.want)
			}
		}
	}
}

func TestLoginDerivesCallbackFromHeaders(t *testing.T) {
	store := newFakeStore()
	state := newFakeState()
	oauth := newTestOAuth(t, http.StatusOK)
	svc := auth.NewService(store, state, oauth, auth.ServiceConfig{StateTTL: time.Minute, SessionDays: 30})
	handler := server.New(server.Deps{Auth: svc})
	rec := doRequest(t, handler, http.MethodGet, "http://dashboard.example/api/AuthLogin?provider=github",
		func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https, http") })
	assertStatus(t, rec, http.StatusFound)
	parsed, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.Query().Get("redirect_uri"); got != "https://dashboard.example/api/AuthCallback" {
		t.Errorf("redirect_uri %q", got)
	}
}

func TestLoginRedisFailure(t *testing.T) {
	state := newFakeState()
	state.putErr = errors.New("redis down")
	handler := newTestServer(newFakeStore(), state, newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthLogin?provider=github")
	assertStatus(t, rec, http.StatusServiceUnavailable)
	assertDetail(t, rec, "Сервис недоступен")
}

func TestCallbackWithoutCodeOrState(t *testing.T) {
	handler := newTestServer(newFakeStore(), newFakeState(), newTestOAuth(t, http.StatusOK))
	for _, target := range []string{
		"/api/AuthCallback",
		"/api/AuthCallback?code=abc",
		"/api/AuthCallback?state=abc",
		"/api/AuthCallback?code=&state=",
	} {
		rec := doRequest(t, handler, http.MethodGet, target)
		assertErrorRedirect(t, rec)
		if len(rec.Header().Values("Set-Cookie")) != 0 {
			t.Errorf("%s: unexpected Set-Cookie", target)
		}
	}
}

func TestCallbackUnknownState(t *testing.T) {
	handler := newTestServer(newFakeStore(), newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthCallback?code=abc&state="+strings.Repeat("a", 64))
	assertErrorRedirect(t, rec)
}

func TestCallbackStateSingleUse(t *testing.T) {
	state := newFakeState()
	handler := newTestServer(newFakeStore(), state, newTestOAuth(t, http.StatusOK))
	stateValue := mintState(t, handler, state, "/")

	first := doRequest(t, handler, http.MethodGet, "/api/AuthCallback?code=good&state="+stateValue)
	assertStatus(t, first, http.StatusFound)
	if len(state.values) != 0 {
		t.Fatalf("state values left after the first callback: %d", len(state.values))
	}

	second := doRequest(t, handler, http.MethodGet, "/api/AuthCallback?code=good&state="+stateValue)
	assertErrorRedirect(t, second)
}

func TestCallbackExchangeFailure(t *testing.T) {
	state := newFakeState()
	handler := newTestServer(newFakeStore(), state, newTestOAuth(t, http.StatusInternalServerError))
	stateValue := mintState(t, handler, state, "/")
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthCallback?code=good&state="+stateValue)
	assertErrorRedirect(t, rec)
	if len(rec.Header().Values("Set-Cookie")) != 0 {
		t.Error("unexpected Set-Cookie on exchange failure")
	}
}

func TestCallbackDeniedUser(t *testing.T) {
	store := newFakeStore()
	store.allowNewUsers = false
	state := newFakeState()
	handler := newTestServer(store, state, newTestOAuth(t, http.StatusOK))
	stateValue := mintState(t, handler, state, "/")
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthCallback?code=good&state="+stateValue)
	assertStatus(t, rec, http.StatusFound)
	if got := rec.Header().Get("Location"); got != "/?auth=denied" {
		t.Errorf("Location %q, want /?auth=denied", got)
	}
	if len(rec.Header().Values("Set-Cookie")) != 0 {
		t.Error("unexpected Set-Cookie for a denied user")
	}
	if len(store.sessions) != 0 {
		t.Errorf("sessions created for a denied user: %d", len(store.sessions))
	}
}

func TestCallbackSuccessCreatesSession(t *testing.T) {
	store := newFakeStore()
	state := newFakeState()
	handler := newTestServer(store, state, newTestOAuth(t, http.StatusOK))
	stateValue := mintState(t, handler, state, "/#day")
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthCallback?code=good&state="+stateValue,
		func(r *http.Request) { r.Header.Set("User-Agent", "test-agent") },
		func(r *http.Request) { r.Header.Set("X-Real-IP", "203.0.113.9") })
	assertStatus(t, rec, http.StatusFound)
	if got := rec.Header().Get("Location"); got != "/?auth=ok#day" {
		t.Errorf("Location %q, want /?auth=ok#day", got)
	}

	cookies := rec.Header().Values("Set-Cookie")
	if len(cookies) != 1 {
		t.Fatalf("Set-Cookie values %v", cookies)
	}
	cookie := cookies[0]
	for _, attr := range []string{"; Path=/", "; HttpOnly", "; SameSite=Lax", "; Max-Age=2592000"} {
		if !strings.Contains(cookie, attr) {
			t.Errorf("Set-Cookie %q lacks %q", cookie, attr)
		}
	}
	if strings.Contains(cookie, "Secure") {
		t.Errorf("Set-Cookie %q must not carry Secure", cookie)
	}
	token := strings.TrimPrefix(strings.Split(cookie, ";")[0], auth.SessionCookieName+"=")
	if len(token) != 64 {
		t.Fatalf("cookie token %q is not 64 characters", token)
	}

	sess, ok := store.sessions[auth.HashToken(token)]
	if !ok {
		t.Fatal("session missing in the store")
	}
	if sess.UserAgent == nil || *sess.UserAgent != "test-agent" {
		t.Errorf("session user agent %v", sess.UserAgent)
	}
	if sess.IP == nil || *sess.IP != "203.0.113.9" {
		t.Errorf("session ip %v", sess.IP)
	}
	if ttl := sess.ExpiresAt.Sub(sess.CreatedAt); ttl != 30*24*time.Hour {
		t.Errorf("session ttl %v, want 30d", ttl)
	}
}

func TestCallbackRedirectInsertsQueryParam(t *testing.T) {
	store := newFakeStore()
	state := newFakeState()
	handler := newTestServer(store, state, newTestOAuth(t, http.StatusOK))
	stateValue := mintState(t, handler, state, "/x?y=1")
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthCallback?code=good&state="+stateValue)
	assertStatus(t, rec, http.StatusFound)
	if got := rec.Header().Get("Location"); got != "/x?y=1&auth=ok" {
		t.Errorf("Location %q, want /x?y=1&auth=ok", got)
	}
}

func TestCallbackInfraFailure(t *testing.T) {
	t.Run("state store down", func(t *testing.T) {
		state := newFakeState()
		state.getErr = errors.New("redis down")
		handler := newTestServer(newFakeStore(), state, newTestOAuth(t, http.StatusOK))
		rec := doRequest(t, handler, http.MethodGet, "/api/AuthCallback?code=good&state="+strings.Repeat("a", 64))
		assertStatus(t, rec, http.StatusServiceUnavailable)
		assertDetail(t, rec, "Сервис недоступен")
	})
	t.Run("user store down", func(t *testing.T) {
		store := newFakeStore()
		store.upsertErr = errors.New("pg down")
		state := newFakeState()
		handler := newTestServer(store, state, newTestOAuth(t, http.StatusOK))
		stateValue := mintState(t, handler, state, "/")
		rec := doRequest(t, handler, http.MethodGet, "/api/AuthCallback?code=good&state="+stateValue)
		assertStatus(t, rec, http.StatusServiceUnavailable)
		assertDetail(t, rec, "Сервис недоступен")
	})
}

func TestMeRequiresCookie(t *testing.T) {
	handler := newTestServer(newFakeStore(), newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthMe")
	assertStatus(t, rec, http.StatusUnauthorized)
	assertDetail(t, rec, "Требуется авторизация")
	if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
		t.Errorf("WWW-Authenticate %q", got)
	}
	assertClearCookie(t, rec)
}

func TestMeRejectsBearer(t *testing.T) {
	store := newFakeStore()
	store.tokens[auth.HashToken("svc-token-0123456789abcdef")] = auth.ServiceToken{
		Label:  "svc",
		Scopes: []string{"users:read"},
	}
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthMe", withBearer("svc-token-0123456789abcdef"))
	assertStatus(t, rec, http.StatusUnauthorized)
	assertDetail(t, rec, "Требуется авторизация")
	assertClearCookie(t, rec)
}

func TestMeReturnsUser(t *testing.T) {
	store := newFakeStore()
	admin, token := seedAdmin(store)
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodGet, "/api/AuthMe", withCookie(token))
	assertStatus(t, rec, http.StatusOK)

	var body struct {
		ID        uuid.UUID `json:"id"`
		Login     string    `json:"login"`
		Name      string    `json:"name"`
		AvatarURL string    `json:"avatar_url"`
		Provider  string    `json:"provider"`
		Role      string    `json:"role"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.ID != admin.ID || body.Login != "boss" || body.Name != "boss" ||
		body.AvatarURL != "https://avatars.githubusercontent.com/u/1" || body.Provider != "github" || body.Role != "admin" {
		t.Errorf("body %s", rec.Body.String())
	}
}

func TestMeExpiredAndRevokedSessions(t *testing.T) {
	store := newFakeStore()
	user := seedUser(store, "boss", "admin", true, time.Now().UTC(), time.Time{})
	expired := "expired-session-cookie"
	seedSession(store, user, expired, time.Now().UTC().Add(-time.Hour), nil)
	revoked := "revoked-session-cookie"
	revokedAt := time.Now().UTC().Add(-time.Minute)
	seedSession(store, user, revoked, time.Now().UTC().Add(time.Hour), &revokedAt)
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))

	for _, token := range []string{expired, revoked} {
		rec := doRequest(t, handler, http.MethodGet, "/api/AuthMe", withCookie(token))
		assertStatus(t, rec, http.StatusUnauthorized)
		assertDetail(t, rec, "Требуется авторизация")
		assertClearCookie(t, rec)
		if rec.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Error("WWW-Authenticate missing")
		}
	}
}

func TestMeRevokesDeniedUser(t *testing.T) {
	store := newFakeStore()
	user := seedUser(store, "denied", "trader", false, time.Now().UTC(), time.Time{})
	token := "denied-session-cookie"
	seedSession(store, user, token, time.Now().UTC().Add(time.Hour), nil)
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))

	rec := doRequest(t, handler, http.MethodGet, "/api/AuthMe", withCookie(token))
	assertStatus(t, rec, http.StatusForbidden)
	assertDetail(t, rec, "Доступ запрещён")

	sess := store.sessions[auth.HashToken(token)]
	if sess.RevokedAt == nil {
		t.Error("denied user's session was not revoked")
	}
}

func TestLogoutRevokesAndClearsCookie(t *testing.T) {
	store := newFakeStore()
	_, token := seedAdmin(store)
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))

	rec := doRequest(t, handler, http.MethodPost, "/api/AuthLogout", withCookie(token))
	assertStatus(t, rec, http.StatusNoContent)
	assertClearCookie(t, rec)

	sess := store.sessions[auth.HashToken(token)]
	if sess.RevokedAt == nil {
		t.Error("logout did not revoke the session")
	}
}

func TestLogoutWithoutCookie(t *testing.T) {
	handler := newTestServer(newFakeStore(), newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodPost, "/api/AuthLogout")
	assertStatus(t, rec, http.StatusNoContent)
	assertClearCookie(t, rec)
}

func TestFetchUsersRequiresAdmin(t *testing.T) {
	store := newFakeStore()
	trader := seedUser(store, "trader", "trader", true, time.Now().UTC(), time.Time{})
	traderToken := "trader-session-cookie"
	seedSession(store, trader, traderToken, time.Now().UTC().Add(time.Hour), nil)
	store.tokens[auth.HashToken("svc-token-0123456789abcdef")] = auth.ServiceToken{
		Label:  "svc",
		Scopes: []string{"users:read"},
	}
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))

	rec := doRequest(t, handler, http.MethodGet, "/api/FetchUsers", withCookie(traderToken))
	assertStatus(t, rec, http.StatusForbidden)
	assertDetail(t, rec, "Доступ запрещён")

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchUsers", withBearer("svc-token-0123456789abcdef"))
	assertStatus(t, rec, http.StatusForbidden)
	assertDetail(t, rec, "Доступ запрещён")
}

func TestFetchUsersListsSortedForAdmin(t *testing.T) {
	store := newFakeStore()
	_, adminToken := seedAdmin(store)
	later := seedUser(store, "later", "trader", true,
		time.Date(2026, 11, 2, 11, 0, 0, 0, time.UTC), time.Time{})
	early := seedUser(store, "early", "admin", true,
		time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), time.Time{})
	aardvark := seedUser(store, "aardvark", "trader", true,
		time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC), time.Now().UTC())
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))

	rec := doRequest(t, handler, http.MethodGet, "/api/FetchUsers", withCookie(adminToken))
	assertStatus(t, rec, http.StatusOK)

	var body struct {
		Users []struct {
			ID          uuid.UUID `json:"id"`
			Login       string    `json:"login"`
			Role        string    `json:"role"`
			CreatedAt   string    `json:"created_at"`
			LastLoginAt *string   `json:"last_login_at"`
		} `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Users) != 4 {
		t.Fatalf("users %d, want 4", len(body.Users))
	}
	wantOrder := []uuid.UUID{early.ID, aardvark.ID, later.ID, store.users[0].ID}
	for i, want := range wantOrder {
		if body.Users[i].ID != want {
			t.Errorf("position %d: got %s, want %s", i, body.Users[i].ID, want)
		}
	}
	if !strings.Contains(rec.Body.String(), `"last_login_at":null`) {
		t.Errorf("body lacks a null last_login_at: %s", rec.Body.String())
	}
}

func TestFetchUsersEmptyArrayForAdmin(t *testing.T) {
	store := newFakeStore()
	ghost := seedUser(store, "ghost", "admin", true, time.Now().UTC(), time.Time{})
	store.users = nil
	seedGhost(store, ghost)
	token := "ghost-admin-session-cookie"
	seedSession(store, ghost, token, time.Now().UTC().Add(time.Hour), nil)
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doRequest(t, handler, http.MethodGet, "/api/FetchUsers", withCookie(token))
	assertStatus(t, rec, http.StatusOK)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"users":[]}` {
		t.Errorf("body %q, want {\"users\":[]}", got)
	}
}

func TestUpdateUserRoleRejectsUnknownRole(t *testing.T) {
	store := newFakeStore()
	_, adminToken := seedAdmin(store)
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doJSONRequest(t, handler, http.MethodPut, "/api/UpdateUserRole",
		`{"user_id":"`+uuid.NewString()+`","role":"owner"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertDetail(t, rec, "Неизвестная роль: owner")
}

func TestUpdateUserRoleRejectsOwnRole(t *testing.T) {
	store := newFakeStore()
	admin, adminToken := seedAdmin(store)
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doJSONRequest(t, handler, http.MethodPut, "/api/UpdateUserRole",
		`{"user_id":"`+admin.ID.String()+`","role":"trader"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusConflict)
	assertDetail(t, rec, "Нельзя менять собственную роль")
}

func TestUpdateUserRoleUnknownUser(t *testing.T) {
	store := newFakeStore()
	_, adminToken := seedAdmin(store)
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))
	rec := doJSONRequest(t, handler, http.MethodPut, "/api/UpdateUserRole",
		`{"user_id":"`+uuid.NewString()+`","role":"trader"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusNotFound)
	assertDetail(t, rec, "Пользователь не найден")
}

func TestUpdateUserRoleChangesRole(t *testing.T) {
	store := newFakeStore()
	_, adminToken := seedAdmin(store)
	target := seedUser(store, "octocat", "trader", true,
		time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC), time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC))
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))

	rec := doJSONRequest(t, handler, http.MethodPut, "/api/UpdateUserRole",
		`{"user_id":"`+target.ID.String()+`","role":"researcher"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusOK)

	var body struct {
		ID          uuid.UUID `json:"id"`
		Login       string    `json:"login"`
		Role        string    `json:"role"`
		CreatedAt   string    `json:"created_at"`
		LastLoginAt *string   `json:"last_login_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.ID != target.ID || body.Login != "octocat" || body.Role != "researcher" {
		t.Errorf("body %s", rec.Body.String())
	}
	if body.CreatedAt != "2026-11-10T09:30:00Z" {
		t.Errorf("created_at %q", body.CreatedAt)
	}
	if body.LastLoginAt == nil || *body.LastLoginAt != "2026-11-29T12:00:00Z" {
		t.Errorf("last_login_at %v", body.LastLoginAt)
	}
}

func TestUpdateUserRoleBodyValidation(t *testing.T) {
	store := newFakeStore()
	_, adminToken := seedAdmin(store)
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))

	cases := []struct {
		name   string
		body   string
		status int
		want   string
	}{
		{"missing role", `{"user_id":"` + uuid.NewString() + `"}`, http.StatusUnprocessableEntity, `Failed to deserialize body: field "role" is required`},
		{"missing user_id", `{"role":"admin"}`, http.StatusUnprocessableEntity, `Failed to deserialize body: field "user_id" is required`},
		{"null user_id", `{"user_id":null,"role":"admin"}`, http.StatusUnprocessableEntity, `Failed to deserialize body: field "user_id" must not be null`},
		{"wrong type", `{"user_id":42,"role":"admin"}`, http.StatusUnprocessableEntity, ""},
		{"malformed uuid", `{"user_id":"not-a-uuid","role":"admin"}`, http.StatusUnprocessableEntity, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSONRequest(t, handler, http.MethodPut, "/api/UpdateUserRole", tc.body, withCookie(adminToken))
			assertStatus(t, rec, tc.status)
			if tc.want != "" {
				assertDetail(t, rec, tc.want)
			}
		})
	}
}

func TestBearerTokenShapes(t *testing.T) {
	store := newFakeStore()
	store.tokens[auth.HashToken("svc-token-0123456789abcdef")] = auth.ServiceToken{
		Label:  "svc",
		Scopes: []string{"users:read"},
	}
	store.tokens[auth.HashToken("no-scope-token-012345678")] = auth.ServiceToken{
		Label: "noscope",
	}
	handler := newTestServer(store, newFakeState(), newTestOAuth(t, http.StatusOK))

	cases := []struct {
		name   string
		token  string
		status int
	}{
		{"short token", "short", http.StatusUnauthorized},
		{"unknown token", "unknown-but-valid-shape-token", http.StatusUnauthorized},
		{"empty scopes", "no-scope-token-012345678", http.StatusForbidden},
		{"scoped token", "svc-token-0123456789abcdef", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doRequest(t, handler, http.MethodGet, "/api/FetchUsers", withBearer(tc.token))
			assertStatus(t, rec, tc.status)
		})
	}
}

func TestRouterUnknownPathAndMethod(t *testing.T) {
	handler := newTestServer(newFakeStore(), newFakeState(), newTestOAuth(t, http.StatusOK))

	rec := doRequest(t, handler, http.MethodGet, "/api/Unknown")
	assertStatus(t, rec, http.StatusNotFound)
	if rec.Body.Len() != 0 {
		t.Errorf("404 body %q, want empty", rec.Body.String())
	}

	rec = doRequest(t, handler, http.MethodDelete, "/health")
	assertStatus(t, rec, http.StatusMethodNotAllowed)
	if rec.Body.Len() != 0 {
		t.Errorf("405 body %q, want empty", rec.Body.String())
	}
	if got := rec.Header().Get("Allow"); got != "GET" {
		t.Errorf("Allow %q, want GET", got)
	}
}
