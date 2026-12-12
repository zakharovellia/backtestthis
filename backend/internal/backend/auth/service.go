package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Service errors separate the outcomes callers branch on from
// infrastructure failures, which always answer 503.
var (
	ErrUnknownProvider       = errors.New("unknown provider")
	ErrProviderNotConfigured = errors.New("provider not configured")
	ErrCallbackFailed        = errors.New("callback failed")
	ErrDenied                = errors.New("user is not allowed")
	ErrEmptyScopes           = errors.New("service token has no scopes")
)

// ServiceConfig carries the tunables handlers and middlewares share.
type ServiceConfig struct {
	StateTTL     time.Duration
	SessionDays  int
	CookieSecure bool
	CallbackURL  string
}

// Service owns the auth business rules between HTTP and the stores.
type Service struct {
	store Store
	state StateStore
	oauth *OAuth
	cfg   ServiceConfig
}

// NewService wires the service over its stores and OAuth client.
func NewService(store Store, state StateStore, oauth *OAuth, cfg ServiceConfig) *Service {
	return &Service{store: store, state: state, oauth: oauth, cfg: cfg}
}

// StartLogin validates the provider, stores a one-time state, and returns
// the provider consent page URL.
func (s *Service) StartLogin(ctx context.Context, provider, redirect, callbackURL string) (string, error) {
	if !knownProviders[provider] {
		return "", ErrUnknownProvider
	}
	if !s.oauth.Configured(provider) {
		return "", ErrProviderNotConfigured
	}
	state, err := NewToken()
	if err != nil {
		return "", fmt.Errorf("generate state: %w", err)
	}
	payload, err := json.Marshal(statePayload{Provider: provider, Redirect: redirect})
	if err != nil {
		return "", fmt.Errorf("encode state: %w", err)
	}
	if err := s.state.Put(ctx, StateKey(state), payload, s.cfg.StateTTL); err != nil {
		return "", fmt.Errorf("store oauth state: %w", err)
	}
	return s.oauth.AuthorizeURL(state, callbackURL), nil
}

// FinishResult carries the callback outcome: a session token with the
// return path, or a denial.
type FinishResult struct {
	Token    string
	Redirect string
	Denied   bool
}

// FinishLogin consumes the one-time state, exchanges the code for a
// profile, upserts the user, and opens a session. A consumed, unknown, or
// unparsable state and a failed exchange return ErrCallbackFailed, which
// the handler maps to the error redirect.
func (s *Service) FinishLogin(ctx context.Context, code, state, userAgent, ip string) (FinishResult, error) {
	raw, err := s.state.TakeDel(ctx, StateKey(state))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return FinishResult{}, fmt.Errorf("%w: state not found", ErrCallbackFailed)
		}
		return FinishResult{}, fmt.Errorf("take oauth state: %w", err)
	}
	var payload statePayload
	if err := json.Unmarshal(raw, &payload); err != nil || !knownProviders[payload.Provider] {
		return FinishResult{}, fmt.Errorf("%w: bad state payload", ErrCallbackFailed)
	}
	profile, err := s.oauth.Exchange(ctx, code)
	if err != nil {
		return FinishResult{}, fmt.Errorf("%w: %v", ErrCallbackFailed, err)
	}
	user, err := s.store.UpsertUser(ctx, payload.Provider, profile)
	if err != nil {
		return FinishResult{}, fmt.Errorf("upsert user: %w", err)
	}
	if !user.IsAllowed {
		return FinishResult{Redirect: "/?auth=denied", Denied: true}, nil
	}
	token, err := NewToken()
	if err != nil {
		return FinishResult{}, fmt.Errorf("generate session token: %w", err)
	}
	now := time.Now().UTC()
	session := Session{
		ID:        uuid.New(),
		UserID:    user.ID,
		TokenHash: HashToken(token),
		CreatedAt: now,
		ExpiresAt: now.Add(time.Duration(s.cfg.SessionDays) * 24 * time.Hour),
	}
	if userAgent != "" {
		session.UserAgent = &userAgent
	}
	if ip != "" {
		session.IP = &ip
	}
	if err := s.store.CreateSession(ctx, session); err != nil {
		return FinishResult{}, fmt.Errorf("create session: %w", err)
	}
	return FinishResult{Token: token, Redirect: withAuthParam(payload.Redirect, "auth=ok")}, nil
}

// SessionActor resolves a session cookie token to an actor. A denied user's
// session is revoked before ErrDenied returns.
func (s *Service) SessionActor(ctx context.Context, token string) (Actor, error) {
	hash := HashToken(token)
	_, user, err := s.store.SessionUser(ctx, hash)
	if err != nil {
		return Actor{}, err
	}
	if !user.IsAllowed {
		if err := s.store.RevokeSession(ctx, hash); err != nil {
			return Actor{}, fmt.Errorf("revoke denied session: %w", err)
		}
		return Actor{}, ErrDenied
	}
	return Actor{Kind: KindSession, User: &user}, nil
}

// BearerActor resolves an Authorization bearer token to an actor.
func (s *Service) BearerActor(ctx context.Context, token string) (Actor, error) {
	if !validServiceToken(token) {
		return Actor{}, ErrNotFound
	}
	t, err := s.store.ServiceTokenByHash(ctx, HashToken(token))
	if err != nil {
		return Actor{}, err
	}
	if len(t.Scopes) == 0 {
		return Actor{}, ErrEmptyScopes
	}
	return Actor{Kind: KindService, Scopes: t.Scopes}, nil
}

// ListUsers returns every user ordered by created_at, then login.
func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	sort.Slice(users, func(i, j int) bool {
		if !users[i].CreatedAt.Equal(users[j].CreatedAt) {
			return users[i].CreatedAt.Before(users[j].CreatedAt)
		}
		return users[i].Login < users[j].Login
	})
	return users, nil
}

// UpdateUserRole sets one user's role.
func (s *Service) UpdateUserRole(ctx context.Context, id uuid.UUID, role string) (User, error) {
	return s.store.UpdateUserRole(ctx, id, role)
}

// RevokeSession revokes a session by raw token; absence is not an error.
func (s *Service) RevokeSession(ctx context.Context, token string) error {
	return s.store.RevokeSession(ctx, HashToken(token))
}

// SanitizeRedirect normalizes a post-login return path: absolute paths only,
// no protocol-relative prefix, backslashes and line breaks folded to "/".
func SanitizeRedirect(redirect string) string {
	redirect = strings.NewReplacer("\\", "/", "\n", "/", "\r", "/").Replace(redirect)
	if redirect == "" || !strings.HasPrefix(redirect, "/") || strings.HasPrefix(redirect, "//") {
		return "/"
	}
	return redirect
}

// withAuthParam inserts "name=value" into a path's query, before any
// fragment.
func withAuthParam(path, param string) string {
	withoutFragment, fragment, _ := strings.Cut(path, "#")
	base, query, _ := strings.Cut(withoutFragment, "?")
	if query == "" {
		return base + "?" + param + joinFragment(fragment)
	}
	return base + "?" + query + "&" + param + joinFragment(fragment)
}

func joinFragment(fragment string) string {
	if fragment == "" {
		return ""
	}
	return "#" + fragment
}

// validServiceToken checks the 16-512 printable ASCII token shape.
func validServiceToken(token string) bool {
	if len(token) < 16 || len(token) > 512 {
		return false
	}
	for i := range len(token) {
		if token[i] < 0x20 || token[i] > 0x7E {
			return false
		}
	}
	return true
}

type actorContextKey struct{}

// WithActor stores the authenticated actor in the request context.
func WithActor(ctx context.Context, actor Actor) context.Context {
	return context.WithValue(ctx, actorContextKey{}, actor)
}

// ActorFromContext returns the authenticated actor, if any.
func ActorFromContext(ctx context.Context) (Actor, bool) {
	actor, ok := ctx.Value(actorContextKey{}).(Actor)
	return actor, ok
}

// Authenticate requires a valid bt_session cookie.
func Authenticate(svc *Service, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(SessionCookieName)
		if err != nil || cookie.Value == "" {
			unauthorized(w)
			return
		}
		actor, err := svc.SessionActor(r.Context(), cookie.Value)
		if !actorError(w, err) {
			return
		}
		next(w, r.WithContext(WithActor(r.Context(), actor)))
	}
}

// RequireActor accepts a service bearer token or, without one, a session cookie.
func RequireActor(svc *Service, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if header := r.Header.Get("Authorization"); strings.HasPrefix(header, "Bearer ") {
			actor, err := svc.BearerActor(r.Context(), strings.TrimPrefix(header, "Bearer "))
			if !actorError(w, err) {
				return
			}
			next(w, r.WithContext(WithActor(r.Context(), actor)))
			return
		}
		Authenticate(svc, next)(w, r)
	}
}

// RequireSession passes only session actors: creation endpoints that
// attribute their object to a user's login answer 403 to service tokens.
func RequireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := ActorFromContext(r.Context())
		if !ok || actor.Kind != KindSession {
			forbidden(w)
			return
		}
		next(w, r)
	}
}

// RequireAdmin passes only session actors with the admin role.
func RequireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := ActorFromContext(r.Context())
		if !ok || actor.Kind != KindSession || actor.User == nil || actor.User.Role != "admin" {
			forbidden(w)
			return
		}
		next(w, r)
	}
}

// actorError renders auth failures and reports whether the call may proceed.
func actorError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, ErrEmptyScopes), errors.Is(err, ErrDenied):
		forbidden(w)
	case errors.Is(err, ErrNotFound):
		unauthorized(w)
	case err != nil:
		unavailable(w)
	default:
		return true
	}
	return false
}
