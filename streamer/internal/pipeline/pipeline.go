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

	"github.com/zakharovellia/backtestthis/streamer/internal/model"
)

const (
	// Retention — сколько закрытых минут держится в окне live:bars.
	Retention = 24 * time.Hour
	// FormingTTL — сколько живёт формирующаяся минута без обновлений.
	FormingTTL = 2 * time.Minute
	// ClosedTTL — сколько живёт снапшот закрытой минуты.
	ClosedTTL = Retention
)

// Writer — запись минут инструмента; реализуется *Pipeline.
type Writer interface {
	Push(ctx context.Context, symbol string, tick model.Tick) error
	Append(ctx context.Context, symbol string, bar model.Bar) error
	LastBar(ctx context.Context, symbol string) (time.Time, bool, error)
}

// Pipeline — запись горячих минут в Redis.
type Pipeline struct {
	redis *redis.Client
	now   func() time.Time
}

// New собирает конвейер поверх клиента Redis.
func New(client *redis.Client) *Pipeline {
	return &Pipeline{redis: client, now: time.Now}
}

// Push публикует обновление свечи в live:open и, если свеча закрыта, одной
// транзакцией добавляет её в окно live:bars и подрезает окно до Retention.
func (p *Pipeline) Push(ctx context.Context, symbol string, tick model.Tick) error {
	snapshot, err := json.Marshal(model.OpenSnapshot{
		Bar:       tick.Bar,
		UpdatedAt: model.NewStamp(p.now()),
		Closed:    tick.Closed,
	})
	if err != nil {
		return fmt.Errorf("pipeline: снапшот %s: %w", symbol, err)
	}
	openKey := model.OpenKey(symbol)
	if !tick.Closed {
		if err := p.redis.Set(ctx, openKey, snapshot, FormingTTL).Err(); err != nil {
			return fmt.Errorf("pipeline: live:open %s: %w", symbol, err)
		}
		return nil
	}
	entry, err := p.entry(symbol, tick.Bar)
	if err != nil {
		return err
	}
	pipe := p.redis.TxPipeline()
	pipe.Set(ctx, openKey, snapshot, ClosedTTL)
	trimWindow(ctx, pipe, model.BarsKey(symbol), entry)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("pipeline: закрытая минута %s: %w", symbol, err)
	}
	return nil
}

// Append добавляет закрытую минутную свечу в окно live:bars и подрезает окно
// до Retention.
func (p *Pipeline) Append(ctx context.Context, symbol string, bar model.Bar) error {
	entry, err := p.entry(symbol, bar)
	if err != nil {
		return err
	}
	pipe := p.redis.TxPipeline()
	trimWindow(ctx, pipe, model.BarsKey(symbol), entry)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("pipeline: live:bars %s: %w", symbol, err)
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

// barEntry — параметры одной минуты в окне live:bars.
type barEntry struct {
	member   []byte
	score    float64
	scoreStr string
	cutoff   string
}

// entry готовит свечу к записи: сериализует её, считает score и границу
// подрезки окна.
func (p *Pipeline) entry(symbol string, bar model.Bar) (barEntry, error) {
	member, err := json.Marshal(bar)
	if err != nil {
		return barEntry{}, fmt.Errorf("pipeline: свеча %s: %w", symbol, err)
	}
	unix := bar.Datetime.Time().Unix()
	return barEntry{
		member:   member,
		score:    float64(unix),
		scoreStr: strconv.FormatInt(unix, 10),
		cutoff:   strconv.FormatInt(p.now().Add(-Retention).Unix(), 10),
	}, nil
}

// trimWindow заменяет минуту с тем же score и подрезает окно до Retention:
// старый и новый член с одинаковым score иначе остались бы оба.
func trimWindow(ctx context.Context, pipe redis.Pipeliner, key string, entry barEntry) {
	pipe.ZRemRangeByScore(ctx, key, entry.scoreStr, entry.scoreStr)
	pipe.ZAdd(ctx, key, redis.Z{Score: entry.score, Member: entry.member})
	pipe.ZRemRangeByScore(ctx, key, "-inf", entry.cutoff)
}
