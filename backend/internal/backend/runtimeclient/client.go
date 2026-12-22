// Package runtimeclient calls the internal Rust runtime API.
package runtimeclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrNotConfigured says RUNTIME_URL is empty.
var ErrNotConfigured = errors.New("RUNTIME_URL не настроен")

// UpstreamError carries an HTTP error returned by the runtime.
type UpstreamError struct {
	Status int
	Detail string
}

func (e *UpstreamError) Error() string { return e.Detail }

// Client talks JSON over HTTP to runtime-api.
type Client struct {
	baseURL string
	http    *http.Client
}

// New builds a client over baseURL.
func New(baseURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		http:    &http.Client{Timeout: 20 * time.Second},
	}
}

func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	if c == nil || c.baseURL == "" {
		return nil, ErrNotConfigured
	}
	var payload []byte
	var err error
	switch v := body.(type) {
	case nil:
	case []byte:
		payload = v
	case json.RawMessage:
		payload = v
	default:
		payload, err = json.Marshal(v)
		if err != nil {
			return nil, err
		}
	}
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var parsed struct {
			Detail string `json:"detail"`
			Error  string `json:"error"`
		}
		_ = json.Unmarshal(data, &parsed)
		detail := parsed.Detail
		if detail == "" {
			detail = parsed.Error
		}
		if detail == "" {
			detail = fmt.Sprintf("runtime ответил %d", resp.StatusCode)
		}
		return nil, &UpstreamError{Status: resp.StatusCode, Detail: detail}
	}
	return data, nil
}

// Health fetches runtime-api's /health payload (including its build version).
func (c *Client) Health(ctx context.Context) (json.RawMessage, error) {
	return c.Get(ctx, "/health")
}

// Post calls a POST endpoint and returns the raw response body.
func (c *Client) Post(ctx context.Context, path string, body any) (json.RawMessage, error) {
	data, err := c.do(ctx, http.MethodPost, path, body)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}

// Get calls a GET endpoint.
func (c *Client) Get(ctx context.Context, path string) (json.RawMessage, error) {
	data, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}

// Catalog returns built-in and custom indicator definitions plus SDK.
func (c *Client) Catalog(ctx context.Context) (json.RawMessage, error) {
	return c.Get(ctx, "/internal/v1/catalog")
}

// ComputeSeries calculates indicator series for charts.
func (c *Client) ComputeSeries(ctx context.Context, body any) (json.RawMessage, error) {
	return c.Post(ctx, "/internal/v1/indicators/compute", body)
}

// Smoke runs a draft strategy or indicator on recent candles.
func (c *Client) Smoke(ctx context.Context, body any) (json.RawMessage, error) {
	return c.Post(ctx, "/internal/v1/artifacts/smoke", body)
}

// LiveOnBar evaluates a live strategy on a closed candle.
func (c *Client) LiveOnBar(ctx context.Context, body any) (json.RawMessage, error) {
	return c.Post(ctx, "/internal/v1/live/on_bar", body)
}
