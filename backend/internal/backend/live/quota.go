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

// ClaimQuotaSlot prunes stale entries, answers the quota verdict, and
// claims the slot with an expiry score. The prunes keep working after a
// crashed stream: every claim sweeps what is older than now.
func (r *RedisLive) ClaimQuotaSlot(ctx context.Context, user string, now time.Time, ttl time.Duration, slot string, max int) (bool, error) {
	key := quotaKeyPrefix + user
	if err := r.rdb.ZRemRangeByScore(ctx, key, "-inf", strconv.FormatInt(now.Unix(), 10)).Err(); err != nil {
		return false, err
	}
	count, err := r.rdb.ZCard(ctx, key).Result()
	if err != nil {
		return false, err
	}
	if int(count) >= max {
		return false, nil
	}
	if err := r.rdb.ZAdd(ctx, key, redis.Z{
		Score:  float64(now.Add(ttl).Unix()),
		Member: slot,
	}).Err(); err != nil {
		return false, err
	}
	return true, nil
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

// logRedisFailure degrades a mid-stream Redis hiccup to a log line: the
// streamer simply sees stale marks and the quota slot stays one TTL.
func logRedisFailure(op string, err error) {
	slog.Error("live stream redis failure", "op", op, "error", err)
}
