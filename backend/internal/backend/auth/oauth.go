package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OAuthConfig points the client at one provider's OAuth endpoints.
type OAuthConfig struct {
	ClientID     string
	Secret       string
	AuthorizeURL string
	TokenURL     string
	APIURL       string
	HTTPClient   *http.Client
}

// OAuth exchanges auth codes for provider profiles.
type OAuth struct {
	cfg    OAuthConfig
	client *http.Client
}

// NewOAuth prepares the client; a nil HTTP client means one with a 15s
// timeout so a hanging provider endpoint cannot pin callback goroutines.
func NewOAuth(cfg OAuthConfig) *OAuth {
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &OAuth{cfg: cfg, client: client}
}

// Configured reports whether provider can start a login.
func (o *OAuth) Configured(provider string) bool {
	return provider == "github" && o.cfg.ClientID != "" && o.cfg.Secret != ""
}

// AuthorizeURL builds the provider consent page redirect target.
func (o *OAuth) AuthorizeURL(state, redirectURI string) string {
	query := url.Values{}
	query.Set("client_id", o.cfg.ClientID)
	query.Set("redirect_uri", redirectURI)
	query.Set("scope", "read:user")
	query.Set("state", state)
	return o.cfg.AuthorizeURL + "?" + query.Encode()
}

// Exchange trades an auth code for the provider profile.
func (o *OAuth) Exchange(ctx context.Context, code string) (OAuthProfile, error) {
	token, err := o.requestToken(ctx, code)
	if err != nil {
		return OAuthProfile{}, err
	}
	profile, err := o.requestUser(ctx, token)
	if err != nil {
		return OAuthProfile{}, err
	}
	if profile.ProviderUserID == "" || profile.Login == "" {
		return OAuthProfile{}, errors.New("profile misses id or login")
	}
	return profile, nil
}

func (o *OAuth) requestToken(ctx context.Context, code string) (string, error) {
	form := url.Values{}
	form.Set("client_id", o.cfg.ClientID)
	form.Set("client_secret", o.cfg.Secret)
	form.Set("code", code)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := o.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("token request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token request: status %d", resp.StatusCode)
	}
	var payload struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", fmt.Errorf("token response: %w", err)
	}
	if payload.AccessToken == "" {
		return "", errors.New("token response has no access_token")
	}
	return payload.AccessToken, nil
}

func (o *OAuth) requestUser(ctx context.Context, accessToken string) (OAuthProfile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.cfg.APIURL+"/user", nil)
	if err != nil {
		return OAuthProfile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", "backtestthis-backend")
	req.Header.Set("Accept", "application/json")
	resp, err := o.client.Do(req)
	if err != nil {
		return OAuthProfile{}, fmt.Errorf("profile request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return OAuthProfile{}, fmt.Errorf("profile request: status %d", resp.StatusCode)
	}
	var payload struct {
		ID        json.Number `json:"id"`
		Login     string      `json:"login"`
		Name      *string     `json:"name"`
		AvatarURL *string     `json:"avatar_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return OAuthProfile{}, fmt.Errorf("profile response: %w", err)
	}
	return OAuthProfile{
		ProviderUserID: payload.ID.String(),
		Login:          payload.Login,
		Name:           payload.Name,
		AvatarURL:      payload.AvatarURL,
	}, nil
}
