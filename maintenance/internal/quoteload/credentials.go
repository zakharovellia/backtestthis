package quoteload

import (
	"context"
	"fmt"
	"math"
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
// some answers and as numbers in others, so both are accepted; an empty,
// malformed, negative, or non-finite field reports false and the candle is
// dropped.
func parseFloat(raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, false
	}
	return value, true
}

// sanitize strips a secret from an error text: provider errors are stored in
// the run row and the logs, so a reflected credential must never leak there.
// The original error stays wrapped, so a sentinel like ErrNotConfigured keeps
// matching through errors.Is.
func sanitize(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "…")
		}
	}
	if text == err.Error() {
		return err
	}
	return &sanitizedError{err: err, text: text}
}

// sanitizedError is a scrubbed error that keeps the original reachable for
// errors.Is and errors.As.
type sanitizedError struct {
	err  error
	text string
}

func (e *sanitizedError) Error() string { return e.text }

func (e *sanitizedError) Unwrap() error { return e.err }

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
