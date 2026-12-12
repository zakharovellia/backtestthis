// Package watch читает подписки открытых в браузере графиков из streamer:watch:
// backend продлевает метку символа, стример держит подписку, пока метка свежая,
// и сам закрывает её после истечения TTL.
package watch

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Key — хэш «символ → unix продления» (как в backend: market.WatchKey).
const Key = "streamer:watch"

// Active возвращает символы, чья метка внимания моложе TTL. Протухшие и битые
// метки в результат не попадают; символы отсортированы для детерминированного
// порядка обхода. now передаётся явно, чтобы поведение на границе TTL было
// проверяемым.
func Active(ctx context.Context, client *redis.Client, ttl time.Duration, now time.Time) ([]string, error) {
	marks, err := client.HGetAll(ctx, Key).Result()
	if err != nil {
		return nil, fmt.Errorf("watch: чтение %s: %w", Key, err)
	}
	symbols := make([]string, 0, len(marks))
	for symbol, raw := range marks {
		seconds, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			continue // битая метка не должна ронять поток котировок
		}
		if now.Before(time.Unix(seconds, 0).Add(ttl)) {
			symbols = append(symbols, symbol)
		}
	}
	sort.Strings(symbols)
	return symbols, nil
}
