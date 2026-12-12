package market

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Hot reads the streamer's live layer and the backend's Redis caches.
// Every failure degrades to absence: callers never see an error that
// fails a history read, the read just misses the hot layer.
type Hot interface {
	OpenSnapshot(ctx context.Context, symbol string) (OpenSnapshot, bool, error)
	LastHotBar(ctx context.Context, symbol string) (Bar, bool, error)
	HotBars(ctx context.Context, symbol string, from, to time.Time) ([]Bar, error)
	Turnover(ctx context.Context) (map[string]float64, error)
	CachedHours(ctx context.Context, exchange, date string) (TradingHours, bool, error)
	SaveHours(ctx context.Context, exchange, date string, hours TradingHours, ttl time.Duration)
}

// Redis key shapes of the hot layer. live:open:{symbol} and
// live:bars:{symbol}:1min belong to the streamer, market:* to the
// backend.
const (
	openKeyPrefix   = "live:open:"
	barsKeyPrefix   = "live:bars:"
	barsKeySuffix   = ":1min"
	turnoverKey     = "market:turnover_7d"
	hoursKeyPrefix  = "market:hours:"
	hoursKeyFormat  = hoursKeyPrefix + "%s:%s"
	hoursCacheGrace = 5 * time.Minute
)

// RedisHot is the Hot implementation over the shared Redis.
type RedisHot struct {
	rdb *redis.Client
}

// NewHot wraps a Redis client as a Hot store.
func NewHot(rdb *redis.Client) *RedisHot {
	return &RedisHot{rdb: rdb}
}

// snapshotJSON mirrors the streamer's live:open value exactly: seconds
// precision UTC timestamps and the closed flag of the streamed minute.
type snapshotJSON struct {
	Bar       Bar       `json:"bar"`
	UpdatedAt time.Time `json:"updated_at"`
	Closed    bool      `json:"closed"`
}

// OpenSnapshot reads the streamed minute of a symbol.
func (h *RedisHot) OpenSnapshot(ctx context.Context, symbol string) (OpenSnapshot, bool, error) {
	payload, err := h.rdb.Get(ctx, openKeyPrefix+symbol).Result()
	if isMiss(err) {
		return OpenSnapshot{}, false, nil
	}
	if err != nil {
		h.degraded(ctx, "read live:open", err)
		return OpenSnapshot{}, false, err
	}
	var snapshot snapshotJSON
	if err := json.Unmarshal([]byte(payload), &snapshot); err != nil {
		h.degraded(ctx, "parse live:open", err)
		return OpenSnapshot{}, false, err
	}
	return OpenSnapshot{Bar: snapshot.Bar, UpdatedAt: snapshot.UpdatedAt, Closed: snapshot.Closed}, true, nil
}

// LastHotBar reads the newest member of live:bars for a symbol.
func (h *RedisHot) LastHotBar(ctx context.Context, symbol string) (Bar, bool, error) {
	return h.lastBar(ctx, barsKeyPrefix+symbol+barsKeySuffix)
}

func (h *RedisHot) lastBar(ctx context.Context, key string) (Bar, bool, error) {
	members, err := h.rdb.ZRevRangeWithScores(ctx, key, 0, 0).Result()
	if err != nil {
		h.degraded(ctx, "read live:bars tail", err)
		return Bar{}, false, err
	}
	if len(members) == 0 {
		return Bar{}, false, nil
	}
	bar, err := parseBarMember(members[0].Member)
	if err != nil {
		h.degraded(ctx, "parse live:bars member", err)
		return Bar{}, false, err
	}
	return bar, true, nil
}

// HotBars reads the closed minute bars of a symbol between the inclusive
// unix-second scores.
func (h *RedisHot) HotBars(ctx context.Context, symbol string, from, to time.Time) ([]Bar, error) {
	members, err := h.rdb.ZRangeByScore(ctx, barsKeyPrefix+symbol+barsKeySuffix, &redis.ZRangeBy{
		Min: strconv.FormatInt(from.Unix(), 10),
		Max: strconv.FormatInt(to.Unix(), 10),
	}).Result()
	if err != nil {
		h.degraded(ctx, "read live:bars", err)
		return nil, err
	}
	bars := []Bar{}
	for _, member := range members {
		bar, err := parseBarMember(member)
		if err != nil {
			h.degraded(ctx, "parse live:bars member", err)
			continue
		}
		bars = append(bars, bar)
	}
	return bars, nil
}

func parseBarMember(member any) (Bar, error) {
	payload, ok := member.(string)
	if !ok {
		return Bar{}, fmt.Errorf("member is %T, not a string", member)
	}
	var bar Bar
	if err := json.Unmarshal([]byte(payload), &bar); err != nil {
		return Bar{}, err
	}
	return bar, nil
}

// Turnover reads the 7-day turnover snapshot the backend maintains: a
// hash of "exchange:symbol" fields with numeric values.
func (h *RedisHot) Turnover(ctx context.Context) (map[string]float64, error) {
	fields, err := h.rdb.HGetAll(ctx, turnoverKey).Result()
	if err != nil {
		h.degraded(ctx, "read turnover snapshot", err)
		return nil, err
	}
	turnover := map[string]float64{}
	for field, raw := range fields {
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			h.degraded(ctx, "parse turnover value", err)
			continue
		}
		turnover[field] = value
	}
	return turnover, nil
}

// CachedHours reads the trading-hours cache of one exchange and date.
func (h *RedisHot) CachedHours(ctx context.Context, exchange, date string) (TradingHours, bool, error) {
	payload, err := h.rdb.Get(ctx, fmt.Sprintf(hoursKeyFormat, exchange, date)).Result()
	if isMiss(err) {
		return TradingHours{}, false, nil
	}
	if err != nil {
		h.degraded(ctx, "read hours cache", err)
		return TradingHours{}, false, err
	}
	var hours TradingHours
	if err := json.Unmarshal([]byte(payload), &hours); err != nil {
		h.degraded(ctx, "parse hours cache", err)
		return TradingHours{}, false, err
	}
	return hours, true, nil
}

// SaveHours caches trading hours until the end of the exchange's date
// plus a grace period.
func (h *RedisHot) SaveHours(ctx context.Context, exchange, date string, hours TradingHours, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	payload, err := json.Marshal(hours)
	if err != nil {
		h.degraded(ctx, "encode hours cache", err)
		return
	}
	if err := h.rdb.Set(ctx, fmt.Sprintf(hoursKeyFormat, exchange, date), payload, ttl).Err(); err != nil {
		h.degraded(ctx, "write hours cache", err)
	}
}

func isMiss(err error) bool {
	return err == redis.Nil
}

func (h *RedisHot) degraded(ctx context.Context, op string, err error) {
	slog.ErrorContext(ctx, "market hot layer degraded", "op", op, "error", err)
}
