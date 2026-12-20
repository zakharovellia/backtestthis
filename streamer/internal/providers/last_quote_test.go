package providers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestLastQuoteMinute(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	// SBER: последняя 1min в 09:59, но 1D в 23:00 — учитываться не должна.
	last, ok, err := LastQuoteMinute(ctx, env.pool, uuid.MustParse(sberSymbolID))
	if err != nil || !ok {
		t.Fatalf("последняя минута SBER: %v, %v", ok, err)
	}
	if !last.Equal(time.Date(2026, 12, 3, 9, 59, 0, 0, time.UTC)) {
		t.Fatalf("последняя минута SBER: %s", last)
	}

	// BTCUSDT: другой symbol_id изолирован от SBER.
	last, ok, err = LastQuoteMinute(ctx, env.pool, uuid.MustParse(btcSymbolID))
	if err != nil || !ok {
		t.Fatalf("последняя минута BTCUSDT: %v, %v", ok, err)
	}
	if !last.Equal(time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)) {
		t.Fatalf("последняя минута BTCUSDT: %s", last)
	}

	if _, ok, err := LastQuoteMinute(ctx, env.pool, uuid.New()); err != nil || ok {
		t.Fatalf("неизвестный symbol_id: %v, %v", ok, err)
	}
}
