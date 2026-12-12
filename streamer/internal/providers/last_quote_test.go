package providers

import (
	"context"
	"testing"
	"time"
)

func TestLastQuoteMinute(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	last, ok, err := LastQuoteMinute(ctx, env.pool, "SBER")
	if err != nil || !ok {
		t.Fatalf("последняя минута: %v, %v", ok, err)
	}
	if !last.Equal(time.Date(2026, 12, 3, 9, 59, 0, 0, time.UTC)) {
		t.Fatalf("последняя минута: %s", last)
	}

	if _, ok, err := LastQuoteMinute(ctx, env.pool, "UNKNOWN"); err != nil || ok {
		t.Fatalf("неизвестный символ: %v, %v", ok, err)
	}
}
