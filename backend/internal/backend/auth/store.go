package auth

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound reports a missing row or key.
var ErrNotFound = errors.New("not found")

// Store persists users, sessions, and service tokens.
type Store interface {
	UpsertUser(ctx context.Context, provider string, profile OAuthProfile) (User, error)
	GetUser(ctx context.Context, id uuid.UUID) (User, error)
	ListUsers(ctx context.Context) ([]User, error)
	UpdateUserRole(ctx context.Context, id uuid.UUID, role string) (User, error)
	CreateSession(ctx context.Context, session Session) error
	SessionUser(ctx context.Context, tokenHash string) (Session, User, error)
	RevokeSession(ctx context.Context, tokenHash string) error
	ServiceTokenByHash(ctx context.Context, hash string) (ServiceToken, error)
}

const userColumns = `id, provider, provider_user_id, login, name, avatar_url, role, is_allowed, created_at, last_login_at`

// PgStore is the PostgreSQL Store.
type PgStore struct {
	pool *pgxpool.Pool
}

// NewPgStore wraps a pgxpool as a Store.
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool}
}

// UpsertUser inserts or refreshes a provider identity and stamps the login
// time. New users start as disallowed traders.
func (s *PgStore) UpsertUser(ctx context.Context, provider string, profile OAuthProfile) (User, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO trading_helper.users (provider, provider_user_id, login, name, avatar_url, last_login_at)
		VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (provider, provider_user_id) DO UPDATE
		SET login = EXCLUDED.login, name = EXCLUDED.name, avatar_url = EXCLUDED.avatar_url,
			last_login_at = now(), updated_at = now()
		RETURNING `+userColumns,
		provider, profile.ProviderUserID, profile.Login, profile.Name, profile.AvatarURL)
	return scanUser(row)
}

// GetUser reads one user by id.
func (s *PgStore) GetUser(ctx context.Context, id uuid.UUID) (User, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM trading_helper.users WHERE id = $1`, id)
	return scanUser(row)
}

// ListUsers reads every user ordered by created_at, then login.
func (s *PgStore) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userColumns+` FROM trading_helper.users ORDER BY created_at, login`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// UpdateUserRole sets a user's role and returns the fresh row.
func (s *PgStore) UpdateUserRole(ctx context.Context, id uuid.UUID, role string) (User, error) {
	row := s.pool.QueryRow(ctx,
		`UPDATE trading_helper.users SET role = $2, updated_at = now() WHERE id = $1 RETURNING `+userColumns,
		id, role)
	return scanUser(row)
}

// CreateSession stores one session row.
func (s *PgStore) CreateSession(ctx context.Context, session Session) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO trading_helper.sessions (id, user_id, token_hash, created_at, expires_at, revoked_at, user_agent, ip)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		session.ID, session.UserID, session.TokenHash, session.CreatedAt, session.ExpiresAt,
		session.RevokedAt, session.UserAgent, session.IP)
	return err
}

// SessionUser reads the live session with its user; revoked and expired
// sessions read as ErrNotFound.
func (s *PgStore) SessionUser(ctx context.Context, tokenHash string) (Session, User, error) {
	var sess Session
	var u User
	row := s.pool.QueryRow(ctx, `
		SELECT s.id, s.user_id, s.token_hash, s.created_at, s.expires_at, s.revoked_at, s.user_agent, s.ip,
			u.id, u.provider, u.provider_user_id, u.login, u.name, u.avatar_url, u.role, u.is_allowed,
			u.created_at, u.last_login_at
		FROM trading_helper.sessions s
		JOIN trading_helper.users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now()`, tokenHash)
	err := row.Scan(&sess.ID, &sess.UserID, &sess.TokenHash, &sess.CreatedAt, &sess.ExpiresAt, &sess.RevokedAt,
		&sess.UserAgent, &sess.IP,
		&u.ID, &u.Provider, &u.ProviderUserID, &u.Login, &u.Name, &u.AvatarURL, &u.Role, &u.IsAllowed,
		&u.CreatedAt, &u.LastLoginAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, User{}, ErrNotFound
	}
	if err != nil {
		return Session{}, User{}, err
	}
	return sess, u, nil
}

// RevokeSession stamps revoked_at; revoking an absent or already revoked
// session is not an error.
func (s *PgStore) RevokeSession(ctx context.Context, tokenHash string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE trading_helper.sessions SET revoked_at = now() WHERE token_hash = $1 AND revoked_at IS NULL`,
		tokenHash)
	return err
}

// ServiceTokenByHash reads one live service token by hash.
func (s *PgStore) ServiceTokenByHash(ctx context.Context, hash string) (ServiceToken, error) {
	var t ServiceToken
	err := s.pool.QueryRow(ctx, `
		SELECT id, label, token_hash, scopes, created_at, revoked_at
		FROM trading_helper.service_tokens
		WHERE token_hash = $1 AND revoked_at IS NULL`, hash).
		Scan(&t.ID, &t.Label, &t.TokenHash, &t.Scopes, &t.CreatedAt, &t.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ServiceToken{}, ErrNotFound
	}
	if err != nil {
		return ServiceToken{}, err
	}
	return t, nil
}

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Provider, &u.ProviderUserID, &u.Login, &u.Name, &u.AvatarURL,
		&u.Role, &u.IsAllowed, &u.CreatedAt, &u.LastLoginAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	return u, nil
}
