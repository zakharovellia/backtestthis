package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// StateStore keeps short-lived OAuth state values.
type StateStore interface {
	Put(ctx context.Context, key string, value []byte, ttl time.Duration) error
	TakeDel(ctx context.Context, key string) ([]byte, error)
}

// StateKey is the Redis key holding one OAuth state value.
func StateKey(state string) string {
	return "auth:state:" + state
}

// statePayload is the JSON stored under a state key.
type statePayload struct {
	Provider string `json:"provider"`
	Redirect string `json:"redirect"`
}

// RedisStateStore keeps OAuth state in Redis.
type RedisStateStore struct {
	rdb *redis.Client
}

// NewRedisStateStore wraps a Redis client as a StateStore.
func NewRedisStateStore(rdb *redis.Client) *RedisStateStore {
	return &RedisStateStore{rdb: rdb}
}

func (s *RedisStateStore) Put(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return s.rdb.Set(ctx, key, value, ttl).Err()
}

// TakeDel reads and deletes the key in one step; an absent key is
// ErrNotFound, every other error passes through.
func (s *RedisStateStore) TakeDel(ctx context.Context, key string) ([]byte, error) {
	value, err := s.rdb.GetDel(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("redis GETDEL %s: %w", key, err)
	}
	return value, nil
}
