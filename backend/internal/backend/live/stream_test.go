package live_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
)

// frame is one parsed SSE event, with the dashboard parser's rules.
type frame struct {
	event string
	data  string
}

// parseFrames splits a body into frames exactly the way the dashboard
// parser does: \n\n or \r\n\r\n boundaries, every frame must carry a
// data line, a leading space after the colon is stripped.
func parseFrames(body string) []frame {
	frames := []frame{}
	for _, raw := range strings.Split(body, "\n\n") {
		event := "message"
		data := []string{}
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimSuffix(line, "\r")
			if line == "" || strings.HasPrefix(line, ":") {
				continue
			}
			field, value, found := strings.Cut(line, ":")
			if !found {
				continue
			}
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				event = value
			case "data":
				data = append(data, value)
			}
		}
		if len(data) == 0 {
			continue
		}
		frames = append(frames, frame{event: event, data: strings.Join(data, "\n")})
	}
	return frames
}

// streamReader collects the streamed body as it arrives.
type streamReader struct {
	mu   sync.Mutex
	text string
}

func (r *streamReader) append(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.text += s
}

func (r *streamReader) frames() []frame {
	r.mu.Lock()
	defer r.mu.Unlock()
	return parseFrames(r.text)
}

// jsonNumber formats a float the way encoding/json writes it.
func jsonNumber(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func boolJSON(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// streamProbe opens a streaming request and returns once the response
// headers arrive; cancel ends it.
func (f *fixture) streamProbe(t *testing.T, token, query string) (*http.Response, context.CancelFunc) {
	t.Helper()
	server := httptest.NewServer(f.handler)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/LiveStream"+query, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("Cookie", "bt_session="+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("open stream: %v", err)
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, readErr := resp.Body.Read(buf); readErr != nil {
				return
			}
		}
	}()
	return resp, cancel
}

// collect runs one streamed request for a while, cancels, and returns
// every frame the stream produced.
func (f *fixture) collect(t *testing.T, token, query string, wait time.Duration) []frame {
	t.Helper()
	reader := &streamReader{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(f.handler)
	defer server.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/LiveStream"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", "bt_session="+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				reader.append(string(buf[:n]))
			}
			if readErr != nil {
				return
			}
		}
	}()
	time.Sleep(wait)
	cancel()
	<-done
	resp.Body.Close()
	return reader.frames()
}

func barPayload(symbol string, snapshot market.OpenSnapshot) string {
	return `{"symbol":"` + symbol + `","interval":"1min","bar":{"datetime":"` +
		snapshot.Bar.Datetime.UTC().Format(time.RFC3339) + `","open":` +
		jsonNumber(snapshot.Bar.Open) + `,"high":` + jsonNumber(snapshot.Bar.High) +
		`,"low":` + jsonNumber(snapshot.Bar.Low) + `,"close":` + jsonNumber(snapshot.Bar.Close) +
		`,"volume":` + jsonNumber(snapshot.Bar.Volume) + `},"updated_at":"` +
		snapshot.UpdatedAt.UTC().Format(time.RFC3339) + `","closed":` +
		boolJSON(snapshot.Closed) + `}`
}

func snapshotAt(minute string, open, high, low, close, volume float64, updatedAt string, closed bool) market.OpenSnapshot {
	datetime, err := time.Parse(time.RFC3339, minute)
	if err != nil {
		panic(err)
	}
	at, err := time.Parse(time.RFC3339, updatedAt)
	if err != nil {
		panic(err)
	}
	return market.OpenSnapshot{
		Bar:       market.Bar{Datetime: datetime, Open: open, High: high, Low: low, Close: close, Volume: volume},
		UpdatedAt: at, Closed: closed,
	}
}

func TestLiveStreamFrames(t *testing.T) {
	seed := snapshotAt("2026-12-03T10:17:00Z", 10, 12, 9, 11, 10, "2026-12-03T10:17:43Z", false)
	want := barPayload("SBER", seed)

	t.Run("immediate snapshot with exact dashboard JSON", func(t *testing.T) {
		f := newFixture(t)
		f.hot.snap["SBER"] = seed
		frames := f.collect(t, traderToken, "?symbols=SBER", 120*time.Millisecond)
		if len(frames) == 0 {
			t.Fatalf("no frames streamed")
		}
		if frames[0].event != "bar" {
			t.Fatalf("first frame event %q, want bar", frames[0].event)
		}
		expectBar(t, frames[0], want)
		for _, f := range frames {
			if f.data == "" {
				t.Fatalf("frame without a data line: %+v", f)
			}
		}
	})

	t.Run("unchanged snapshot is not resent", func(t *testing.T) {
		f := newFixture(t)
		f.hot.snap["SBER"] = seed
		frames := f.collect(t, traderToken, "?symbols=SBER", 200*time.Millisecond)
		bars := 0
		for _, f := range frames {
			if f.event == "bar" {
				bars++
			}
		}
		if bars != 1 {
			t.Fatalf("bar frames %d, want 1: %+v", bars, frames)
		}
	})

	t.Run("heartbeat carries an empty object", func(t *testing.T) {
		f := newFixture(t)
		frames := f.collect(t, traderToken, "?symbols=SBER", 250*time.Millisecond)
		heartbeats := []frame{}
		for _, f := range frames {
			if f.event == "heartbeat" {
				heartbeats = append(heartbeats, f)
			}
		}
		if len(heartbeats) == 0 || heartbeats[0].data != "{}" {
			t.Fatalf("heartbeats %+v", heartbeats)
		}
	})

	t.Run("closed minute precedes the next forming minute", func(t *testing.T) {
		f := newFixture(t)
		closed := snapshotAt("2026-12-03T10:17:00Z", 10, 12, 9, 11, 10, "2026-12-03T10:18:00Z", true)
		next := snapshotAt("2026-12-03T10:18:00Z", 11, 13, 10, 12, 4, "2026-12-03T10:18:10Z", false)
		f.hot.snap["SBER"] = closed

		go func() {
			time.Sleep(60 * time.Millisecond)
			f.hot.mu.Lock()
			f.hot.snap["SBER"] = next
			f.hot.mu.Unlock()
		}()

		frames := f.collect(t, traderToken, "?symbols=SBER", 250*time.Millisecond)
		events := []string{}
		for _, f := range frames {
			if f.event == "bar" {
				events = append(events, f.data)
			}
		}
		if len(events) != 2 {
			t.Fatalf("bar frames %+v, want closed then forming", events)
		}
		closedIdx := strings.Index(events[0], `"closed":true`)
		nextIdx := strings.Index(events[1], `"closed":false`)
		if closedIdx < 0 || nextIdx < 0 {
			t.Fatalf("frames lost their closed flags: %+v", events)
		}
		expectBar(t, frame{event: "bar", data: events[0]}, barPayload("SBER", closed))
		expectBar(t, frame{event: "bar", data: events[1]}, barPayload("SBER", next))
	})

	t.Run("revoked session sends unauthorized and closes", func(t *testing.T) {
		f := newFixture(t)
		f.hot.snap["SBER"] = seed
		done := make(chan []frame, 1)
		go func() {
			done <- f.collect(t, traderToken, "?symbols=SBER", 300*time.Millisecond)
		}()
		time.Sleep(80 * time.Millisecond)
		f.sessions.mu.Lock()
		f.sessions.revoked = true
		f.sessions.mu.Unlock()
		frames := <-done

		unauthorized := []frame{}
		for _, f := range frames {
			if f.event == "unauthorized" {
				unauthorized = append(unauthorized, f)
			}
		}
		if len(unauthorized) != 1 || unauthorized[0].data != "{}" {
			t.Fatalf("unauthorized frames %+v", unauthorized)
		}
		if frames[len(frames)-1].event != "unauthorized" {
			t.Fatalf("unauthorized must be the last frame: %+v", frames[len(frames)-1])
		}
	})

	t.Run("watch marks arrive per symbol on the refresh cadence", func(t *testing.T) {
		f := newFixture(t)
		f.hot.snap["SBER"] = seed
		frames := f.collect(t, traderToken, "?symbols=SBER", 200*time.Millisecond)
		if len(frames) == 0 {
			t.Fatalf("no frames streamed")
		}
		f.redis.mu.Lock()
		defer f.redis.mu.Unlock()
		if len(f.redis.watchOps) == 0 {
			t.Fatalf("no watch marks written")
		}
		for _, marks := range f.redis.watchOps {
			if _, ok := marks["SBER"]; !ok {
				t.Fatalf("watch marks miss SBER: %v", marks)
			}
		}
		if len(f.redis.refreshes) == 0 {
			t.Fatalf("quota slot never refreshed")
		}
	})

	t.Run("dropped quota slot after the stream ends", func(t *testing.T) {
		f := newFixture(t)
		f.collect(t, traderToken, "?symbols=SBER", 100*time.Millisecond)
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			f.redis.mu.Lock()
			dropped := len(f.redis.dropped) > 0
			f.redis.mu.Unlock()
			if dropped {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("quota slot was never dropped")
	})
}
