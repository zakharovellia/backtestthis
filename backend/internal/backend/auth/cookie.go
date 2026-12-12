package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// SessionCookieName is the browser session cookie.
const SessionCookieName = "bt_session"

// sessionCookieAttrs are the fixed attributes of the session cookie.
const sessionCookieAttrs = "; Path=/; HttpOnly; SameSite=Lax"

// NewToken returns a 64-character hex token from 32 random bytes.
func NewToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// HashToken maps a session or service token to its storage form.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// SessionCookieHeader builds the Set-Cookie value for a fresh session.
func SessionCookieHeader(token string, days int, secure bool) string {
	value := SessionCookieName + "=" + token + sessionCookieAttrs +
		"; Max-Age=" + strconv.Itoa(days*86400)
	if secure {
		value += "; Secure"
	}
	return value
}

// ClearSessionCookieHeader builds the Set-Cookie value that expires the
// session cookie.
func ClearSessionCookieHeader() string {
	return SessionCookieName + "=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0"
}
