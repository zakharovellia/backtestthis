package providers

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// lastCheckKeyPrefix is the Redis key the provider_code probe writes and
// FetchProviderSettings reads.
const lastCheckKeyPrefix = "provider:last_check:"

// lastCheckTTL keeps one check result for a day.
const lastCheckTTL = 24 * time.Hour

// LastCheckStore reads and writes the provider:last_check records.
type LastCheckStore interface {
	Get(ctx context.Context, providerCode string) (CheckRecord, bool, error)
	Save(ctx context.Context, providerCode string, record CheckRecord) error
}

// RedisLastCheck is the LastCheckStore over the shared Redis.
type RedisLastCheck struct {
	rdb *redis.Client
}

// NewLastCheck wraps a Redis client as a LastCheckStore.
func NewLastCheck(rdb *redis.Client) *RedisLastCheck {
	return &RedisLastCheck{rdb: rdb}
}

// Get reads one check record. A missing key reports false; a Redis
// failure is an error the caller degrades on.
func (l *RedisLastCheck) Get(ctx context.Context, providerCode string) (CheckRecord, bool, error) {
	raw, err := l.rdb.Get(ctx, lastCheckKeyPrefix+providerCode).Bytes()
	if err == redis.Nil {
		return CheckRecord{}, false, nil
	}
	if err != nil {
		return CheckRecord{}, false, err
	}
	var record CheckRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		slog.Warn("providers: unusable last_check record", "provider", providerCode)
		return CheckRecord{}, false, nil
	}
	return record, true, nil
}

// Save writes one check record with the TTL.
func (l *RedisLastCheck) Save(ctx context.Context, providerCode string, record CheckRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return l.rdb.Set(ctx, lastCheckKeyPrefix+providerCode, raw, lastCheckTTL).Err()
}
