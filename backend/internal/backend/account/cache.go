package account

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Cache keeps the last metrics of one account in front of the provider.
type Cache interface {
	Get(ctx context.Context, accountID uuid.UUID) (Metrics, bool, error)
	Set(ctx context.Context, accountID uuid.UUID, m Metrics) error
}

// cacheKeyPrefix is the Redis key prefix of one account's cached metrics.
const cacheKeyPrefix = "account:summary:"

// RedisCache is the Cache over the shared Redis.
type RedisCache struct {
	rdb *redis.Client
	ttl time.Duration
}

// NewRedisCache wraps a Redis client as a Cache with the given TTL.
func NewRedisCache(rdb *redis.Client, ttl time.Duration) *RedisCache {
	return &RedisCache{rdb: rdb, ttl: ttl}
}

// Get reads one cached metrics record. A missing key reports false; a
// corrupt record warns and reports false; a Redis failure is an error
// the caller degrades on.
func (c *RedisCache) Get(ctx context.Context, accountID uuid.UUID) (Metrics, bool, error) {
	raw, err := c.rdb.Get(ctx, cacheKeyPrefix+accountID.String()).Bytes()
	if err == redis.Nil {
		return Metrics{}, false, nil
	}
	if err != nil {
		return Metrics{}, false, err
	}
	var m Metrics
	if err := json.Unmarshal(raw, &m); err != nil {
		slog.Warn("account: unusable cached metrics", "account_id", accountID)
		return Metrics{}, false, nil
	}
	return m, true, nil
}

// Set writes one metrics record with the configured TTL.
func (c *RedisCache) Set(ctx context.Context, accountID uuid.UUID, m Metrics) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, cacheKeyPrefix+accountID.String(), raw, c.ttl).Err()
}
