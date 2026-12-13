package live

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Timing defaults of one stream. Both are injectable for tests.
const (
	defaultPollInterval = time.Second
	heartbeatSilence    = 10 * time.Second
	// frameBufferBound is the number of bar frames the stream holds
	// before the slow client starts losing the oldest frames.
	frameBufferBound = 64
	// quotaCleanupTimeout bounds the slot drop after the request
	// context is already canceled.
	quotaCleanupTimeout = 5 * time.Second
)

// StreamTiming carries the injectable cadence of one stream.
type StreamTiming struct {
	Poll      time.Duration // hot-layer poll interval
	Heartbeat time.Duration // silence window before a heartbeat frame
}

// streamTiming of the service; overridden through WithTiming.
type streamTiming = StreamTiming

// barEvent is the `event: bar` payload. The JSON is the streamer's bar
// format, seconds precision, accepted by the dashboard's parser.
type barEvent struct {
	Symbol    string        `json:"symbol"`
	Interval  string        `json:"interval"`
	Bar       barCandle     `json:"bar"`
	UpdatedAt web.Timestamp `json:"updated_at"`
	Closed    bool          `json:"closed"`
}

// barCandle is one OHLCV candle of a bar event.
type barCandle struct {
	Datetime web.Timestamp `json:"datetime"`
	Open     float64       `json:"open"`
	High     float64       `json:"high"`
	Low      float64       `json:"low"`
	Close    float64       `json:"close"`
	Volume   float64       `json:"volume"`
}

func barEventOf(symbol string, snapshot market.OpenSnapshot) barEvent {
	return barEvent{
		Symbol:   symbol,
		Interval: "1min",
		Bar: barCandle{
			Datetime: web.Timestamp(snapshot.Bar.Datetime),
			Open:     snapshot.Bar.Open,
			High:     snapshot.Bar.High,
			Low:      snapshot.Bar.Low,
			Close:    snapshot.Bar.Close,
			Volume:   snapshot.Bar.Volume,
		},
		UpdatedAt: web.Timestamp(snapshot.UpdatedAt),
		Closed:    snapshot.Closed,
	}
}

// frame is one SSE event ready to write.
type frame struct {
	event string
	data  string
}

// queuedBar is a bar frame waiting in the coalescing queue.
type queuedBar struct {
	symbol string
	minute time.Time
	closed bool
	frame  frame
}

// frameQueue holds pending bar frames. A forming tick of a minute
// supersedes an earlier forming tick of the same minute; a closed frame
// is never superseded, so the minute close always precedes the next
// forming minute in the stream order. The queue stays bounded by
// dropping the oldest frame.
type frameQueue struct {
	mu      sync.Mutex
	pending []queuedBar
	notify  chan struct{}
}

func newFrameQueue() *frameQueue {
	return &frameQueue{notify: make(chan struct{}, 1)}
}

// enqueue adds one bar frame, replacing a superseded pending frame.
func (q *frameQueue) enqueue(bar queuedBar) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.pending {
		pending := q.pending[i]
		if !pending.closed && !bar.closed && pending.symbol == bar.symbol && pending.minute.Equal(bar.minute) {
			q.pending[i] = bar
			q.wake()
			return
		}
	}
	if len(q.pending) >= frameBufferBound {
		q.pending = q.pending[1:]
	}
	q.pending = append(q.pending, bar)
	q.wake()
}

// drain swaps out every pending bar frame.
func (q *frameQueue) drain() []queuedBar {
	q.mu.Lock()
	defer q.mu.Unlock()
	bars := q.pending
	q.pending = nil
	return bars
}

func (q *frameQueue) wake() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

// sentSet tracks the last bar payload sent per symbol for the
// unchanged-snapshot rule.
type sentSet struct {
	mu   sync.Mutex
	last map[string]string
}

func (s *sentSet) sent(symbol, data string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last[symbol] == data
}

func (s *sentSet) mark(symbol, data string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last[symbol] = data
}

// streamSession carries the per-stream identity the sender loop needs.
type streamSession struct {
	user   string
	slot   string
	cookie string
}

// stream is one running SSE stream. pollLoop reads the hot layer into
// the coalescing queue, writeLoop drains it at the capped frame rate.
type stream struct {
	svc     *Service
	session streamSession
	symbols []string
	queue   *frameQueue
	sent    *sentSet
}

// poll reads every symbol's snapshot once and queues the changed ones.
// A hot-layer failure degrades to skipping the symbol this round.
func (st *stream) poll(ctx context.Context) {
	for _, symbol := range st.symbols {
		snapshot, ok, err := st.svc.hot.OpenSnapshot(ctx, symbol)
		if err != nil {
			slog.Error("live stream snapshot read failed", "symbol", symbol, "error", err)
			continue
		}
		if !ok {
			continue
		}
		payload, err := json.Marshal(barEventOf(symbol, snapshot))
		if err != nil {
			continue
		}
		data := string(payload)
		if st.sent.sent(symbol, data) {
			continue
		}
		st.queue.enqueue(queuedBar{
			symbol: symbol,
			minute: snapshot.Bar.Datetime,
			closed: snapshot.Closed,
			frame:  frame{event: "bar", data: data},
		})
	}
}

// pollLoop polls on the configured cadence until the context ends.
func (st *stream) pollLoop(ctx context.Context) {
	interval := st.svc.timing.Poll
	if interval <= 0 {
		interval = defaultPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	st.poll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			st.poll(ctx)
		}
	}
}

// writeLoop drains the queue into the response, heartbeats on silence,
// and renews the watch marks, session, and quota slot on the refresh
// cadence. It stops when the client disconnects, a frame write fails, or
// the session revocation check answers.
func (st *stream) writeLoop(ctx context.Context, w frameWriter) {
	heartbeat := time.NewTimer(st.svc.timing.Heartbeat)
	defer heartbeat.Stop()
	refresh := time.NewTicker(st.svc.cfg.Refresh)
	defer refresh.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-st.queue.notify:
			for _, bar := range st.queue.drain() {
				if !w.write(bar.frame) {
					return
				}
				st.sent.mark(bar.symbol, bar.frame.data)
				heartbeat.Reset(st.svc.timing.Heartbeat)
				if !pause(ctx, st.pace()) {
					return
				}
			}
		case <-heartbeat.C:
			heartbeat.Reset(st.svc.timing.Heartbeat)
			if !w.write(frame{event: "heartbeat", data: "{}"}) {
				return
			}
		case <-refresh.C:
			revoked := st.refresh(ctx)
			if revoked {
				if !w.write(frame{event: "unauthorized", data: "{}"}) {
					return
				}
				return
			}
		}
	}
}

// pace delays one frame send so the stream stays under the configured
// frame rate. Zero or negative MaxHz means uncapped.
func (st *stream) pace() time.Duration {
	if st.svc.cfg.MaxHz <= 0 {
		return 0
	}
	return time.Second / time.Duration(st.svc.cfg.MaxHz)
}

// refresh renews the watch marks and the quota slot and re-checks the
// session. It answers whether the session is gone.
func (st *stream) refresh(ctx context.Context) bool {
	now := st.svc.now()
	marks := make(map[string]int64, len(st.symbols))
	for _, symbol := range st.symbols {
		marks[symbol] = now.Unix()
	}
	if err := st.svc.redis.Watch(ctx, marks); err != nil {
		logRedisFailure("streamer:watch renew", err)
	}
	actor, err := st.svc.sessions.SessionActor(ctx, st.session.cookie)
	switch {
	case err == nil:
	case isRevocation(err):
		return true
	default:
		slog.Error("live stream session re-check failed", "error", err)
	}
	if err := st.svc.redis.RefreshQuotaSlot(ctx, st.session.user, now, st.svc.cfg.EntryTTL, st.session.slot); err != nil {
		logRedisFailure("quota slot refresh", err)
	}
	return err == nil && actor.User != nil && !actor.User.IsAllowed
}

// isRevocation says whether a session re-check error means the session
// is revoked, expired, or denied. Infrastructure failures are not.
func isRevocation(err error) bool {
	return errors.Is(err, auth.ErrNotFound) || errors.Is(err, auth.ErrDenied)
}

// pause sleeps the frame pacing interval; false when the context ends
// first.
func pause(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// frameWriter writes SSE frames with a flush per frame.
type frameWriter interface {
	write(f frame) bool
}

// responseWriter adapts the HTTP response writer to frameWriter.
type responseWriter struct {
	w http.ResponseWriter
}

func (r responseWriter) write(f frame) bool {
	if _, err := r.w.Write([]byte("event: " + f.event + "\ndata: " + f.data + "\n\n")); err != nil {
		return false
	}
	if flusher, ok := r.w.(http.Flusher); ok {
		flusher.Flush()
	}
	return true
}

// runStream drives one stream to completion and frees its resources.
func (s *Service) runStream(ctx context.Context, w http.ResponseWriter, symbols []string, session streamSession) {
	st := &stream{
		svc:     s,
		session: session,
		symbols: symbols,
		queue:   newFrameQueue(),
		sent:    &sentSet{last: map[string]string{}},
	}
	pollCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), quotaCleanupTimeout)
		defer cancel()
		if err := s.redis.DropQuotaSlot(cleanup, session.user, session.slot); err != nil {
			logRedisFailure("quota slot drop", err)
		}
	}()
	go st.pollLoop(pollCtx)
	st.writeLoop(ctx, responseWriter{w: w})
}
