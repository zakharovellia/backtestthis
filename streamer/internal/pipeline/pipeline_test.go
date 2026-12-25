package pipeline

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/backtestthis/streamer/internal/model"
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

func TestPushPublishesTickChannel(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	ctx := context.Background()
	sub := client.Subscribe(ctx, model.TickChannel("SBER"))
	t.Cleanup(func() { _ = sub.Close() })
	if _, err := sub.Receive(ctx); err != nil {
		t.Fatal(err)
	}

	p := New(client)
	now := time.Date(2026, 12, 3, 10, 20, 0, 0, time.UTC)
	p.now = func() time.Time { return now }
	start := now.Add(-time.Minute)

	if err := p.Push(ctx, "SBER", model.Tick{Bar: bar(start), Closed: false}); err != nil {
		t.Fatal(err)
	}
	msg, err := sub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var snap model.OpenSnapshot
	if err := json.Unmarshal([]byte(msg.Payload), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Closed || snap.Bar.Close != 11 {
		t.Fatalf("ожидали открытый тик, получили %+v", snap)
	}

	if err := p.Push(ctx, "SBER", model.Tick{Bar: bar(start), Closed: true}); err != nil {
		t.Fatal(err)
	}
	msg, err = sub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(msg.Payload), &snap); err != nil {
		t.Fatal(err)
	}
	if !snap.Closed {
		t.Fatalf("ожидали закрытый тик, получили %+v", snap)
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

func TestSameMinuteReplacesWindowMember(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 20, 0, 0, time.UTC)
	start := now.Add(-3 * time.Minute)
	first := bar(start)
	revised := bar(start)
	revised.Close = 99
	revised.Volume = 42

	cases := []struct {
		name  string
		write func(ctx context.Context, p *Pipeline, bar model.Bar) error
	}{
		{"Append", func(ctx context.Context, p *Pipeline, bar model.Bar) error {
			return p.Append(ctx, "SBER", bar)
		}},
		{"Push", func(ctx context.Context, p *Pipeline, bar model.Bar) error {
			return p.Push(ctx, "SBER", model.Tick{Bar: bar, Closed: true})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline, server := newTestPipelineAt(t, now)
			ctx := context.Background()
			if err := tc.write(ctx, pipeline, first); err != nil {
				t.Fatal(err)
			}
			if err := tc.write(ctx, pipeline, revised); err != nil {
				t.Fatal(err)
			}

			members, err := server.ZMembers(model.BarsKey("SBER"))
			if err != nil {
				t.Fatal(err)
			}
			if len(members) != 1 {
				t.Fatalf("членов окна: %d, ожидался 1", len(members))
			}
			var stored model.Bar
			if err := json.Unmarshal([]byte(members[0]), &stored); err != nil {
				t.Fatal(err)
			}
			if stored.Close != 99 || stored.Volume != 42 {
				t.Fatalf("в окне осталась старая свеча: %+v", stored)
			}
		})
	}
}

func TestFormingOpenExpires(t *testing.T) {
	pipeline, server := newTestPipeline(t)
	ctx := context.Background()
	start := time.Date(2026, 12, 3, 10, 17, 0, 0, time.UTC)

	if err := pipeline.Push(ctx, "SBER", model.Tick{Bar: bar(start)}); err != nil {
		t.Fatal(err)
	}
	if !server.Exists(model.OpenKey("SBER")) {
		t.Fatal("формирующийся снапшот не записан")
	}

	server.FastForward(FormingTTL + time.Second)
	if server.Exists(model.OpenKey("SBER")) {
		t.Fatal("формирующийся снапшот не протух за FormingTTL")
	}
}

func TestClosedOpenSurvivesFormingTTL(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 20, 0, 0, time.UTC)
	pipeline, server := newTestPipelineAt(t, now)
	ctx := context.Background()

	if err := pipeline.Push(ctx, "SBER", model.Tick{Bar: bar(now.Add(-time.Minute)), Closed: true}); err != nil {
		t.Fatal(err)
	}
	if !server.Exists(model.OpenKey("SBER")) {
		t.Fatal("закрытый снапшот не записан")
	}
	if members, err := server.ZMembers(model.BarsKey("SBER")); err != nil {
		t.Fatal(err)
	} else if len(members) != 1 {
		t.Fatalf("членов окна: %d, ожидался 1", len(members))
	}

	server.FastForward(FormingTTL + time.Second)
	if !server.Exists(model.OpenKey("SBER")) {
		t.Fatal("закрытый снапшот протух за FormingTTL")
	}
	server.FastForward(ClosedTTL)
	if server.Exists(model.OpenKey("SBER")) {
		t.Fatal("закрытый снапшот не протух за ClosedTTL")
	}
}

func TestBackfillBatchesAndPreservesLiveMinutes(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 20, 0, 0, time.UTC)
	pipeline, server := newTestPipelineAt(t, now)
	ctx := context.Background()

	liveMinute := now.Add(-time.Minute)
	liveBar := bar(liveMinute)
	liveBar.Close = 777
	if err := pipeline.Append(ctx, "SBER", liveBar); err != nil {
		t.Fatal(err)
	}

	staleCopy := bar(liveMinute)
	staleCopy.Close = 111
	added, err := pipeline.Backfill(ctx, "SBER", []model.Bar{
		bar(now.Add(-Retention)),
		bar(now.Add(-3 * time.Minute)),
		bar(now.Add(-2 * time.Minute)),
		staleCopy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if added != 2 {
		t.Fatalf("добавлено минут: %d, ожидалось 2", added)
	}
	members, err := server.ZMembers(model.BarsKey("SBER"))
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 3 {
		t.Fatalf("членов окна: %d, ожидалось 3", len(members))
	}
	var newest model.Bar
	if err := json.Unmarshal([]byte(members[2]), &newest); err != nil {
		t.Fatal(err)
	}
	if newest.Close != 777 {
		t.Fatalf("догон затёр живую закрытую минуту: %+v", newest)
	}
}
