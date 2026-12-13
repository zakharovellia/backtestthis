package scheduler

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

// WakeStream is the Redis stream the backend publishes a wake-up signal to
// and every executor reads from. A stream rather than pub/sub: a signal
// published while the executor restarts is still there when it reconnects,
// so a manual trigger is never lost to downtime.
const WakeStream = "backtestthis:maintenance:wake"

// wakeStreamMaxLen bounds the stream. Signals are hints, not an audit log:
// a handful of them is more than any executor needs.
const wakeStreamMaxLen = 64

// WakeField is the stream field carrying the reason a signal was published.
// Executors log it and otherwise ignore it: the run rows decide what to do,
// so re-acting on the same signal is harmless.
const WakeField = "reason"

// Notifier publishes a wake-up signal to the executor.
type Notifier interface {
	Wake(ctx context.Context, reason string) error
}

// Subscriber blocks waiting for wake-up signals.
type Subscriber interface {
	// Wait blocks until a signal arrives or timeout passes, and reports
	// whether at least one signal was seen. A timeout is not an error: it is
	// the periodic fallback that catches a signal that was never published.
	Wait(ctx context.Context, timeout time.Duration) (bool, error)
}

// RedisNotifier publishes wake-up signals to the Redis stream.
type RedisNotifier struct {
	rdb *redis.Client
}

// NewRedisNotifier wraps a Redis client as a Notifier.
func NewRedisNotifier(rdb *redis.Client) *RedisNotifier {
	return &RedisNotifier{rdb: rdb}
}

// Wake appends one signal to the stream and caps the stream length.
func (n *RedisNotifier) Wake(ctx context.Context, reason string) error {
	return n.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: WakeStream,
		MaxLen: wakeStreamMaxLen,
		Approx: true,
		Values: map[string]any{WakeField: reason},
	}).Err()
}

// RedisSubscriber reads wake-up signals from the Redis stream, tracking the
// last id it saw and reading forward from there. The first read starts at
// the oldest retained entry: the stream is capped, replaying a whole backlog
// costs one due-work query, and starting anywhere later would race a signal
// published between startup and the first read.
type RedisSubscriber struct {
	rdb  *redis.Client
	last string
}

// NewRedisSubscriber wraps a Redis client as a Subscriber.
func NewRedisSubscriber(rdb *redis.Client) *RedisSubscriber {
	return &RedisSubscriber{rdb: rdb, last: "0"}
}

// wakeBlockSlice bounds one blocking XREAD. The client's blocking read does
// not watch the context, so a single long block would keep shutdown waiting
// for the whole timeout; slicing it makes cancellation land within a slice.
// A signal returns a slice at once, so the slice has no latency cost.
const wakeBlockSlice = 500 * time.Millisecond

// Wait blocks for up to timeout on the stream and reports whether a signal
// arrived. It answers on the first non-empty batch, on the timeout, or as
// soon as ctx ends. A Redis error is returned: the caller treats it as a
// failed wait and falls back to its reconciliation tick.
func (s *RedisSubscriber) Wait(ctx context.Context, timeout time.Duration) (bool, error) {
	if timeout <= 0 {
		timeout = time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return false, nil
		}
		block := wakeBlockSlice
		if remaining := time.Until(deadline); remaining < block {
			block = remaining
		}
		if block <= 0 {
			return false, nil
		}
		streams, err := s.rdb.XRead(ctx, &redis.XReadArgs{
			Streams: []string{WakeStream, s.last},
			Block:   block,
			Count:   8,
		}).Result()
		if err != nil && err != redis.Nil && ctx.Err() != nil {
			// A cancelled context surfaces as a client error; the caller's
			// shutdown is the real answer, not a Redis failure.
			return false, nil
		}
		if err == redis.Nil {
			continue
		}
		if err != nil {
			return false, err
		}
		seen := false
		for _, stream := range streams {
			for _, message := range stream.Messages {
				s.last = message.ID
				seen = true
			}
		}
		if seen {
			return true, nil
		}
	}
}
