package watch

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestClient(t *testing.T) (*redis.Client, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return client, server
}

func mark(at time.Time) string {
	return strconv.FormatInt(at.Unix(), 10)
}

func TestActiveKeepsFreshAndDropsExpired(t *testing.T) {
	client, server := newTestClient(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	ttl := 5 * time.Minute

	// Свежая метка и метка ровно на границе TTL (ещё живая).
	server.HSet(Key, "SBER", mark(now.Add(-time.Minute)))
	server.HSet(Key, "LKOH", mark(now.Add(-ttl+time.Second)))
	// Метка ровно в TTL и старше: подписка закрыта.
	server.HSet(Key, "GAZP", mark(now.Add(-ttl)))
	server.HSet(Key, "ROSN", mark(now.Add(-ttl-time.Second)))
	// Битая метка: пропускается.
	server.HSet(Key, "BAD", "not-a-number")

	symbols, err := Active(ctx, client, ttl, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(symbols) != 2 || symbols[0] != "LKOH" || symbols[1] != "SBER" {
		t.Fatalf("символы: %v", symbols)
	}
}

func TestActiveEmptyHash(t *testing.T) {
	client, _ := newTestClient(t)
	symbols, err := Active(context.Background(), client, time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(symbols) != 0 {
		t.Fatalf("символы: %v", symbols)
	}
}

func TestActiveReturnsSortedSymbols(t *testing.T) {
	client, server := newTestClient(t)
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	fresh := mark(now)
	for _, symbol := range []string{"VTBR", "AFLT", "SBER", "GAZP"} {
		server.HSet(Key, symbol, fresh)
	}
	symbols, err := Active(context.Background(), client, time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"AFLT", "GAZP", "SBER", "VTBR"}
	for i := range want {
		if symbols[i] != want[i] {
			t.Fatalf("порядок: %v", symbols)
		}
	}
}
