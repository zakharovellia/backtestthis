package live

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// streamer:watch is the subscription hash the streamer polls; fields are
// catalog symbols, values are unix seconds of the last renewal.
const watchKey = "streamer:watch"

// live:streams:{user} is the per-user quota sorted set: members are
// stream slot ids, scores are the entry expiry.
const quotaKeyPrefix = "live:streams:"

// Redis is the Redis surface the live module touches directly: the
// streamer watch hash and the per-user stream quota.
type Redis interface {
	// Ping reports whether Redis answers.
	Ping(ctx context.Context) error
	// Watch renews the watch marks of one stream's symbols.
	Watch(ctx context.Context, symbols map[string]int64) error
	// ClaimQuotaSlot prunes stale quota entries, answers false when the
	// user is already streaming max streams, and claims one slot.
	ClaimQuotaSlot(ctx context.Context, user string, now time.Time, ttl time.Duration, slot string, max int) (bool, error)
	// RefreshQuotaSlot renews one claimed slot's expiry.
	RefreshQuotaSlot(ctx context.Context, user string, now time.Time, ttl time.Duration, slot string) error
	// DropQuotaSlot removes one claimed slot.
	DropQuotaSlot(ctx context.Context, user, slot string) error
}

// RedisLive is the Redis implementation.
type RedisLive struct {
	rdb *redis.Client
}

// NewRedis wraps a Redis client as the live Redis surface.
func NewRedis(rdb *redis.Client) *RedisLive {
	return &RedisLive{rdb: rdb}
}

// Ping reports whether Redis answers.
func (r *RedisLive) Ping(ctx context.Context) error {
	return r.rdb.Ping(ctx).Err()
}

// Watch writes one watch mark per symbol.
func (r *RedisLive) Watch(ctx context.Context, symbols map[string]int64) error {
	fields := make(map[string]any, len(symbols))
	for symbol, at := range symbols {
		fields[symbol] = strconv.FormatInt(at, 10)
	}
	return r.rdb.HSet(ctx, watchKey, fields).Err()
}

// claimSlotScript prunes the stale entries, reads the remaining count, and
// claims one slot only while the user is under the limit. The three steps
// live in one script because as separate commands they interleave: two
// connections can both see room for one more slot and both claim it, so the
// user ends up above the quota.
var claimSlotScript = redis.NewScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[2]) then
	return 0
end
redis.call('ZADD', KEYS[1], ARGV[3], ARGV[4])
return 1
`)

// ClaimQuotaSlot prunes stale entries, answers the quota verdict, and
// claims the slot with an expiry score, all in one atomic script. The
// prunes keep working after a crashed stream: every claim sweeps what is
// older than now.
func (r *RedisLive) ClaimQuotaSlot(ctx context.Context, user string, now time.Time, ttl time.Duration, slot string, max int) (bool, error) {
	claimed, err := claimSlotScript.Run(ctx, r.rdb, []string{quotaKeyPrefix + user},
		now.Unix(), max, now.Add(ttl).Unix(), slot).Int()
	if err != nil {
		return false, err
	}
	return claimed == 1, nil
}

// RefreshQuotaSlot renews one claimed slot's expiry score.
func (r *RedisLive) RefreshQuotaSlot(ctx context.Context, user string, now time.Time, ttl time.Duration, slot string) error {
	return r.rdb.ZAdd(ctx, quotaKeyPrefix+user, redis.Z{
		Score:  float64(now.Add(ttl).Unix()),
		Member: slot,
	}).Err()
}

// DropQuotaSlot removes one claimed slot.
func (r *RedisLive) DropQuotaSlot(ctx context.Context, user, slot string) error {
	return r.rdb.ZRem(ctx, quotaKeyPrefix+user, slot).Err()
}

// NotifyControl pings live-runtime to immediately reload strategy state.
func (r *RedisLive) NotifyControl(ctx context.Context, runtimeID string) {
	if r == nil || r.rdb == nil {
		return
	}
	_ = r.rdb.Publish(ctx, liveControlChannel, runtimeID).Err()
}

// logRedisFailure degrades a mid-stream Redis hiccup to a log line: the
// streamer simply sees stale marks and the quota slot stays one TTL.
func logRedisFailure(op string, err error) {
	slog.Error("live stream redis failure", "op", op, "error", err)
}
