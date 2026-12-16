package quoteload

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Credentials resolves the provider endpoint and the platform connection
// secret an authenticated client needs. The loader passes the Store through,
// so the exchange clients never touch PostgreSQL themselves.
type Credentials interface {
	Endpoint(ctx context.Context, provider, channel string) (string, bool, error)
	ServiceSecret(ctx context.Context, provider, field string) (string, bool, error)
}

// parseFloat reads a provider price. The exchanges send prices as strings in
// some answers and as numbers in others, so both are accepted; an empty or
// malformed field reports false and the candle is dropped.
func parseFloat(raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// sanitize strips a secret from an error text: provider errors are stored in
// the run row and the logs, so a reflected credential must never leak there.
func sanitize(err error, secrets ...string) error {
	text := err.Error()
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "…")
		}
	}
	return errors.New(text)
}

// endpointOf resolves one provider endpoint or reports ErrNotConfigured.
func endpointOf(ctx context.Context, creds Credentials, provider, channel string) (string, error) {
	base, ok, err := creds.Endpoint(ctx, provider, channel)
	if err != nil {
		return "", err
	}
	if !ok || base == "" {
		return "", fmt.Errorf("%w: у провайдера %s нет активного адреса %s",
			ErrNotConfigured, provider, channel)
	}
	return base, nil
}
