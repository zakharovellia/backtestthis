// Package indicatorclient talks to indicator-runtime over gRPC (h2c).
package indicatorclient

import (
	"context"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	indicatorsv1 "github.com/zakharovellia/backtestthis/backend/gen/indicators/v1"
)

// ErrNotConfigured says INDICATOR_RUNTIME_ADDR is empty.
var ErrNotConfigured = errors.New("INDICATOR_RUNTIME_ADDR не настроен")

const (
	defaultTimeout    = 30 * time.Second
	maxMessageSizeMIB = 64
)

// Client is a thin gRPC wrapper over IndicatorService.
type Client struct {
	conn *grpc.ClientConn
	rpc  indicatorsv1.IndicatorServiceClient
}

// New dials indicator-runtime over plaintext HTTP/2 (h2c).
// Dialing is lazy in google.golang.org/grpc NewClient, so backend startup
// never blocks if indicator-runtime is still booting.
func New(addr string) (*Client, error) {
	addr = strings.TrimSpace(addr)
	addr = strings.TrimPrefix(addr, "http://")
	addr = strings.TrimPrefix(addr, "grpc://")
	if addr == "" {
		return nil, nil
	}
	maxBytes := maxMessageSizeMIB * 1024 * 1024
	conn, err := grpc.NewClient(
		addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(maxBytes),
			grpc.MaxCallSendMsgSize(maxBytes),
		),
	)
	if err != nil {
		return nil, err
	}
	return &Client{
		conn: conn,
		rpc:  indicatorsv1.NewIndicatorServiceClient(conn),
	}, nil
}

// FromRPC wraps an existing IndicatorServiceClient (handy for tests).
func FromRPC(rpc indicatorsv1.IndicatorServiceClient) *Client {
	return &Client{rpc: rpc}
}

// Close releases the underlying gRPC connection.
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultTimeout)
}

func (c *Client) Health(ctx context.Context) (*indicatorsv1.HealthResponse, error) {
	if c == nil || c.rpc == nil {
		return nil, ErrNotConfigured
	}
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.Health(ctx, &indicatorsv1.HealthRequest{})
}

func (c *Client) ListBuiltin(ctx context.Context) ([]*indicatorsv1.IndicatorMeta, error) {
	if c == nil || c.rpc == nil {
		return nil, ErrNotConfigured
	}
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	resp, err := c.rpc.ListBuiltin(ctx, &indicatorsv1.ListBuiltinRequest{})
	if err != nil {
		return nil, err
	}
	return resp.GetIndicators(), nil
}

func (c *Client) Compute(ctx context.Context, req *indicatorsv1.ComputeRequest) (*indicatorsv1.ComputeResponse, error) {
	if c == nil || c.rpc == nil {
		return nil, ErrNotConfigured
	}
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.Compute(ctx, req)
}

func (c *Client) ValidateCustom(ctx context.Context, req *indicatorsv1.ValidateCustomRequest) (*indicatorsv1.ValidateCustomResponse, error) {
	if c == nil || c.rpc == nil {
		return nil, ErrNotConfigured
	}
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.ValidateCustom(ctx, req)
}
