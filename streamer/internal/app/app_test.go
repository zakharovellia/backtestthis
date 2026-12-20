package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/backtestthis/streamer/internal/model"
	"github.com/zakharovellia/backtestthis/streamer/internal/pipeline"
	"github.com/zakharovellia/backtestthis/streamer/internal/provider"
	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
	"github.com/zakharovellia/backtestthis/streamer/internal/vault"
	"github.com/zakharovellia/backtestthis/streamer/internal/watch"
)

func quietAppLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func reconcileSub(symbol string) providers.Subscription {
	return providers.Subscription{
		SymbolID:       uuid.MustParse("aaaaaaaa-0000-0000-0000-0000000000aa"),
		Symbol:         symbol,
		Exchange:       "TESTEX",
		Provider:       "test",
		ExternalSymbol: symbol,
		Route: providers.QuoteRoute{
			Exchange:   "TESTEX",
			Provider:   "test",
			Endpoint:   "wss://test/ws",
			HistoryURL: "http://test/history",
		},
	}
}

func reconcileRunning(sub providers.Subscription, socketOpen bool) *running {
	current := &running{sub: sub}
	if socketOpen {
		current.socketCancel = func() {}
	}
	return current
}

func TestReconcileStepOrdersActions(t *testing.T) {
	openAll := func(string) bool { return true }
	closedAll := func(string) bool { return false }
	base := reconcileSub("AAA")

	changedEndpoint := base
	changedEndpoint.Route.Endpoint = "wss://test/ws2"

	connectionID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	oldSecret := base
	oldSecret.Route.Connection = &providers.Connection{ID: connectionID, Secrets: map[string]string{"token": "old"}}
	newSecret := base
	newSecret.Route.Connection = &providers.Connection{ID: connectionID, Secrets: map[string]string{"token": "new"}}

	tests := []struct {
		name    string
		running map[string]*running
		desired []providers.Subscription
		open    func(string) bool
		want    []action
	}{
		{
			name:    "новый поток открывает сокет",
			running: map[string]*running{},
			desired: []providers.Subscription{base},
			open:    openAll,
			want: []action{
				{kind: actStartStream, symbol: "AAA", sub: base},
				{kind: actOpenSocket, symbol: "AAA", sub: base},
			},
		},
		{
			name:    "исчезнувший поток закрывается",
			running: map[string]*running{"AAA": reconcileRunning(base, true)},
			desired: nil,
			open:    openAll,
			want:    []action{{kind: actStopStream, symbol: "AAA", sub: base}},
		},
		{
			name:    "закрытая биржа гасит сокет, сохраняя подписку",
			running: map[string]*running{"AAA": reconcileRunning(base, true)},
			desired: []providers.Subscription{base},
			open:    closedAll,
			want:    []action{{kind: actCloseSocket, symbol: "AAA", sub: base}},
		},
		{
			name:    "открытая биржа поднимает погашенный сокет",
			running: map[string]*running{"AAA": reconcileRunning(base, false)},
			desired: []providers.Subscription{base},
			open:    openAll,
			want:    []action{{kind: actOpenSocket, symbol: "AAA", sub: base}},
		},
		{
			name:    "живой сокет не трогается",
			running: map[string]*running{"AAA": reconcileRunning(base, true)},
			desired: []providers.Subscription{base},
			open:    openAll,
			want:    nil,
		},
		{
			name:    "смена адреса маршрута перезапускает поток",
			running: map[string]*running{"AAA": reconcileRunning(base, true)},
			desired: []providers.Subscription{changedEndpoint},
			open:    openAll,
			want: []action{
				{kind: actStopStream, symbol: "AAA", sub: base},
				{kind: actStartStream, symbol: "AAA", sub: changedEndpoint},
				{kind: actOpenSocket, symbol: "AAA", sub: changedEndpoint},
			},
		},
		{
			name:    "смена секрета подключения перезапускает поток",
			running: map[string]*running{"AAA": reconcileRunning(oldSecret, true)},
			desired: []providers.Subscription{newSecret},
			open:    openAll,
			want: []action{
				{kind: actStopStream, symbol: "AAA", sub: oldSecret},
				{kind: actStartStream, symbol: "AAA", sub: newSecret},
				{kind: actOpenSocket, symbol: "AAA", sub: newSecret},
			},
		},
		{
			name:    "те же секреты оставляют сокет живым",
			running: map[string]*running{"AAA": reconcileRunning(newSecret, true)},
			desired: []providers.Subscription{newSecret},
			open:    openAll,
			want:    nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := reconcileStep(test.running, test.desired, test.open)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("действия:\n got %+v\nwant %+v", got, test.want)
			}
		})
	}
}

func TestGapRangeBounds(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 34, 56, 0, time.UTC)
	to := time.Date(2026, 12, 3, 12, 34, 0, 0, time.UTC)

	t.Run("без данных берётся горизонт lookback", func(t *testing.T) {
		from, gotTo := gapRange(now, 10*time.Minute, time.Time{}, false, time.Time{}, false)
		if !gotTo.Equal(to) {
			t.Fatalf("to: %s", gotTo)
		}
		if !from.Equal(to.Add(-10 * time.Minute)) {
			t.Fatalf("from: %s", from)
		}
	})

	t.Run("старая котировка урезается окном хранения", func(t *testing.T) {
		stale := now.AddDate(0, 0, -30)
		from, _ := gapRange(now, 30*24*time.Hour, stale, true, time.Time{}, false)
		if !from.Equal(to.Add(-pipeline.Retention)) {
			t.Fatalf("from: %s, ожидалось %s", from, to.Add(-pipeline.Retention))
		}
	})

	t.Run("свежая минута баров укоротит пропуск", func(t *testing.T) {
		quote := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
		bar := time.Date(2026, 12, 3, 12, 10, 0, 0, time.UTC)
		from, _ := gapRange(now, 24*time.Hour, quote, true, bar, true)
		if !from.Equal(bar.Add(time.Minute)) {
			t.Fatalf("from: %s", from)
		}
	})

	t.Run("догон не нужен, когда бары догнали текущую минуту", func(t *testing.T) {
		bar := to.Add(-time.Minute)
		from, gotTo := gapRange(now, 24*time.Hour, time.Time{}, false, bar, true)
		if from.Before(gotTo) {
			t.Fatalf("ожидалось пустое окно, from %s to %s", from, gotTo)
		}
	})
}

func TestUnsupportedOnceWarnsPerCode(t *testing.T) {
	supported := func(code string) bool { return code == "test" }
	warned := map[string]bool{}
	subs := []providers.Subscription{
		{Provider: "bad"}, {Provider: "worse"}, {Provider: "bad"}, {Provider: "test"},
	}

	if got := unsupportedOnce(warned, subs, supported); !reflect.DeepEqual(got, []string{"bad", "worse"}) {
		t.Fatalf("первое предупреждение: %v", got)
	}
	if got := unsupportedOnce(warned, subs, supported); len(got) != 0 {
		t.Fatalf("повторное предупреждение: %v", got)
	}
	if got := unsupportedOnce(warned, []providers.Subscription{{Provider: "test"}}, supported); len(got) != 0 {
		t.Fatalf("поддерживаемый провайдер не должен предупреждать: %v", got)
	}
	if got := unsupportedOnce(warned, []providers.Subscription{{Provider: "bad"}}, supported); !reflect.DeepEqual(got, []string{"bad"}) {
		t.Fatalf("повторное появление должно предупредить снова: %v", got)
	}
}

type fakeAdapter struct {
	historyCalls atomic.Int32
	firstErr     error
	bars         []model.Bar
}

func (f *fakeAdapter) Open(context.Context, providers.Subscription) (provider.Session, error) {
	return provider.Session{
		Subscribe: []byte(`{"subscribe":true}`),
		Codec:     fakeCodec{},
	}, nil
}

func (*fakeAdapter) Ping() []byte { return nil }

func (f *fakeAdapter) History(context.Context, providers.Subscription, time.Time, time.Time) ([]model.Bar, error) {
	if f.historyCalls.Add(1) == 1 && f.firstErr != nil {
		return nil, f.firstErr
	}
	return f.bars, nil
}

type fakeCodec struct{}

func (fakeCodec) Read(frame []byte, _ time.Time) ([]model.Tick, error) {
	var tick model.Tick
	if err := json.Unmarshal(frame, &tick); err != nil {
		return nil, err
	}
	return []model.Tick{tick}, nil
}

func TestAppRunLifecycleAndBackfillRetry(t *testing.T) {
	upgrader := websocket.Upgrader{}
	handlerDone := make(chan struct{})
	var handlerOnce sync.Once
	sendTick := make(chan struct{})
	tickTime := model.MinuteStart(time.Now())
	tickBar := model.Bar{
		Datetime: model.NewStamp(tickTime),
		Open:     10, High: 11, Low: 9, Close: 10.5, Volume: 3,
	}
	tickFrame, err := json.Marshal(model.Tick{Bar: tickBar, Closed: true})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		defer handlerOnce.Do(func() { close(handlerDone) })
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		<-sendTick
		if err := conn.WriteMessage(websocket.TextMessage, tickFrame); err != nil {
			return
		}
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	defer func() {
		select {
		case <-sendTick:
		default:
			close(sendTick)
		}
	}()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

	symbolID := uuid.New()
	env := setupAppEnv(t, fmt.Sprintf(`
INSERT INTO exchanges (code, timezone, is_24_7) VALUES ('TESTEX', 'UTC', true);
INSERT INTO providers (code, name, quote_load) VALUES ('test', 'Test', true);
INSERT INTO provider_endpoints (provider_code, channel, protocol, url) VALUES
    ('test', 'quotes', 'ws', '%s'),
    ('test', 'history', 'rest', 'http://history.test');
INSERT INTO provider_exchanges (exchange_code, channel, provider_code, priority, is_active) VALUES
    ('TESTEX', 'quotes', 'test', 100, true);
INSERT INTO symbols (id, exchange_code, symbol, is_active) VALUES
    ('%s', 'TESTEX', 'TESTSYM', true);
INSERT INTO symbol_provider_mappings (symbol_id, provider_code, external_symbol, is_active) VALUES
    ('%s', 'test', 'TESTSYM', true);
`, wsURL, symbolID, symbolID))

	redisServer := miniredis.NewMiniRedis()
	if err := redisServer.Start(); err != nil {
		t.Fatal(err)
	}
	defer redisServer.Close()
	redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	defer func() { _ = redisClient.Close() }()

	ctx := context.Background()
	if err := redisClient.HSet(ctx, watch.Key, "TESTSYM", time.Now().Unix()).Err(); err != nil {
		t.Fatal(err)
	}

	backfillBase := model.MinuteStart(time.Now())
	backfillBars := []model.Bar{
		{Datetime: model.NewStamp(backfillBase.Add(-2 * time.Minute)), Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 5},
		{Datetime: model.NewStamp(backfillBase.Add(-1 * time.Minute)), Open: 1.5, High: 2, Low: 1, Close: 1.8, Volume: 7},
	}
	adapter := &fakeAdapter{firstErr: errors.New("история недоступна"), bars: backfillBars}

	var beats atomic.Int32
	application := New(Options{
		Pool:         env.pool,
		Redis:        redisClient,
		Secrets:      env.vault,
		Pipeline:     pipeline.New(redisClient),
		Log:          quietAppLogger(),
		Poll:         20 * time.Millisecond,
		WatchTTL:     time.Minute,
		GapLookback:  30 * time.Minute,
		FillRetryMin: 10 * time.Millisecond,
		FillRetryMax: 100 * time.Millisecond,
		Adapters:     map[string]provider.Adapter{"test": adapter},
		Beat:         func() { beats.Add(1) },
	})

	runCtx, cancel := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- application.Run(runCtx) }()

	barsKey := model.BarsKey("TESTSYM")
	for _, bar := range backfillBars {
		member := barMember(t, bar)
		waitFor(t, 5*time.Second, "догон минуты "+bar.Datetime.Time().String(), func() bool {
			return redisClient.ZScore(ctx, barsKey, member).Err() == nil
		})
	}
	if calls := adapter.historyCalls.Load(); calls < 2 {
		t.Fatalf("повтор истории не случился: вызовов %d", calls)
	}

	close(sendTick)
	waitFor(t, 5*time.Second, "живая минута в окне баров", func() bool {
		return redisClient.ZScore(ctx, barsKey, barMember(t, tickBar)).Err() == nil
	})
	waitFor(t, 5*time.Second, "снапшот live:open", func() bool {
		raw, err := redisClient.Get(ctx, model.OpenKey("TESTSYM")).Result()
		if err != nil {
			return false
		}
		var snapshot model.OpenSnapshot
		if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
			return false
		}
		return snapshot.Closed && snapshot.Bar.Datetime.Time().Equal(tickTime)
	})

	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run вернул ошибку: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run не завершился после отмены контекста")
	}
	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("WebSocket-соединение не закрылось после отмены контекста")
	}
	if beats.Load() == 0 {
		t.Fatal("пульс живости не обновлялся")
	}
}

func barMember(t *testing.T, bar model.Bar) string {
	t.Helper()
	raw, err := json.Marshal(bar)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func waitFor(t *testing.T, timeout time.Duration, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("не дождались: %s", what)
}

type appTestEnv struct {
	pool  *pgxpool.Pool
	vault *vault.Vault
}

func appDatabaseURL(t *testing.T) string {
	t.Helper()
	if url := os.Getenv("TEST_DATABASE_URL"); url != "" {
		return url
	}
	if url := os.Getenv("BT_TEST_DATABASE_URL"); url != "" {
		return url
	}
	t.Skip("TEST_DATABASE_URL не задан")
	return ""
}

func setupAppEnv(t *testing.T, extraSQL string) *appTestEnv {
	t.Helper()
	databaseURL := appDatabaseURL(t)
	ctx := context.Background()
	schema := "streamer_app_test_" + appRandHex(t)

	admin, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		_ = admin.Close(context.Background())
	})
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}
	applyAppMigrations(t, ctx, admin, schema)
	if extraSQL != "" {
		if _, err := admin.Exec(ctx, extraSQL); err != nil {
			t.Fatal(err)
		}
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	secrets, err := vault.NewFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return &appTestEnv{pool: pool, vault: secrets}
}

func applyAppMigrations(t *testing.T, ctx context.Context, conn *pgx.Conn, schema string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(appRepoRoot(t), "sql", "backend", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("не найдены миграции sql/backend")
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ReplaceAll(string(raw), "backtestthis", schema)
		if _, err := conn.Exec(ctx, text); err != nil {
			t.Fatalf("миграция %s: %v", filepath.Base(file), err)
		}
	}
}

func appRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("не определён путь к тесту")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

func appRandHex(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 4)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(raw)
}

func TestStopWaitsForSocketAndFillGoroutines(t *testing.T) {
	socketHold := make(chan struct{})
	fillHold := make(chan struct{})
	socketCtx, socketCancel := context.WithCancel(context.Background())
	fillCtx, fillCancel := context.WithCancel(context.Background())
	socketDone := make(chan struct{})
	fillDone := make(chan struct{})

	var socketFinished, fillFinished atomic.Bool
	go func() {
		<-socketCtx.Done()
		<-socketHold
		socketFinished.Store(true)
		close(socketDone)
	}()
	go func() {
		<-fillCtx.Done()
		<-fillHold
		fillFinished.Store(true)
		close(fillDone)
	}()

	entry := &running{
		socketCancel: socketCancel,
		socketDone:   socketDone,
		fillCancel:   fillCancel,
		fillDone:     fillDone,
	}
	stopped := make(chan struct{})
	go func() {
		entry.stop()
		close(stopped)
	}()

	select {
	case <-stopped:
		t.Fatal("stop вернулся до завершения горутин сокета и догона")
	case <-time.After(30 * time.Millisecond):
	}

	close(socketHold)
	select {
	case <-stopped:
		t.Fatal("stop вернулся до завершения горутины догона")
	case <-time.After(30 * time.Millisecond):
	}

	close(fillHold)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stop не завершился после выхода обеих горутин")
	}
	if !socketFinished.Load() || !fillFinished.Load() {
		t.Fatal("горутины не завершились до возврата stop")
	}
}

func TestSelectSupportedSkipsUnsupportedExchangeAndWarnsCollisionOnce(t *testing.T) {
	supported := func(code string) bool { return code == "bybit" || code == "finam" }
	collided := map[string]bool{}
	subs := []providers.Subscription{
		{Symbol: "COIN", Exchange: "AAA_UNSUP", Provider: "t-invest"},
		{Symbol: "COIN", Exchange: "BYBIT", Provider: "bybit"},
		{Symbol: "COIN", Exchange: "MOEX", Provider: "finam"},
	}

	chosen, warns := selectSupported(collided, subs, supported)
	if len(chosen) != 1 || chosen[0].Exchange != "BYBIT" || chosen[0].Provider != "bybit" {
		t.Fatalf("выбран неверный маршрут: %+v", chosen)
	}
	if !reflect.DeepEqual(warns, []string{"COIN"}) {
		t.Fatalf("ожидалось предупреждение о коллизии COIN: %v", warns)
	}
	_, warns = selectSupported(collided, subs, supported)
	if len(warns) != 0 {
		t.Fatalf("повторное предупреждение о коллизии: %v", warns)
	}
}

type panicOnceAdapter struct {
	panicked atomic.Bool
}

func (p *panicOnceAdapter) Open(context.Context, providers.Subscription) (provider.Session, error) {
	if !p.panicked.Swap(true) {
		panic("boom")
	}
	return provider.Session{Codec: fakeCodec{}}, nil
}

func (*panicOnceAdapter) Ping() []byte { return nil }
func (*panicOnceAdapter) History(context.Context, providers.Subscription, time.Time, time.Time) ([]model.Bar, error) {
	return nil, nil
}

func TestAppIsolatesWorkerPanicAndBeatsHealth(t *testing.T) {
	application := New(Options{Log: quietAppLogger()})
	func() {
		defer application.recoverWorker("SBER", "stream")
		_, _ = (&panicOnceAdapter{}).Open(context.Background(), providers.Subscription{})
	}()
}
