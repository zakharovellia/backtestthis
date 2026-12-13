package pipeline

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/trading_helper/streamer/internal/model"
)

func newTestPipeline(t *testing.T) (*Pipeline, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return New(client), server
}

// newTestPipelineAt фиксирует часы конвейера: окно live:bars подрезается по
// now, поэтому тесты с абсолютными датами ломались после того, как фикстура
// становилась старше суток.
func newTestPipelineAt(t *testing.T, now time.Time) (*Pipeline, *miniredis.Miniredis) {
	t.Helper()
	pipeline, server := newTestPipeline(t)
	pipeline.now = func() time.Time { return now }
	return pipeline, server
}

func bar(start time.Time) model.Bar {
	return model.Bar{Datetime: model.NewStamp(start), Open: 10, High: 12, Low: 9, Close: 11, Volume: 10}
}

func TestPushOpenSnapshot(t *testing.T) {
	pipeline, server := newTestPipeline(t)
	ctx := context.Background()
	start := time.Date(2026, 12, 3, 10, 17, 0, 0, time.UTC)

	if err := pipeline.Push(ctx, "SBER", model.Tick{Bar: bar(start)}); err != nil {
		t.Fatal(err)
	}
	raw, err := server.Get(model.OpenKey("SBER"))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot model.OpenSnapshot
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Closed || snapshot.Bar.Close != 11 || !snapshot.Bar.Datetime.Time().Equal(start) {
		t.Fatalf("снапшот: %+v", snapshot)
	}
	if server.Exists(model.BarsKey("SBER")) {
		t.Fatal("формирующаяся минута попала в live:bars")
	}
}

func TestPushClosedBarAppendsWindow(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 20, 0, 0, time.UTC)
	pipeline, server := newTestPipelineAt(t, now)
	ctx := context.Background()
	start := now.Add(-3 * time.Minute)
	tick := model.Tick{Bar: bar(start), Closed: true}

	if err := pipeline.Push(ctx, "SBER", tick); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.Push(ctx, "SBER", tick); err != nil { // повтор идемпотентен
		t.Fatal(err)
	}
	members, err := server.ZMembers(model.BarsKey("SBER"))
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 1 {
		t.Fatalf("членов окна: %d", len(members))
	}
	var stored model.Bar
	if err := json.Unmarshal([]byte(members[0]), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Volume != 10 || !stored.Datetime.Time().Equal(start) {
		t.Fatalf("свеча окна: %+v", stored)
	}
	raw, err := server.Get(model.OpenKey("SBER"))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot model.OpenSnapshot
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		t.Fatal(err)
	}
	if !snapshot.Closed {
		t.Fatalf("снапшот закрытой минуты: %+v", snapshot)
	}
}

func TestPushTrimsWindow(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 20, 0, 0, time.UTC)
	pipeline, server := newTestPipelineAt(t, now)
	ctx := context.Background()

	old := bar(now.Add(-Retention - time.Hour))
	if err := pipeline.Push(ctx, "SBER", model.Tick{Bar: old, Closed: true}); err != nil {
		t.Fatal(err)
	}
	if server.Exists(model.BarsKey("SBER")) {
		t.Fatal("протухшая минута осталась в окне")
	}
}

func TestLastBar(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 20, 0, 0, time.UTC)
	pipeline, _ := newTestPipelineAt(t, now)
	ctx := context.Background()

	if _, ok, err := pipeline.LastBar(ctx, "SBER"); err != nil || ok {
		t.Fatalf("пустое окно: %v, %v", ok, err)
	}

	start := now.Add(-10 * time.Minute)
	for _, bar := range []model.Bar{bar(start), bar(start.Add(5 * time.Minute))} {
		if err := pipeline.Append(ctx, "SBER", bar); err != nil {
			t.Fatal(err)
		}
	}
	last, ok, err := pipeline.LastBar(ctx, "SBER")
	if err != nil || !ok {
		t.Fatalf("последняя минута: %v, %v", ok, err)
	}
	if !last.Equal(start.Add(5 * time.Minute)) {
		t.Fatalf("последняя минута: %s", last)
	}
}
