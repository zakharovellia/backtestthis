package live

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestNotifyControlPublishesRuntimeID(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()
	sub := rdb.Subscribe(ctx, liveControlChannel)
	t.Cleanup(func() { _ = sub.Close() })
	if _, err := sub.Receive(ctx); err != nil {
		t.Fatal(err)
	}

	ctrl := NewControl(ControlConfig{Redis: rdb})
	id := uuid.New()
	ctrl.notifyControl(ctx, id)

	msg, err := sub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Payload != id.String() {
		t.Fatalf("got %q, want %q", msg.Payload, id.String())
	}
}

func TestRuntimeSignalEventJSONContract(t *testing.T) {
	raw := `{"runtime_id":"11111111-1111-1111-1111-111111111111","symbol":"SBER","bar_time":"2026-12-25T10:00:00Z","bar_close":305.5,"is_closed":false,"actions":[{"action":"buy","qty":10,"stop_loss":300,"take_profit":320,"reason":"tick_breakout"}]}`
	var ev RuntimeSignalEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Symbol != "SBER" || ev.BarClose != 305.5 || ev.IsClosed {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if len(ev.Actions) != 1 || ev.Actions[0].Action != "buy" || *ev.Actions[0].Qty != 10 {
		t.Fatalf("unexpected actions: %+v", ev.Actions)
	}
	if !ev.BarTime.Equal(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected bar_time: %v", ev.BarTime)
	}
}
