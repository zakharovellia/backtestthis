// Package redisx builds the Redis client.
package redisx

import (
	"fmt"

	"github.com/redis/go-redis/v9"
)

// New parses url into a Redis client.
func New(url string) (*redis.Client, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse REDIS_URL: %w", err)
	}
	return redis.NewClient(opts), nil
}
