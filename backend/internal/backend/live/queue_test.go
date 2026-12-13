package live

import (
	"fmt"
	"testing"
	"time"
)

func queuedBarAt(minute string, closed bool, data string) queuedBar {
	at, err := time.Parse(time.RFC3339, minute)
	if err != nil {
		panic(err)
	}
	return queuedBar{
		symbol: "SBER", minute: at, closed: closed,
		frame: frame{event: "bar", data: data},
	}
}

func drainedData(bars []queuedBar) []string {
	out := []string{}
	for _, bar := range bars {
		out = append(out, bar.frame.data)
	}
	return out
}

func TestFrameQueueCoalescesFormingTicks(t *testing.T) {
	q := newFrameQueue()
	q.enqueue(queuedBarAt("2026-12-03T10:17:00Z", false, "first"))
	q.enqueue(queuedBarAt("2026-12-03T10:17:00Z", false, "second"))
	bars := q.drain()
	if len(bars) != 1 || bars[0].frame.data != "second" {
		t.Fatalf("forming ticks did not coalesce: %v", drainedData(bars))
	}
}

func TestFrameQueueKeepsTheClosedMinute(t *testing.T) {
	q := newFrameQueue()
	q.enqueue(queuedBarAt("2026-12-03T10:17:00Z", false, "forming"))
	q.enqueue(queuedBarAt("2026-12-03T10:17:00Z", true, "closed"))
	q.enqueue(queuedBarAt("2026-12-03T10:18:00Z", false, "next"))
	got := drainedData(q.drain())
	want := []string{"forming", "closed", "next"}
	if len(got) != len(want) {
		t.Fatalf("frames %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("frames %v, want %v", got, want)
		}
	}
}

func TestFrameQueueDropsTheOldestAtTheBound(t *testing.T) {
	q := newFrameQueue()
	total := frameBufferBound + 5
	for i := 0; i < total; i++ {
		q.enqueue(queuedBarAt("2026-12-03T10:17:00Z", true, fmt.Sprintf("frame-%d", i)))
	}
	bars := q.drain()
	if len(bars) != frameBufferBound {
		t.Fatalf("queue holds %d frames, want %d", len(bars), frameBufferBound)
	}
	if bars[0].frame.data != "frame-5" || bars[len(bars)-1].frame.data != fmt.Sprintf("frame-%d", total-1) {
		t.Fatalf("queue dropped the wrong end: %s..%s", bars[0].frame.data, bars[len(bars)-1].frame.data)
	}
}
