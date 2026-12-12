// Package auth implements login, sessions, user roles, and service tokens.
package auth

import (
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// User is a row of trading_helper.users.
type User struct {
	ID             uuid.UUID
	Provider       string
	ProviderUserID string
	Login          string
	Name           *string
	AvatarURL      *string
	Role           string
	IsAllowed      bool
	CreatedAt      time.Time
	LastLoginAt    *time.Time
}

// UserView is the JSON shape of a user returned by the API.
type UserView struct {
	ID          uuid.UUID      `json:"id"`
	Login       string         `json:"login"`
	Name        *string        `json:"name"`
	AvatarURL   *string        `json:"avatar_url"`
	Provider    string         `json:"provider"`
	Role        string         `json:"role"`
	CreatedAt   web.Timestamp  `json:"created_at"`
	LastLoginAt *web.Timestamp `json:"last_login_at"`
}

// MeView is the subset of user fields GET /api/AuthMe returns.
type MeView struct {
	ID        uuid.UUID `json:"id"`
	Login     string    `json:"login"`
	Name      *string   `json:"name"`
	AvatarURL *string   `json:"avatar_url"`
	Provider  string    `json:"provider"`
	Role      string    `json:"role"`
}

// usersView wraps the FetchUsers response array so it is never null.
type usersView struct {
	Users []UserView `json:"users"`
}

// Session is a row of trading_helper.sessions.
type Session struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	TokenHash string
	CreatedAt time.Time
	ExpiresAt time.Time
	RevokedAt *time.Time
	UserAgent *string
	IP        *string
}

// ServiceToken is a row of trading_helper.service_tokens.
type ServiceToken struct {
	ID        uuid.UUID
	Label     string
	TokenHash string
	Scopes    []string
	CreatedAt time.Time
	RevokedAt *time.Time
}

// Actor kinds.
const (
	KindSession uint8 = 1
	KindService uint8 = 2
)

// Actor is the authenticated caller: a browser session or a service token.
type Actor struct {
	Kind   uint8
	User   *User
	Scopes []string
}

// OAuthProfile is the provider identity exchanged for an auth code.
type OAuthProfile struct {
	ProviderUserID string
	Login          string
	Name           *string
	AvatarURL      *string
}

// UserViewFrom projects a user onto its JSON view.
func UserViewFrom(u User) UserView {
	view := UserView{
		ID:        u.ID,
		Login:     u.Login,
		Name:      u.Name,
		AvatarURL: u.AvatarURL,
		Provider:  u.Provider,
		Role:      u.Role,
		CreatedAt: web.Timestamp(u.CreatedAt),
	}
	if u.LastLoginAt != nil {
		last := web.Timestamp(*u.LastLoginAt)
		view.LastLoginAt = &last
	}
	return view
}

// knownProviders are the login providers the API accepts in queries.
var knownProviders = map[string]bool{"x": true, "google": true, "github": true}

// validRoles are the roles UpdateUserRole accepts.
var validRoles = map[string]bool{"admin": true, "trader": true, "researcher": true}
