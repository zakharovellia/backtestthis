package scheduler_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

// testRedis connects to TEST_REDIS_URL, skipping when it is unset. The stream
// name is part of the contract, so tests cannot use one each: it is cleared
// before the test runs.
func testRedis(t *testing.T) *redis.Client {
	t.Helper()
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL is not set")
	}
	options, err := redis.ParseURL(url)
	if err != nil {
		t.Skipf("cannot parse TEST_REDIS_URL: %v", err)
	}
	rdb := redis.NewClient(options)
	t.Cleanup(func() { rdb.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Skipf("cannot reach TEST_REDIS_URL: %v", err)
	}
	if err := rdb.Del(ctx, scheduler.WakeStream).Err(); err != nil {
		t.Fatalf("reset wake stream: %v", err)
	}
	return rdb
}

func TestRedisWakeDeliversASignalPromptly(t *testing.T) {
	rdb := testRedis(t)
	notifier := scheduler.NewRedisNotifier(rdb)
	subscriber := scheduler.NewRedisSubscriber(rdb)

	ctx := t.Context()
	// Nothing published: the wait must answer on its timeout, not hang and not
	// error. A poll timeout is the fallback path, never a failure.
	start := time.Now()
	woke, err := subscriber.Wait(ctx, 150*time.Millisecond)
	if err != nil {
		t.Fatalf("empty wait: %v", err)
	}
	if woke {
		t.Fatal("the subscriber woke on an empty stream")
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Errorf("wait returned after %v, want it to block for the timeout", elapsed)
	}

	// A signal published from another goroutine must wake the blocked reader
	// long before the timeout.
	delivered := make(chan error, 1)
	go func() {
		time.Sleep(50 * time.Millisecond)
		delivered <- notifier.Wake(context.Background(), "run_triggered:"+scheduler.QuoteFinam)
	}()
	start = time.Now()
	woke, err = subscriber.Wait(ctx, 10*time.Second)
	if err != nil {
		t.Fatalf("signal wait: %v", err)
	}
	if !woke {
		t.Fatal("the subscriber did not wake on the published signal")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("woke after %v, want promptly", elapsed)
	}
	if err := <-delivered; err != nil {
		t.Fatalf("publish: %v", err)
	}
}

func TestRedisWakeIsNotConsumedTwice(t *testing.T) {
	rdb := testRedis(t)
	notifier := scheduler.NewRedisNotifier(rdb)
	subscriber := scheduler.NewRedisSubscriber(rdb)
	ctx := t.Context()

	if err := notifier.Wake(ctx, "job_created:"+scheduler.QuoteBybit); err != nil {
		t.Fatal(err)
	}
	if woke, err := subscriber.Wait(ctx, time.Second); err != nil || !woke {
		t.Fatalf("first wait woke=%v err=%v", woke, err)
	}
	// The stream cursor moved past the signal: the same entry is not delivered
	// again, so a restart-looping executor does not replay an old wake-up.
	if woke, err := subscriber.Wait(ctx, 100*time.Millisecond); err != nil || woke {
		t.Fatalf("second wait woke=%v err=%v, want no redelivery", woke, err)
	}

	// A new signal is delivered to the same subscriber.
	if err := notifier.Wake(ctx, "run_triggered:"+scheduler.QuoteHyperliquid); err != nil {
		t.Fatal(err)
	}
	if woke, err := subscriber.Wait(ctx, time.Second); err != nil || !woke {
		t.Fatalf("third wait woke=%v err=%v", woke, err)
	}
}

func TestRedisWakeStreamIsBounded(t *testing.T) {
	rdb := testRedis(t)
	notifier := scheduler.NewRedisNotifier(rdb)
	ctx := t.Context()
	// Duplicate signals are harmless, but the stream must not grow without
	// bound when the executor is down for a long time.
	for i := 0; i < 300; i++ {
		if err := notifier.Wake(ctx, "duplicate"); err != nil {
			t.Fatal(err)
		}
	}
	length, err := rdb.XLen(ctx, scheduler.WakeStream).Result()
	if err != nil {
		t.Fatal(err)
	}
	if length > 200 {
		t.Errorf("stream length %d, want it capped", length)
	}
}

func TestRedisWakeSurvivesAPublisherWithoutSubscribers(t *testing.T) {
	rdb := testRedis(t)
	// A trigger published while the maintenance container is restarting must
	// still be there when it comes back: that is why the signal is a stream.
	if err := scheduler.NewRedisNotifier(rdb).Wake(t.Context(), "run_triggered:"+scheduler.QuoteFinam); err != nil {
		t.Fatal(err)
	}
	subscriber := scheduler.NewRedisSubscriber(rdb)
	if woke, err := subscriber.Wait(t.Context(), time.Second); err != nil || !woke {
		t.Fatalf("late subscriber woke=%v err=%v, want the stored signal", woke, err)
	}
}
