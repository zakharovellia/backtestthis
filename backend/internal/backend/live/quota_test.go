package live

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// TestClaimQuotaSlotEnforcesTheLimit proves fix 6 at the boundary: the script
// prunes what expired, then refuses the claim that would exceed the quota.
func TestClaimQuotaSlotEnforcesTheLimit(t *testing.T) {
	rdb := controlRedis(t)
	live := NewRedis(rdb)
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	ttl := 90 * time.Second

	for _, slot := range []string{"one", "two"} {
		claimed, err := live.ClaimQuotaSlot(ctx, "user", now, ttl, slot, 2)
		if err != nil || !claimed {
			t.Fatalf("claim %s: %v %v", slot, claimed, err)
		}
	}
	claimed, err := live.ClaimQuotaSlot(ctx, "user", now, ttl, "three", 2)
	if err != nil {
		t.Fatalf("third claim: %v", err)
	}
	if claimed {
		t.Fatal("a third stream claimed a slot under a quota of 2")
	}

	// An expired entry frees a slot for the next claim.
	claimed, err = live.ClaimQuotaSlot(ctx, "user", now.Add(ttl+time.Second), ttl, "three", 2)
	if err != nil || !claimed {
		t.Fatalf("claim after the entries expired: %v %v", claimed, err)
	}
	members, err := rdb.ZRange(ctx, quotaKeyPrefix+"user", 0, -1).Result()
	if err != nil {
		t.Fatalf("read quota: %v", err)
	}
	if len(members) != 1 || members[0] != "three" {
		t.Fatalf("quota members %v, want only the new slot after the old ones expired", members)
	}

	// Another user has a quota of their own.
	claimed, err = live.ClaimQuotaSlot(ctx, "other", now, ttl, "one", 1)
	if err != nil || !claimed {
		t.Fatalf("claim of another user: %v %v", claimed, err)
	}
}

// TestClaimQuotaSlotIsAtomic proves fix 6 where the bug was: concurrent claims
// used to read the same count and all pass the check. The script runs as one
// command, so a burst can never end above the quota.
func TestClaimQuotaSlotIsAtomic(t *testing.T) {
	rdb := controlRedis(t)
	live := NewRedis(rdb)
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	const quota, attempts = 3, 40

	var wg sync.WaitGroup
	results := make([]bool, attempts)
	errs := make([]error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = live.ClaimQuotaSlot(ctx, "burst", now, 90*time.Second, slotName(i), quota)
		}(i)
	}
	wg.Wait()

	granted := 0
	for i, ok := range results {
		if errs[i] != nil {
			t.Fatalf("claim %d: %v", i, errs[i])
		}
		if ok {
			granted++
		}
	}
	if granted != quota {
		t.Fatalf("granted %d slots, want exactly %d", granted, quota)
	}
	count, err := rdb.ZCard(ctx, quotaKeyPrefix+"burst").Result()
	if err != nil {
		t.Fatalf("read quota: %v", err)
	}
	if int(count) != quota {
		t.Fatalf("quota set holds %d entries, want %d", count, quota)
	}
}

// TestClaimQuotaSlotIsOneRoundTrip proves the claim no longer issues the
// unlocked ZREMRANGEBYSCORE / ZCARD / ZADD sequence: none of them reaches
// Redis any more, a single script does the whole thing. go-redis ships the
// script body once and then reuses its SHA, so a script may appear as both
// EVALSHA (answered NOSCRIPT) and EVAL on the very first call.
func TestClaimQuotaSlotIsOneRoundTrip(t *testing.T) {
	rdb := controlRedis(t)
	live := NewRedis(rdb)
	hook := &commandRecorder{}
	rdb.AddHook(hook)
	if _, err := live.ClaimQuotaSlot(context.Background(), "single",
		time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC), 90*time.Second, "slot", 2); err != nil {
		t.Fatalf("claim: %v", err)
	}
	scripts := 0
	for _, name := range hook.names() {
		switch name {
		case "zremrangebyscore", "zcard", "zadd":
			t.Fatalf("the claim still sends the unlocked %q command", name)
		case "eval", "evalsha":
			scripts++
		}
	}
	if scripts == 0 {
		t.Fatal("the claim never ran a script")
	}
}

// commandRecorder keeps the command names a Redis client sent.
type commandRecorder struct {
	mu        sync.Mutex
	namesSent []string
}

func (h *commandRecorder) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *commandRecorder) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.mu.Lock()
		h.namesSent = append(h.namesSent, cmd.Name())
		h.mu.Unlock()
		return next(ctx, cmd)
	}
}

func (h *commandRecorder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		h.mu.Lock()
		for _, cmd := range cmds {
			h.namesSent = append(h.namesSent, cmd.Name())
		}
		h.mu.Unlock()
		return next(ctx, cmds)
	}
}

func (h *commandRecorder) names() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, len(h.namesSent))
	copy(out, h.namesSent)
	return out
}

func slotName(i int) string {
	return "slot-" + strconv.Itoa(i)
}
