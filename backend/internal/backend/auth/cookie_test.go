package auth_test

import (
	"testing"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
)

func TestSessionCookieHeader(t *testing.T) {
	got := auth.SessionCookieHeader("abcd1234", 30, false)
	want := "bt_session=abcd1234; Path=/; HttpOnly; SameSite=Lax; Max-Age=2592000"
	if got != want {
		t.Errorf("session cookie %q, want %q", got, want)
	}

	secure := auth.SessionCookieHeader("abcd1234", 1, true)
	wantSecure := "bt_session=abcd1234; Path=/; HttpOnly; SameSite=Lax; Max-Age=86400; Secure"
	if secure != wantSecure {
		t.Errorf("secure session cookie %q, want %q", secure, wantSecure)
	}
}

func TestClearSessionCookieHeader(t *testing.T) {
	got := auth.ClearSessionCookieHeader()
	want := "bt_session=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0"
	if got != want {
		t.Errorf("clear cookie %q, want %q", got, want)
	}
}

func TestNewTokenAndHash(t *testing.T) {
	token, err := auth.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 64 {
		t.Errorf("token %q is not 64 characters", token)
	}
	for _, c := range token {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Errorf("token %q is not hex", token)
			break
		}
	}
	if auth.HashToken(token) != auth.HashToken(token) {
		t.Error("HashToken is not deterministic")
	}
}
