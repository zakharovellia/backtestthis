// Package pipeline пишет горячие минуты провайдеров в Redis: формирующуюся в
// live:open:{symbol} и закрытые в окно live:bars:{symbol}:1min.
package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/trading_helper/streamer/internal/model"
)

// Retention — сколько закрытых минут держится в окне live:bars.
const Retention = 24 * time.Hour

// Pipeline — запись горячих минут в Redis.
type Pipeline struct {
	redis *redis.Client
	now   func() time.Time
}

// New собирает конвейер поверх клиента Redis.
func New(client *redis.Client) *Pipeline {
	return &Pipeline{redis: client, now: time.Now}
}

// Push публикует обновление свечи в live:open и, если свеча закрыта, добавляет
// её в окно live:bars и подрезает окно до Retention.
func (p *Pipeline) Push(ctx context.Context, symbol string, tick model.Tick) error {
	snapshot := model.OpenSnapshot{
		Bar:       tick.Bar,
		UpdatedAt: model.NewStamp(p.now()),
		Closed:    tick.Closed,
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return fmt.Errorf("pipeline: снапшот %s: %w", symbol, err)
	}
	if err := p.redis.Set(ctx, model.OpenKey(symbol), raw, 0).Err(); err != nil {
		return fmt.Errorf("pipeline: live:open %s: %w", symbol, err)
	}
	if !tick.Closed {
		return nil
	}
	return p.Append(ctx, symbol, tick.Bar)
}

// Append добавляет закрытую минутную свечу в окно live:bars и подрезает окно
// до Retention.
func (p *Pipeline) Append(ctx context.Context, symbol string, bar model.Bar) error {
	member, err := json.Marshal(bar)
	if err != nil {
		return fmt.Errorf("pipeline: свеча %s: %w", symbol, err)
	}
	key := model.BarsKey(symbol)
	score := float64(bar.Datetime.Time().Unix())
	if err := p.redis.ZAdd(ctx, key, redis.Z{Score: score, Member: member}).Err(); err != nil {
		return fmt.Errorf("pipeline: live:bars %s: %w", symbol, err)
	}
	cutoff := strconv.FormatInt(p.now().Add(-Retention).Unix(), 10)
	if err := p.redis.ZRemRangeByScore(ctx, key, "-inf", cutoff).Err(); err != nil {
		return fmt.Errorf("pipeline: подрезка live:bars %s: %w", symbol, err)
	}
	return nil
}

// LastBar — время последней свечи в окне live:bars.
func (p *Pipeline) LastBar(ctx context.Context, symbol string) (time.Time, bool, error) {
	members, err := p.redis.ZRevRangeWithScores(ctx, model.BarsKey(symbol), 0, 0).Result()
	if err != nil {
		return time.Time{}, false, fmt.Errorf("pipeline: последняя минута %s: %w", symbol, err)
	}
	if len(members) == 0 {
		return time.Time{}, false, nil
	}
	return time.Unix(int64(members[0].Score), 0).UTC(), true, nil
}
