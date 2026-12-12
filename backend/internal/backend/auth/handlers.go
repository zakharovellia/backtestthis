package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Handlers serve the auth endpoints.
type Handlers struct {
	Svc *Service
}

// Health answers the liveness probe.
func (h *Handlers) Health(w http.ResponseWriter, r *http.Request) {
	web.WriteJSON(w, http.StatusOK, map[string]string{"status": "healthy"})
}

// Login starts an OAuth login and redirects to the provider.
func (h *Handlers) Login(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	provider := query.Get("provider")
	if provider == "" {
		web.Error(w, http.StatusUnprocessableEntity, "Не указан провайдер")
		return
	}
	redirect := SanitizeRedirect(query.Get("redirect"))
	authorizeURL, err := h.Svc.StartLogin(r.Context(), provider, redirect, h.callbackURL(r))
	if err != nil {
		switch {
		case errors.Is(err, ErrUnknownProvider):
			web.Error(w, http.StatusUnprocessableEntity, "Неизвестный провайдер: "+provider)
		case errors.Is(err, ErrProviderNotConfigured):
			web.Error(w, http.StatusServiceUnavailable, "Провайдер "+provider+" не настроен")
		default:
			slog.Error("auth login failed", "error", err)
			unavailable(w)
		}
		return
	}
	w.Header().Set("Location", authorizeURL)
	w.WriteHeader(http.StatusFound)
}

// Callback finishes the OAuth login and sets the session cookie.
func (h *Handlers) Callback(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	code := query.Get("code")
	state := query.Get("state")
	if code == "" || state == "" {
		authErrorRedirect(w)
		return
	}
	result, err := h.Svc.FinishLogin(r.Context(), code, state, r.UserAgent(), clientIP(r))
	if err != nil {
		if errors.Is(err, ErrCallbackFailed) {
			authErrorRedirect(w)
			return
		}
		slog.Error("auth callback failed", "error", err)
		unavailable(w)
		return
	}
	if result.Denied {
		w.Header().Set("Location", result.Redirect)
		w.WriteHeader(http.StatusFound)
		return
	}
	w.Header().Add("Set-Cookie", SessionCookieHeader(result.Token, h.Svc.cfg.SessionDays, h.Svc.cfg.CookieSecure))
	w.Header().Set("Location", result.Redirect)
	w.WriteHeader(http.StatusFound)
}

// Me answers with the current session's user.
func (h *Handlers) Me(w http.ResponseWriter, r *http.Request) {
	actor, ok := ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		unauthorized(w)
		return
	}
	u := actor.User
	web.WriteJSON(w, http.StatusOK, MeView{
		ID:        u.ID,
		Login:     u.Login,
		Name:      u.Name,
		AvatarURL: u.AvatarURL,
		Provider:  u.Provider,
		Role:      u.Role,
	})
}

// Logout revokes the session when a cookie is present and always clears the
// cookie.
func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(SessionCookieName); err == nil && cookie.Value != "" {
		if err := h.Svc.RevokeSession(r.Context(), cookie.Value); err != nil {
			slog.Error("auth logout failed", "error", err)
			unavailable(w)
			return
		}
	}
	w.Header().Add("Set-Cookie", ClearSessionCookieHeader())
	w.WriteHeader(http.StatusNoContent)
}

// FetchUsers lists every user for the role management screen.
func (h *Handlers) FetchUsers(w http.ResponseWriter, r *http.Request) {
	users, err := h.Svc.ListUsers(r.Context())
	if err != nil {
		slog.Error("fetch users failed", "error", err)
		unavailable(w)
		return
	}
	views := make([]UserView, 0, len(users))
	for _, u := range users {
		views = append(views, UserViewFrom(u))
	}
	web.WriteJSON(w, http.StatusOK, usersView{Users: views})
}

type updateRoleRequest struct {
	UserID uuid.UUID `json:"user_id"`
	Role   string    `json:"role"`
}

// UpdateUserRole changes one user's role.
func (h *Handlers) UpdateUserRole(w http.ResponseWriter, r *http.Request) {
	var req updateRoleRequest
	if !web.ApiJSON(w, r, &req) {
		return
	}
	actor, ok := ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	if !validRoles[req.Role] {
		web.Error(w, http.StatusUnprocessableEntity, "Неизвестная роль: "+req.Role)
		return
	}
	if actor.User.ID == req.UserID {
		web.Error(w, http.StatusConflict, "Нельзя менять собственную роль")
		return
	}
	user, err := h.Svc.UpdateUserRole(r.Context(), req.UserID, req.Role)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			web.Error(w, http.StatusNotFound, "Пользователь не найден")
			return
		}
		slog.Error("update user role failed", "error", err)
		unavailable(w)
		return
	}
	web.WriteJSON(w, http.StatusOK, UserViewFrom(user))
}

// callbackURL prefers AUTH_CALLBACK_URL and otherwise rebuilds the callback
// address from request headers.
func (h *Handlers) callbackURL(r *http.Request) string {
	if h.Svc.cfg.CallbackURL != "" {
		return h.Svc.cfg.CallbackURL
	}
	scheme := r.Header.Get("X-Forwarded-Proto")
	if scheme == "" {
		scheme = "http"
	}
	if first, _, found := strings.Cut(scheme, ","); found {
		scheme = strings.TrimSpace(first)
	}
	host := r.Host
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host + "/api/AuthCallback"
}

// clientIP prefers X-Real-IP and otherwise the first X-Forwarded-For value.
func clientIP(r *http.Request) string {
	if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" {
		return ip
	}
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		first, _, _ := strings.Cut(forwarded, ",")
		return strings.TrimSpace(first)
	}
	return ""
}

func authErrorRedirect(w http.ResponseWriter) {
	w.Header().Set("Location", "/?auth=error")
	w.WriteHeader(http.StatusFound)
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Add("Set-Cookie", ClearSessionCookieHeader())
	w.Header().Set("WWW-Authenticate", "Bearer")
	web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
}

func forbidden(w http.ResponseWriter) {
	web.Error(w, http.StatusForbidden, "Доступ запрещён")
}

func unavailable(w http.ResponseWriter) {
	web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
}
