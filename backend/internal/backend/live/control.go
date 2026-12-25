package live

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/runtimeclient"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// TelegramConfig carries bot settings from the environment.
type TelegramConfig struct {
	Token         string
	Username      string
	WebhookSecret string
	APIBase       string
}

// Broker places a real broker order. Without an adapter the live loop is
// fail-closed and rejects the signal with an alert.
type Broker interface {
	PlaceOrder(ctx context.Context, req OrderRequest) (OrderResult, error)
}

// OrderRequest is one order sent to the broker adapter.
type OrderRequest struct {
	ClientOrderID     string
	ConnectionID      uuid.UUID
	ProviderCode      string
	ExternalAccountID string
	Symbol            string
	Side              string
	OrderType         string
	Purpose           string
	Qty               float64
	Price             *float64
	StopLoss          *float64
	TakeProfit        *float64
}

// OrderResult is the broker answer.
type OrderResult struct {
	ExternalOrderID string
	Status          string
	AvgFillPrice    *float64
}

// ErrBrokerNotConfigured marks a fail-closed live order.
var ErrBrokerNotConfigured = errors.New("адаптер брокера не подключён")

// ControlAccounts refreshes the metrics the Risk Gate needs. Snapshots are
// written only when a browser opens the dashboard, so the live loop asks the
// account service directly instead of waiting for one.
type ControlAccounts interface {
	Summary(ctx context.Context, actor auth.Actor, id uuid.UUID) (account.Summary, error)
}

// ControlConfig wires the live control service.
type ControlConfig struct {
	Pool     *pgxpool.Pool
	Redis    *redis.Client
	Runtime  *runtimeclient.Client
	Catalog  market.Store
	Hot      market.Hot      // streamer's live snapshots for tick evaluation
	Accounts ControlAccounts // optional: Risk Gate metrics without a dashboard
	Telegram TelegramConfig
	Broker   Broker
	Tick     time.Duration
}

// ControlService owns Live strategies, Telegram confirmations, and the
// onBar coordinator loop.
type ControlService struct {
	pool     *pgxpool.Pool
	redis    *redis.Client
	runtime  *runtimeclient.Client
	resolver market.SymbolResolver
	hot      market.Hot
	accounts ControlAccounts
	watches  *RedisLive
	tg       TelegramConfig
	broker   Broker
	http     *http.Client
	tick     time.Duration
	now      func() time.Time
}

// NewControl builds the live control service.
func NewControl(cfg ControlConfig) *ControlService {
	if cfg.Tick <= 0 {
		cfg.Tick = 15 * time.Second
	}
	if cfg.Telegram.APIBase == "" {
		cfg.Telegram.APIBase = "https://api.telegram.org"
	}
	svc := &ControlService{
		pool: cfg.Pool, redis: cfg.Redis, runtime: cfg.Runtime,
		hot:      cfg.Hot,
		accounts: cfg.Accounts,
		tg:       cfg.Telegram, broker: cfg.Broker,
		http: &http.Client{Timeout: 15 * time.Second},
		tick: cfg.Tick, now: time.Now,
	}
	if cfg.Catalog != nil {
		// The active-only catalog view keeps a delisted instrument out of a
		// new live strategy. Wrapping a nil catalog would give the resolver a
		// non-nil store that panics on the first lookup.
		svc.resolver = market.SymbolResolver{Store: activeCatalog{cfg.Catalog}}
	}
	if cfg.Redis != nil {
		svc.watches = NewRedis(cfg.Redis)
	}
	return svc
}

// WithBroker overrides the broker adapter, for tests or future integrations.
func (s *ControlService) WithBroker(b Broker) *ControlService {
	s.broker = b
	return s
}

// Run ticks the live coordinator and consumes instant signals from live-runtime until ctx ends.
func (s *ControlService) Run(ctx context.Context) {
	if s.redis != nil {
		go s.consumeSignals(ctx)
	}
	ticker := time.NewTicker(s.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.Tick(ctx); err != nil {
				slog.Error("live coordinator tick failed", "error", err)
			}
		}
	}
}

// ---- HTTP inputs and cards

type LiveInstrumentInput struct {
	Symbol   string  `json:"symbol"`
	Exchange *string `json:"exchange" presence:"optional"`
}

type StartLiveInput struct {
	StrategyID     *uuid.UUID            `json:"strategy_id" presence:"optional"`
	VersionHash    string                `json:"version_hash"`
	Name           string                `json:"name" presence:"optional"`
	AccountID      *uuid.UUID            `json:"account_id" presence:"optional"`
	ExecutionMode  string                `json:"execution_mode" presence:"optional"`
	Instruments    []LiveInstrumentInput `json:"instruments"`
	Params         map[string]any        `json:"params" presence:"optional"`
	ConfirmTTL     *int                  `json:"confirm_ttl_seconds" presence:"optional"`
	MaxSlippagePct *float64              `json:"max_slippage_pct" presence:"optional"`
}

type liveCard struct {
	ID             uuid.UUID      `json:"id"`
	Name           string         `json:"name"`
	Instruments    []Instrument   `json:"instruments"`
	Status         string         `json:"status"`
	HeartbeatAt    *web.Timestamp `json:"heartbeat_at"`
	Error          *string        `json:"error"`
	RequiresManual bool           `json:"requires_manual"`
	PnlHistory     []any          `json:"pnl_history"`
	ExecutionMode  string         `json:"execution_mode"`
	StrategyID     *uuid.UUID     `json:"strategy_id"`
	VersionHash    *string        `json:"version_hash"`
	AccountID      *uuid.UUID     `json:"account_id"`
}

func requireTraderActor(actor auth.Actor) (auth.User, error) {
	if actor.Kind != auth.KindSession || actor.User == nil {
		return auth.User{}, &ValidationError{"Нужна сессия пользователя"}
	}
	if actor.User.Role != "admin" && actor.User.Role != "trader" {
		return auth.User{}, &ValidationError{"Недостаточно прав"}
	}
	return *actor.User, nil
}

func normalizeMode(mode string) (string, error) {
	switch mode {
	case "", "confirm":
		return "confirm", nil
	case "autopilot", "notify_only":
		return mode, nil
	default:
		return "", &ValidationError{"execution_mode должен быть confirm, autopilot или notify_only"}
	}
}

func (s *ControlService) StartLive(ctx context.Context, actor auth.Actor, in StartLiveInput) (liveCard, error) {
	user, err := requireTraderActor(actor)
	if err != nil {
		return liveCard{}, err
	}
	if strings.TrimSpace(in.VersionHash) == "" {
		return liveCard{}, &ValidationError{"Не указана версия стратегии"}
	}
	if len(in.Instruments) == 0 || len(in.Instruments) > maxInstruments {
		return liveCard{}, &ValidationError{"Укажите от 1 до 20 инструментов"}
	}
	mode, err := normalizeMode(in.ExecutionMode)
	if err != nil {
		return liveCard{}, err
	}
	var versionStrategyID *uuid.UUID
	var strategyName string
	err = s.pool.QueryRow(ctx, `
		SELECT sv.strategy_id, COALESCE(s.name, '')
		FROM backtestthis.strategy_versions sv
		LEFT JOIN backtestthis.strategies s ON s.id = sv.strategy_id
		WHERE sv.version_hash = $1`, in.VersionHash).Scan(&versionStrategyID, &strategyName)
	if errors.Is(err, pgx.ErrNoRows) {
		return liveCard{}, &ValidationError{"Версия стратегии не найдена"}
	}
	if err != nil {
		return liveCard{}, err
	}
	strategyID := versionStrategyID
	if in.StrategyID != nil {
		strategyID = in.StrategyID
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = strategyName
	}
	if name == "" {
		name = "Live " + in.VersionHash[:min(8, len(in.VersionHash))]
	}
	if in.AccountID != nil {
		var ok bool
		err := s.pool.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM backtestthis.provider_accounts a
				JOIN backtestthis.provider_connections c ON c.id = a.connection_id
				WHERE a.id = $1 AND (c.user_id = $2 OR $3 = 'admin')
			)`, *in.AccountID, user.ID, user.Role).Scan(&ok)
		if err != nil {
			return liveCard{}, err
		}
		if !ok {
			return liveCard{}, &ValidationError{"Торговый счёт не найден"}
		}
	}
	instruments := make([]Instrument, 0, len(in.Instruments))
	if len(in.Instruments) > 0 && s.resolver.Store == nil {
		// Without a catalog there is nothing to resolve the symbols against;
		// answering an error keeps a misconfigured service from panicking.
		return liveCard{}, &ValidationError{"Каталог символов не подключён"}
	}
	for _, item := range in.Instruments {
		ex := ""
		if item.Exchange != nil {
			ex = *item.Exchange
		}
		row, err := s.resolver.Resolve(ctx, strings.TrimSpace(item.Symbol), strings.TrimSpace(ex))
		if err != nil {
			var ambiguous market.ErrAmbiguous
			if errors.As(err, &ambiguous) {
				return liveCard{}, &ValidationError{ambiguous.Error()}
			}
			return liveCard{}, &ValidationError{"Символ " + item.Symbol + " не найден в каталоге"}
		}
		instruments = append(instruments, Instrument{Symbol: row.Symbol})
	}
	instrumentsJSON, _ := json.Marshal(instruments)
	params := in.Params
	if params == nil {
		params = map[string]any{}
	}
	paramsJSON, _ := json.Marshal(params)
	ttl := 180
	if in.ConfirmTTL != nil && *in.ConfirmTTL > 0 {
		ttl = *in.ConfirmTTL
	}
	slippage := 0.5
	if in.MaxSlippagePct != nil && *in.MaxSlippagePct >= 0 {
		slippage = *in.MaxSlippagePct
	}
	var id uuid.UUID
	err = s.pool.QueryRow(ctx, `
		INSERT INTO backtestthis.strategy_runtime
			(user_id, name, status, paused, requires_manual, instruments, strategy_id, version_hash,
			 account_id, execution_mode, params, confirm_ttl_seconds, max_slippage_pct, heartbeat_at)
		VALUES ($1, $2, 'running', false, false, $3, $4, $5, $6, $7, $8, $9, $10, now())
		RETURNING id`,
		user.ID, name, instrumentsJSON, strategyID, in.VersionHash, in.AccountID,
		mode, paramsJSON, ttl, slippage).Scan(&id)
	if err != nil {
		return liveCard{}, err
	}
	s.notifyControl(ctx, id)
	return s.card(ctx, id)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (s *ControlService) card(ctx context.Context, id uuid.UUID) (liveCard, error) {
	var c liveCard
	var instrumentsRaw []byte
	var hb *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, instruments, status, heartbeat_at, error, requires_manual,
		       execution_mode, strategy_id, version_hash, account_id
		FROM backtestthis.strategy_runtime WHERE id = $1`, id).Scan(
		&c.ID, &c.Name, &instrumentsRaw, &c.Status, &hb, &c.Error, &c.RequiresManual,
		&c.ExecutionMode, &c.StrategyID, &c.VersionHash, &c.AccountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return liveCard{}, ErrNotFound
	}
	if err != nil {
		return liveCard{}, err
	}
	c.Instruments = []Instrument{}
	_ = json.Unmarshal(instrumentsRaw, &c.Instruments)
	if hb != nil {
		v := web.Timestamp(*hb)
		c.HeartbeatAt = &v
	}
	c.PnlHistory = []any{}
	return c, nil
}

// ownedRuntime loads the live strategy when the actor may control it and
// answers ErrNotFound otherwise. An unowned row (user_id IS NULL) is nobody's
// strategy: a trader who is not an admin must not reach it.
func (s *ControlService) ownedRuntime(ctx context.Context, user auth.User, id uuid.UUID) error {
	var owner *uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT user_id FROM backtestthis.strategy_runtime WHERE id=$1`, id).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if user.Role != "admin" && (owner == nil || *owner != user.ID) {
		return ErrNotFound
	}
	return nil
}

func (s *ControlService) StopLive(ctx context.Context, actor auth.Actor, id uuid.UUID) (liveCard, error) {
	user, err := requireTraderActor(actor)
	if err != nil {
		return liveCard{}, err
	}
	if err := s.ownedRuntime(ctx, user, id); err != nil {
		return liveCard{}, err
	}
	_, err = s.pool.Exec(ctx, `UPDATE backtestthis.strategy_runtime SET status='stopped', paused=false, requires_manual=false, updated_at=now() WHERE id=$1`, id)
	if err != nil {
		return liveCard{}, err
	}
	s.notifyControl(ctx, id)
	return s.card(ctx, id)
}

func (s *ControlService) UpdateMode(ctx context.Context, actor auth.Actor, id uuid.UUID, mode string) (liveCard, error) {
	user, err := requireTraderActor(actor)
	if err != nil {
		return liveCard{}, err
	}
	normalized, err := normalizeMode(mode)
	if err != nil {
		return liveCard{}, err
	}
	if err := s.ownedRuntime(ctx, user, id); err != nil {
		return liveCard{}, err
	}
	_, err = s.pool.Exec(ctx, `UPDATE backtestthis.strategy_runtime SET execution_mode=$2, updated_at=now() WHERE id=$1`, id, normalized)
	if err != nil {
		return liveCard{}, err
	}
	s.notifyControl(ctx, id)
	return s.card(ctx, id)
}

// ---- Telegram

func randomCode() string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func (s *ControlService) TelegramLink(ctx context.Context, actor auth.Actor) (map[string]any, error) {
	user, err := requireTraderActor(actor)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(s.tg.Token) == "" || strings.TrimSpace(s.tg.Username) == "" {
		return nil, &ValidationError{"Telegram-бот не настроен"}
	}
	code := randomCode()
	if s.redis == nil {
		return nil, errors.New("redis недоступен")
	}
	if err := s.redis.Set(ctx, "backtestthis:tg:link:"+code, user.ID.String(), 10*time.Minute).Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"code":       code,
		"deep_link":  "https://t.me/" + strings.TrimPrefix(s.tg.Username, "@") + "?start=" + code,
		"expires_in": 600,
	}, nil
}

type tgChat struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type tgUser struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type tgUpdate struct {
	Message *struct {
		Chat tgChat  `json:"chat"`
		From *tgUser `json:"from"`
		Text string  `json:"text"`
	} `json:"message"`
	CallbackQuery *struct {
		ID      string `json:"id"`
		Data    string `json:"data"`
		From    tgUser `json:"from"`
		Message *struct {
			MessageID int64  `json:"message_id"`
			Chat      tgChat `json:"chat"`
		} `json:"message"`
	} `json:"callback_query"`
}

func (s *ControlService) telegramCall(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	if strings.TrimSpace(s.tg.Token) == "" {
		return nil, errors.New("telegram token is empty")
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	url := strings.TrimRight(s.tg.APIBase, "/") + "/bot" + s.tg.Token + "/" + method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("telegram %s: %d %s", method, resp.StatusCode, string(body))
	}
	var parsed struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	_ = json.Unmarshal(body, &parsed)
	return parsed.Result, nil
}

func (s *ControlService) sendSignalMessage(ctx context.Context, chatID int64, signalID uuid.UUID, text string, withButtons bool) (int64, error) {
	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	if withButtons {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": [][]map[string]any{{
				{"text": "✅ Войти", "callback_data": fmt.Sprintf("sig:%s:confirm", signalID)},
				{"text": "❌ Пропустить", "callback_data": fmt.Sprintf("sig:%s:skip", signalID)},
			}},
		}
	}
	raw, err := s.telegramCall(ctx, "sendMessage", payload)
	if err != nil {
		return 0, err
	}
	var msg struct {
		MessageID int64 `json:"message_id"`
	}
	_ = json.Unmarshal(raw, &msg)
	return msg.MessageID, nil
}

func (s *ControlService) editSignalMessage(ctx context.Context, chatID, messageID int64, text string) {
	if chatID == 0 || messageID == 0 {
		return
	}
	_, _ = s.telegramCall(ctx, "editMessageText", map[string]any{
		"chat_id": chatID, "message_id": messageID, "text": text,
	})
	_, _ = s.telegramCall(ctx, "editMessageReplyMarkup", map[string]any{
		"chat_id": chatID, "message_id": messageID,
		"reply_markup": map[string]any{"inline_keyboard": []any{}},
	})
}

// TelegramWebhook processes one Telegram update. An unconfigured
// TELEGRAM_WEBHOOK_SECRET fails closed: without a secret the update
// cannot be authenticated, so the request is refused rather than
// accepted.
func (s *ControlService) TelegramWebhook(ctx context.Context, headerSecret string, body []byte) error {
	if s.tg.WebhookSecret == "" {
		return ErrWebhookNotConfigured
	}
	if subtle.ConstantTimeCompare([]byte(headerSecret), []byte(s.tg.WebhookSecret)) != 1 {
		return ErrUnauthorized
	}
	var upd tgUpdate
	if err := json.Unmarshal(body, &upd); err != nil {
		return nil
	}
	if upd.Message != nil && strings.HasPrefix(strings.TrimSpace(upd.Message.Text), "/start") {
		chatID := upd.Message.Chat.ID
		username := upd.Message.Chat.Username
		if username == "" && upd.Message.From != nil {
			username = upd.Message.From.Username
		}
		parts := strings.Fields(upd.Message.Text)
		if len(parts) < 2 || s.redis == nil {
			_, _ = s.sendSignalMessage(ctx, chatID, uuid.Nil, "Откройте ссылку привязки из настроек платформы.", false)
			return nil
		}
		code := parts[1]
		userIDStr, err := s.redis.GetDel(ctx, "backtestthis:tg:link:"+code).Result()
		if err != nil || userIDStr == "" {
			_, _ = s.sendSignalMessage(ctx, chatID, uuid.Nil, "Код привязки недействителен или истёк.", false)
			return nil
		}
		userID, err := uuid.Parse(userIDStr)
		if err != nil {
			return nil
		}
		_, err = s.pool.Exec(ctx, `
			UPDATE backtestthis.users SET telegram_chat_id=$2, telegram_username=$3, updated_at=now()
			WHERE id=$1`, userID, chatID, username)
		if err != nil {
			_, _ = s.sendSignalMessage(ctx, chatID, uuid.Nil, "Этот Telegram уже привязан к другому аккаунту.", false)
			return nil
		}
		_, _ = s.sendSignalMessage(ctx, chatID, uuid.Nil, "✅ Telegram привязан к аккаунту backtestthis. Сюда будут приходить сигналы и запросы на подтверждение входа.", false)
		return nil
	}
	if upd.CallbackQuery != nil {
		data := upd.CallbackQuery.Data
		parts := strings.Split(data, ":")
		if len(parts) == 3 && parts[0] == "sig" {
			signalID, err := uuid.Parse(parts[1])
			if err == nil {
				var chatID int64
				if upd.CallbackQuery.Message != nil {
					chatID = upd.CallbackQuery.Message.Chat.ID
				}
				action := "confirm"
				if parts[2] == "skip" {
					action = "skip"
				}
				_ = s.DecideSignal(ctx, nil, &chatID, signalID, action)
				_, _ = s.telegramCall(ctx, "answerCallbackQuery", map[string]any{
					"callback_query_id": upd.CallbackQuery.ID, "text": "Принято",
				})
			}
		}
	}
	return nil
}

// ErrUnauthorized marks a bad webhook secret.
var ErrUnauthorized = errors.New("unauthorized")

// ErrWebhookNotConfigured marks a webhook call while
// TELEGRAM_WEBHOOK_SECRET is empty. The route fails closed: an
// unauthenticated update never reaches the bot.
var ErrWebhookNotConfigured = errors.New("telegram webhook secret is not configured")

// DecideSignal approves or skips an awaiting signal by a session user or
// by the linked Telegram chat.
func (s *ControlService) DecideSignal(ctx context.Context, userID *uuid.UUID, chatID *int64, signalID uuid.UUID, action string) error {
	if action != "confirm" && action != "skip" {
		return &ValidationError{"action должен быть confirm или skip"}
	}
	var status string
	var expires *time.Time
	var runtimeID uuid.UUID
	var ownerID uuid.UUID
	var tgChatID *int64
	var tgMessageID *int64
	var symbol, side, orderType, reason string
	var actionKind string
	var refPrice float64
	var stopLoss, takeProfit, qty *float64
	err := s.pool.QueryRow(ctx, `
		SELECT ls.status, ls.expires_at, ls.strategy_runtime_id, sr.user_id, u.telegram_chat_id,
		       ls.telegram_message_id, ls.symbol, ls.side, ls.order_type, ls.action, ls.reference_price,
		       ls.stop_loss, ls.take_profit, ls.qty, ls.reason
		FROM backtestthis.live_signals ls
		JOIN backtestthis.strategy_runtime sr ON sr.id = ls.strategy_runtime_id
		JOIN backtestthis.users u ON u.id = sr.user_id
		WHERE ls.id = $1`, signalID).Scan(
		&status, &expires, &runtimeID, &ownerID, &tgChatID, &tgMessageID,
		&symbol, &side, &orderType, &actionKind, &refPrice, &stopLoss, &takeProfit, &qty, &reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	authorized := false
	if userID != nil && *userID == ownerID {
		authorized = true
	}
	if chatID != nil && tgChatID != nil && *chatID == *tgChatID {
		authorized = true
	}
	if !authorized {
		return ErrNotFound
	}
	if status != "awaiting_confirm" {
		return &ValidationError{"Сигнал уже обработан"}
	}
	if action == "skip" {
		_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET status='skipped', resolved_at=now() WHERE id=$1 AND status='awaiting_confirm'`, signalID)
		s.clearRequiresManual(ctx, runtimeID)
		s.journal(ctx, "event", &runtimeID, &symbol, fmt.Sprintf("Сигнал %s %s пропущен", side, symbol))
		if tgChatID != nil && tgMessageID != nil {
			s.editSignalMessage(ctx, *tgChatID, *tgMessageID, fmt.Sprintf("❌ Сигнал %s %s пропущен", side, symbol))
		}
		return nil
	}
	if expires != nil && !s.now().Before(*expires) {
		_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET status='expired', resolved_at=now() WHERE id=$1 AND status='awaiting_confirm'`, signalID)
		s.clearRequiresManual(ctx, runtimeID)
		return &ValidationError{"Срок подтверждения сигнала истёк"}
	}
	cmd, err := s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET status='confirmed', resolved_at=now() WHERE id=$1 AND status='awaiting_confirm'`, signalID)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return &ValidationError{"Сигнал уже обработан"}
	}
	s.clearRequiresManual(ctx, runtimeID)
	sig := &signalRecord{
		ID: signalID, RuntimeID: runtimeID, Symbol: symbol, Side: side, Action: actionKind,
		OrderType: orderType, ReferencePrice: refPrice, Qty: qty, StopLoss: stopLoss,
		TakeProfit: takeProfit, Reason: reason,
	}
	result := s.executeSignal(ctx, sig)
	if tgChatID != nil && tgMessageID != nil {
		s.editSignalMessage(ctx, *tgChatID, *tgMessageID, result)
	}
	return nil
}

func (s *ControlService) clearRequiresManual(ctx context.Context, runtimeID uuid.UUID) {
	_, _ = s.pool.Exec(ctx, `
		UPDATE backtestthis.strategy_runtime
		SET requires_manual = EXISTS(
			SELECT 1 FROM backtestthis.live_signals ls
			WHERE ls.strategy_runtime_id = $1 AND ls.status = 'awaiting_confirm'
		), updated_at = now()
		WHERE id = $1`, runtimeID)
}

func (s *ControlService) journal(ctx context.Context, kind string, runtimeID *uuid.UUID, symbol *string, message string) {
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO backtestthis.execution_journal (kind, strategy_id, symbol, message)
		VALUES ($1, $2, $3, $4)`, kind, runtimeID, symbol, message)
}

type signalRecord struct {
	ID             uuid.UUID
	RuntimeID      uuid.UUID
	Symbol         string
	Side           string
	Action         string
	OrderType      string
	ReferencePrice float64
	Qty            *float64
	StopLoss       *float64
	TakeProfit     *float64
	Reason         string
}

func (s *ControlService) executeSignal(ctx context.Context, sig *signalRecord) string {
	// Load runtime/user/account details.
	var userID uuid.UUID
	var accountID *uuid.UUID
	var runtimeName string
	err := s.pool.QueryRow(ctx, `SELECT user_id, account_id, name FROM backtestthis.strategy_runtime WHERE id=$1`, sig.RuntimeID).
		Scan(&userID, &accountID, &runtimeName)
	if err != nil {
		return "❌ Ошибка: стратегия не найдена"
	}
	if accountID == nil {
		return s.rejectSignal(ctx, sig, "Не выбран торговый счёт для live-стратегии")
	}
	var providerCode, externalAccount string
	var connectionID uuid.UUID
	var riskPct float64
	var maxDailyLoss *float64
	var maxPositions *int
	var currency string
	err = s.pool.QueryRow(ctx, `
		SELECT a.provider_code, a.external_account_id, a.connection_id, a.risk_pct, a.max_daily_loss_pct,
		       a.max_positions, a.currency
		FROM backtestthis.provider_accounts a
		JOIN backtestthis.provider_connections c ON c.id = a.connection_id
		WHERE a.id = $1 AND a.is_active AND c.is_active`, *accountID).Scan(
		&providerCode, &externalAccount, &connectionID, &riskPct, &maxDailyLoss, &maxPositions, &currency)
	if err != nil {
		return s.rejectSignal(ctx, sig, "Торговый счёт неактивен или не найден")
	}
	if s.redis != nil {
		for _, key := range []string{"backtestthis:live:kill", "backtestthis:live:kill:" + accountID.String()} {
			if n, err := s.redis.Exists(ctx, key).Result(); err == nil && n > 0 {
				return s.rejectSignal(ctx, sig, "Аварийный стоп-кран активен")
			}
		}
	}
	// A stop-level change is a position update, never an order: routing it
	// through the order path used to open a second position for it.
	if sig.Action == "modify_sl_tp" || sig.Action == "move_sl_be" {
		return s.modifyPosition(ctx, sig)
	}
	// Risk gate limits.
	if maxPositions != nil && sig.Action == "enter" {
		var open int
		_ = s.pool.QueryRow(ctx, `
			SELECT count(*) FROM backtestthis.positions p
			JOIN backtestthis.strategy_runtime sr ON sr.id = p.strategy_id
			WHERE sr.account_id = $1 AND p.status = 'open'`, *accountID).Scan(&open)
		if open >= *maxPositions {
			return s.rejectSignal(ctx, sig, fmt.Sprintf("Достигнут лимит открытых позиций (%d)", *maxPositions))
		}
	}
	equity, dayPnl := s.riskMetrics(ctx, userID, *accountID)
	if maxDailyLoss != nil && equity != nil && *equity > 0 && dayPnl != nil && *dayPnl < 0 {
		lossPct := -(*dayPnl) / *equity * 100
		if lossPct >= *maxDailyLoss {
			return s.rejectSignal(ctx, sig, fmt.Sprintf("Достигнут дневной лимит убытка (%.2f%%)", *maxDailyLoss))
		}
	}
	qty := 0.0
	if sig.Qty != nil && *sig.Qty > 0 {
		qty = *sig.Qty
	} else if sig.Action == "enter" {
		eq := 0.0
		if equity != nil {
			eq = *equity
		}
		if eq <= 0 || sig.ReferencePrice <= 0 {
			return s.rejectSignal(ctx, sig, "Нет данных о капитале счёта для расчёта объёма")
		}
		riskAmount := eq * riskPct / 100.0
		if sig.StopLoss != nil {
			distance := abs(sig.ReferencePrice - *sig.StopLoss)
			if distance > 0 {
				qty = riskAmount / distance
			}
		}
		if qty <= 0 {
			qty = riskAmount / sig.ReferencePrice
		}
	}
	clientOrderID := fmt.Sprintf("bt-%s-%s", sig.ID.String()[:8], sig.Action)
	orderSide := "buy"
	if sig.Side == "short" {
		orderSide = "sell"
	}
	if sig.Action == "exit" {
		if sig.Side == "long" {
			orderSide = "sell"
		} else {
			orderSide = "buy"
		}
	}
	purpose := "entry"
	if sig.Action == "exit" {
		purpose = "exit"
	}
	var price *float64
	if sig.ReferencePrice > 0 {
		p := sig.ReferencePrice
		price = &p
	}
	var orderID uuid.UUID
	err = s.pool.QueryRow(ctx, `
		INSERT INTO backtestthis.live_orders
			(client_order_id, strategy_runtime_id, account_id, symbol, purpose, side, order_type, qty, price, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending')
		ON CONFLICT (client_order_id) DO UPDATE SET updated_at = now()
		RETURNING id`,
		clientOrderID, sig.RuntimeID, *accountID, sig.Symbol, purpose, orderSide, sig.OrderType, qty, price).Scan(&orderID)
	if err != nil {
		return "❌ Ошибка записи заявки: " + err.Error()
	}
	_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET status='executed', resolved_at=now() WHERE id=$1`, sig.ID)
	if s.broker == nil {
		errText := ErrBrokerNotConfigured.Error()
		_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_orders SET status='error', error=$2, updated_at=now() WHERE id=$1`, orderID, errText)
		_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET status='rejected', error=$2 WHERE id=$1`, sig.ID, errText)
		s.journal(ctx, "event", &sig.RuntimeID, &sig.Symbol, fmt.Sprintf("Исполнение %s %s отклонено: %s", sig.Action, sig.Symbol, errText))
		return fmt.Sprintf("⚠️ %s %s: %s. Заявка снята (fail-closed).", runtimeName, sig.Symbol, errText)
	}
	result, err := s.broker.PlaceOrder(ctx, OrderRequest{
		ClientOrderID: clientOrderID, ConnectionID: connectionID, ProviderCode: providerCode,
		ExternalAccountID: externalAccount, Symbol: sig.Symbol, Side: orderSide,
		OrderType: sig.OrderType, Purpose: purpose, Qty: qty, Price: price,
		StopLoss: sig.StopLoss, TakeProfit: sig.TakeProfit,
	})
	if err != nil {
		_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_orders SET status='error', error=$2, updated_at=now() WHERE id=$1`, orderID, err.Error())
		_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET status='rejected', error=$2 WHERE id=$1`, sig.ID, err.Error())
		s.journal(ctx, "event", &sig.RuntimeID, &sig.Symbol, "Ошибка брокера: "+err.Error())
		return "❌ Ошибка брокера: " + err.Error()
	}
	status := result.Status
	if status == "" {
		status = "filled"
	}
	_, _ = s.pool.Exec(ctx, `
		UPDATE backtestthis.live_orders SET status=$2, external_order_id=$3, avg_fill_price=$4,
		       filled_qty=$5, updated_at=now() WHERE id=$1`,
		orderID, status, nullString(result.ExternalOrderID), result.AvgFillPrice, qty)
	fill := sig.ReferencePrice
	if result.AvgFillPrice != nil && *result.AvgFillPrice > 0 {
		fill = *result.AvgFillPrice
	}
	if sig.Action == "enter" {
		_, _ = s.pool.Exec(ctx, `
			INSERT INTO backtestthis.positions
				(status, symbol, strategy_id, strategy_name, side, qty, entry_price, current_price, stop_loss, take_profit, opened_at, requires_manual)
			VALUES ('open', $1, $2, $3, $4, $5, $6, $6, $7, $8, now(), false)`,
			sig.Symbol, sig.RuntimeID, runtimeName, sig.Side, qty, fill, sig.StopLoss, sig.TakeProfit)
	} else if sig.Action == "exit" {
		_, _ = s.pool.Exec(ctx, `
			UPDATE backtestthis.positions SET status='closed', current_price=$3
			WHERE strategy_id=$1 AND symbol=$2 AND status='open'`,
			sig.RuntimeID, sig.Symbol, fill)
	}
	_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET status='executed', resolved_at=now() WHERE id=$1`, sig.ID)
	s.journal(ctx, "order", &sig.RuntimeID, &sig.Symbol, fmt.Sprintf("%s %s %s qty=%.4f @ %.4f", sig.Action, sig.Side, sig.Symbol, qty, fill))
	return fmt.Sprintf("✅ Заявка исполнена: %s %s %.4f по %.4f", sig.Action, sig.Symbol, qty, fill)
}

// riskMetrics answers the equity and day PnL the Risk Gate limits read.
// account_snapshots are written only when a browser opens the dashboard, so a
// strategy with nobody watching got an empty (or hours old) snapshot and the
// daily-loss gate could not trip. With an account reader wired the metrics
// come from the account service, which refreshes them and stores a snapshot on
// its own interval; the newest stored snapshot is the fallback.
func (s *ControlService) riskMetrics(ctx context.Context, userID, accountID uuid.UUID) (*float64, *float64) {
	if s.accounts != nil {
		// The account summary is guarded by the account service: the account
		// must belong to the actor, or the actor must be an admin. The actor
		// therefore carries the runtime owner's real row, the same fields the
		// session middleware loads, instead of a hand-built partial user.
		var user auth.User
		if err := s.pool.QueryRow(ctx,
			`SELECT id, role, is_allowed FROM backtestthis.users WHERE id=$1`, userID).
			Scan(&user.ID, &user.Role, &user.IsAllowed); err == nil {
			actor := auth.Actor{Kind: auth.KindSession, User: &user}
			summary, err := s.accounts.Summary(ctx, actor, accountID)
			if err != nil {
				slog.Warn("live risk metrics refresh failed", "account_id", accountID, "error", err)
			} else {
				return summary.Equity, summary.DayPnl
			}
		}
	}
	var equity *float64
	var dayPnl *float64
	_ = s.pool.QueryRow(ctx, `
		SELECT equity::float8, day_pnl::float8 FROM backtestthis.account_snapshots
		WHERE account_id = $1 ORDER BY created_at DESC LIMIT 1`, accountID).Scan(&equity, &dayPnl)
	return equity, dayPnl
}

// modifyPosition applies a stop-level change to the open position. A stop move
// is a position update, never an order: the order path used to book it as an
// entry and open a second position for the same symbol.
func (s *ControlService) modifyPosition(ctx context.Context, sig *signalRecord) string {
	if sig.StopLoss == nil && sig.TakeProfit == nil && sig.Action != "move_sl_be" {
		return s.rejectSignal(ctx, sig, "Сигнал изменения не содержит новых стоп-уровней")
	}
	var positionID uuid.UUID
	var entryPrice float64
	var stopLoss, takeProfit *float64
	err := s.pool.QueryRow(ctx, `
		SELECT id, entry_price::float8, stop_loss::float8, take_profit::float8
		FROM backtestthis.positions
		WHERE strategy_id=$1 AND symbol=$2 AND status='open'
		ORDER BY opened_at DESC LIMIT 1`, sig.RuntimeID, sig.Symbol).
		Scan(&positionID, &entryPrice, &stopLoss, &takeProfit)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.rejectSignal(ctx, sig, "Нет открытой позиции для изменения стоп-уровней")
	}
	if err != nil {
		return "❌ Ошибка чтения позиции: " + err.Error()
	}
	// A signal carries only the levels it changes; the other one stays as is.
	newStopLoss, newTakeProfit := stopLoss, takeProfit
	if sig.StopLoss != nil {
		newStopLoss = sig.StopLoss
	} else if sig.Action == "move_sl_be" {
		// Breakeven is the position's own entry price, so the breakeven
		// action arrives without a stop level.
		breakeven := entryPrice
		newStopLoss = &breakeven
	}
	if sig.TakeProfit != nil {
		newTakeProfit = sig.TakeProfit
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE backtestthis.positions SET stop_loss=$2, take_profit=$3 WHERE id=$1`,
		positionID, newStopLoss, newTakeProfit); err != nil {
		return "❌ Ошибка изменения позиции: " + err.Error()
	}
	_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET status='executed', resolved_at=now() WHERE id=$1`, sig.ID)
	s.journal(ctx, "event", &sig.RuntimeID, &sig.Symbol, fmt.Sprintf("Стоп-уровни %s %s изменены", sig.Side, sig.Symbol))
	return fmt.Sprintf("✅ Стоп-уровни обновлены: %s", sig.Symbol)
}

func (s *ControlService) rejectSignal(ctx context.Context, sig *signalRecord, detail string) string {
	_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET status='rejected', error=$2, resolved_at=now() WHERE id=$1`, sig.ID, detail)
	s.journal(ctx, "event", &sig.RuntimeID, &sig.Symbol, fmt.Sprintf("Сигнал %s %s отклонён Risk Gate: %s", sig.Action, sig.Symbol, detail))
	return "⚠️ " + detail
}

func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// Tick expires stale confirmations, keeps the streamer feeding the symbols of
// the active strategies, and evaluates every running strategy. One failing
// runtime never stops the rest: the errors are collected and answered
// together after the loop.
func (s *ControlService) Tick(ctx context.Context) error {
	s.expireSignals(ctx)
	s.keepWatch(ctx)
	if s.runtime == nil {
		// Live strategy evaluation is handled event-driven by live-runtime
		// (signals arrive immediately via backtestthis:live:signals stream).
		return nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT sr.id, sr.user_id, sr.name, sr.version_hash, sr.account_id, sr.execution_mode,
		       sr.params, sr.instruments, sr.last_bar_at,
		       sr.confirm_ttl_seconds, sr.max_slippage_pct, u.telegram_chat_id
		FROM backtestthis.strategy_runtime sr
		JOIN backtestthis.users u ON u.id = sr.user_id
		WHERE sr.status = 'running' AND sr.paused = false AND sr.version_hash IS NOT NULL
		ORDER BY sr.created_at, sr.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type runtimeRow struct {
		id             uuid.UUID
		userID         uuid.UUID
		name           string
		versionHash    string
		accountID      *uuid.UUID
		mode           string
		params         json.RawMessage
		instruments    json.RawMessage
		lastBar        json.RawMessage
		confirmTTL     int
		maxSlippage    float64
		telegramChatID *int64
	}
	list := []runtimeRow{}
	for rows.Next() {
		var r runtimeRow
		if err := rows.Scan(&r.id, &r.userID, &r.name, &r.versionHash, &r.accountID, &r.mode,
			&r.params, &r.instruments, &r.lastBar, &r.confirmTTL, &r.maxSlippage,
			&r.telegramChatID); err != nil {
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var errs []error
	for _, r := range list {
		if err := s.tickRuntime(ctx, r.id, r.userID, r.name, r.versionHash, r.accountID, r.mode,
			r.params, r.instruments, r.lastBar, r.confirmTTL, r.telegramChatID); err != nil {
			slog.Warn("live runtime tick failed", "runtime_id", r.id, "error", err)
			errs = append(errs, fmt.Errorf("runtime %s: %w", r.id, err))
		}
	}
	return errors.Join(errs...)
}

// keepWatch renews the streamer:watch marks of every active strategy. The
// streamer keeps a symbol subscribed only while its mark is fresh, and the
// marks of a browser stream are renewed by that stream itself; without this a
// running strategy stopped receiving quotes as soon as nobody had the
// dashboard open. A failed renewal is only a log line: the next tick retries.
func (s *ControlService) keepWatch(ctx context.Context) {
	if s.watches == nil {
		return
	}
	symbols, err := s.activeSymbols(ctx)
	if err != nil {
		slog.Warn("live watch keepalive query failed", "error", err)
		return
	}
	if len(symbols) == 0 {
		return
	}
	at := s.now().Unix()
	marks := make(map[string]int64, len(symbols))
	for _, symbol := range symbols {
		marks[symbol] = at
	}
	if err := s.watches.Watch(ctx, marks); err != nil {
		logRedisFailure("streamer:watch keepalive", err)
	}
}

// activeSymbols lists the symbols carried by the running and paused
// strategies, deduplicated.
func (s *ControlService) activeSymbols(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT item ->> 'symbol'
		FROM backtestthis.strategy_runtime sr
		CROSS JOIN LATERAL jsonb_array_elements(sr.instruments) item
		WHERE sr.status IN ('running', 'paused') AND COALESCE(item ->> 'symbol', '') <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	symbols := []string{}
	for rows.Next() {
		var symbol string
		if err := rows.Scan(&symbol); err != nil {
			return nil, err
		}
		symbols = append(symbols, symbol)
	}
	return symbols, rows.Err()
}

func splitLiveParams(raw json.RawMessage) (map[string]any, map[string]any) {
	parsed := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &parsed)
	}
	strat, hasStrat := parsed["strategy"].(map[string]any)
	inds, hasInds := parsed["indicators"].(map[string]any)
	if hasStrat || hasInds {
		if strat == nil {
			strat = map[string]any{}
		}
		if inds == nil {
			inds = map[string]any{}
		}
		return strat, inds
	}
	return parsed, map[string]any{}
}

// liveTickCursor remembers which streamer snapshot the coordinator already
// evaluated for one symbol. last_bar_at stores this object per symbol; a
// legacy numeric value (the last closed minute) is still read.
type liveTickCursor struct {
	Fingerprint string `json:"fingerprint,omitempty"`
	UpdatedAt   int64  `json:"updated_at,omitempty"`
	BarTime     int64  `json:"bar_time,omitempty"`
	Closed      bool   `json:"closed,omitempty"`
}

// liveSnapshotMaxAge is the window in which a streamer snapshot still counts
// as a live tick. A closed snapshot older than this is history replayed on
// startup, not a tick a strategy should trade.
const liveSnapshotMaxAge = 2 * time.Minute

func snapshotFingerprint(snap market.OpenSnapshot) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d|%t|%s|%.10f|%.10f|%.10f|%.10f|%.10f",
		snap.Bar.Datetime.UTC().Unix(), snap.Closed,
		snap.UpdatedAt.UTC().Format(time.RFC3339Nano),
		snap.Bar.Open, snap.Bar.High, snap.Bar.Low, snap.Bar.Close, snap.Bar.Volume)
	return hex.EncodeToString(h.Sum(nil))
}

func parseTickCursors(raw json.RawMessage) map[string]liveTickCursor {
	out := map[string]liveTickCursor{}
	if len(raw) == 0 {
		return out
	}
	var entries map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return out
	}
	for symbol, value := range entries {
		var cursor liveTickCursor
		if json.Unmarshal(value, &cursor) == nil {
			out[symbol] = cursor
			continue
		}
		var unix int64
		if json.Unmarshal(value, &unix) == nil {
			out[symbol] = liveTickCursor{BarTime: unix}
		}
	}
	return out
}

func cursorForSnapshot(snap market.OpenSnapshot, fingerprint string) liveTickCursor {
	barTime := snap.Bar.Datetime.UTC().Unix()
	updatedAt := snap.UpdatedAt.UTC().Unix()
	if updatedAt == 0 {
		updatedAt = barTime
	}
	return liveTickCursor{
		Fingerprint: fingerprint,
		UpdatedAt:   updatedAt,
		BarTime:     barTime,
		Closed:      snap.Closed,
	}
}

func snapshotIsFresh(snap market.OpenSnapshot, now time.Time) bool {
	if snap.UpdatedAt.IsZero() {
		return true
	}
	age := now.Sub(snap.UpdatedAt)
	return age >= -time.Minute && age <= liveSnapshotMaxAge
}

func (s *ControlService) tickRuntime(
	ctx context.Context, runtimeID, userID uuid.UUID, name, versionHash string,
	accountID *uuid.UUID, mode string, params, instrumentsRaw, lastBarRaw json.RawMessage,
	confirmTTL int, telegramChatID *int64,
) error {
	var instruments []Instrument
	if err := json.Unmarshal(instrumentsRaw, &instruments); err != nil || len(instruments) == 0 {
		return nil
	}
	paramsMap, indicatorParamsMap := splitLiveParams(params)
	cursors := parseTickCursors(lastBarRaw)
	now := s.now().UTC()
	changed := false
	var errs []error
	for _, inst := range instruments {
		if s.hot == nil {
			continue
		}
		snapshot, ok, err := s.hot.OpenSnapshot(ctx, inst.Symbol)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", inst.Symbol, err))
			continue
		}
		if !ok || snapshot.Bar.Datetime.IsZero() {
			continue
		}
		fingerprint := snapshotFingerprint(snapshot)
		if cursors[inst.Symbol].Fingerprint == fingerprint {
			continue
		}
		if !snapshotIsFresh(snapshot, now) {
			cursors[inst.Symbol] = cursorForSnapshot(snapshot, fingerprint)
			changed = true
			continue
		}
		var position any
		var side string
		var qty float64
		var entryPrice float64
		var sl, tp *float64
		err = s.pool.QueryRow(ctx, `
			SELECT side, qty::float8, entry_price::float8, stop_loss::float8, take_profit::float8
			FROM backtestthis.positions
			WHERE strategy_id = $1 AND symbol = $2 AND status = 'open'
			ORDER BY opened_at DESC LIMIT 1`, runtimeID, inst.Symbol).Scan(&side, &qty, &entryPrice, &sl, &tp)
		if err == nil {
			position = map[string]any{
				"side": side, "qty": qty, "entry_price": entryPrice,
				"stop_loss": sl, "take_profit": tp,
			}
		}
		barTime := snapshot.Bar.Datetime.UTC().Format(time.RFC3339)
		savedState, lastStateBar := s.loadStrategyState(ctx, runtimeID, inst.Symbol, versionHash)
		payload := map[string]any{
			"version_hash": versionHash,
			"symbol":       inst.Symbol,
			"params":       paramsMap,
			"position":     position,
			"bar_time":     barTime,
			"now":          now.Format(time.RFC3339),
			"tick": map[string]any{
				"datetime": barTime,
				"open":     snapshot.Bar.Open,
				"high":     snapshot.Bar.High,
				"low":      snapshot.Bar.Low,
				"close":    snapshot.Bar.Close,
				"volume":   snapshot.Bar.Volume,
				"closed":   snapshot.Closed,
			},
		}
		if len(savedState) > 0 && string(savedState) != "null" {
			payload["saved_state"] = savedState
			if lastStateBar != nil {
				payload["last_bar_ts"] = lastStateBar.UTC().Format(time.RFC3339)
			}
		}
		if len(indicatorParamsMap) > 0 {
			payload["indicator_params"] = indicatorParamsMap
		}
		raw, err := s.runtime.LiveOnBar(ctx, payload)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", inst.Symbol, err))
			continue
		}
		var resp struct {
			Bar struct {
				Datetime string  `json:"datetime"`
				Close    float64 `json:"close"`
			} `json:"bar"`
			TickDatetime string            `json:"tick_datetime"`
			Actions      []json.RawMessage `json:"actions"`
			State        json.RawMessage   `json:"state"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", inst.Symbol, err))
			continue
		}
		// The runtime answers with the last bar of its replay. A legacy
		// higher-timeframe strategy reports its bucket bar (e.g. the hour
		// start), so it echoes the tick it actually evaluated; compare that
		// echo when present and fall back to the bar time for older runtimes.
		barUnix, err := barTimeUnix(resp.Bar.Datetime)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", inst.Symbol, err))
			continue
		}
		if resp.TickDatetime != "" {
			tickUnix, err := barTimeUnix(resp.TickDatetime)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", inst.Symbol, err))
				continue
			}
			if tickUnix != snapshot.Bar.Datetime.UTC().Unix() {
				continue
			}
		} else if barUnix < snapshot.Bar.Datetime.UTC().Unix() {
			continue
		}
		// Persist strategy state (Redis + PostgreSQL, matching trading_helper StateManager)
		// once the evaluated bar closes, so intra-bar ticks don't double-count bars.
		if snapshot.Closed && len(resp.State) > 0 && string(resp.State) != "null" {
			s.saveStrategyState(ctx, runtimeID, inst.Symbol, versionHash, resp.State, time.Unix(barUnix, 0).UTC())
		}
		// The signal key is keyed to the bar the runtime evaluated (the
		// minute for M1 strategies, the hour for legacy H1 ones), so a
		// strategy repeating the same action on every tick of one bar
		// creates one pending signal, not one per tick.
		for i, actionRaw := range resp.Actions {
			s.handleAction(ctx, runtimeID, name, mode, inst.Symbol, barUnix, i, actionRaw, resp.Bar.Close,
				position, confirmTTL, telegramChatID)
		}
		cursors[inst.Symbol] = cursorForSnapshot(snapshot, fingerprint)
		changed = true
	}
	if changed {
		updated, _ := json.Marshal(cursors)
		_, _ = s.pool.Exec(ctx, `
			UPDATE backtestthis.strategy_runtime
			SET last_bar_at=$2, heartbeat_at=now(), updated_at=now() WHERE id=$1`, runtimeID, updated)
	}
	_ = userID
	_ = accountID
	return errors.Join(errs...)
}

const strategyStateTTL = 30 * 24 * time.Hour

type storedStrategyState struct {
	VersionHash string          `json:"version_hash"`
	StateData   json.RawMessage `json:"state_data"`
	LastBarTS   *time.Time      `json:"last_bar_ts,omitempty"`
}

func strategyStateRedisKey(runtimeID uuid.UUID, symbol string) string {
	return "backtestthis:strategy_state:" + runtimeID.String() + ":" + symbol
}

func (s *ControlService) loadStrategyState(
	ctx context.Context, runtimeID uuid.UUID, symbol, versionHash string,
) (json.RawMessage, *time.Time) {
	if s.redis != nil {
		if raw, err := s.redis.Get(ctx, strategyStateRedisKey(runtimeID, symbol)).Bytes(); err == nil && len(raw) > 0 {
			var entry storedStrategyState
			if json.Unmarshal(raw, &entry) == nil && entry.VersionHash == versionHash && len(entry.StateData) > 0 {
				return entry.StateData, entry.LastBarTS
			}
		}
	}
	if s.pool == nil {
		return nil, nil
	}
	var dbHash string
	var stateData json.RawMessage
	var lastBar *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT version_hash, state_data, last_bar_ts
		FROM backtestthis.strategy_state
		WHERE strategy_runtime_id = $1 AND symbol = $2`, runtimeID, symbol).
		Scan(&dbHash, &stateData, &lastBar)
	if err != nil || dbHash != versionHash || len(stateData) == 0 || string(stateData) == "null" {
		return nil, nil
	}
	return stateData, lastBar
}

func (s *ControlService) saveStrategyState(
	ctx context.Context, runtimeID uuid.UUID, symbol, versionHash string,
	stateData json.RawMessage, lastBar time.Time,
) {
	if s.redis != nil {
		entry := storedStrategyState{
			VersionHash: versionHash,
			StateData:   stateData,
			LastBarTS:   &lastBar,
		}
		if b, err := json.Marshal(entry); err == nil {
			_ = s.redis.Set(ctx, strategyStateRedisKey(runtimeID, symbol), b, strategyStateTTL).Err()
		}
	}
	if s.pool != nil {
		_, _ = s.pool.Exec(ctx, `
			INSERT INTO backtestthis.strategy_state
				(strategy_runtime_id, symbol, version_hash, state_data, last_bar_ts, updated_at)
			VALUES ($1, $2, $3, $4, $5, now())
			ON CONFLICT (strategy_runtime_id, symbol) DO UPDATE
			SET version_hash = EXCLUDED.version_hash,
			    state_data = EXCLUDED.state_data,
			    last_bar_ts = EXCLUDED.last_bar_ts,
			    updated_at = now()`,
			runtimeID, symbol, versionHash, stateData, lastBar)
	}
}

// barTimeUnix parses the runtime's bar datetime. An empty or broken datetime
// is an error: without it the cursor would have to come from the wall clock,
// which is exactly the stale-bar bug.
func barTimeUnix(datetime string) (int64, error) {
	parsed, err := time.Parse(time.RFC3339, datetime)
	if err != nil {
		return 0, fmt.Errorf("runtime вернул некорректное время бара %q", datetime)
	}
	return parsed.Unix(), nil
}

func (s *ControlService) handleAction(
	ctx context.Context, runtimeID uuid.UUID, name, mode, symbol string, barUnix int64, seq int,
	actionRaw json.RawMessage, closePrice float64, position any, confirmTTL int, telegramChatID *int64,
) {
	var action map[string]any
	if err := json.Unmarshal(actionRaw, &action); err != nil {
		return
	}
	kind, _ := action["action"].(string)
	if kind == "cancel_orders" || kind == "" {
		return
	}
	side, _ := action["side"].(string)
	if side == "" {
		if posMap, ok := position.(map[string]any); ok {
			side, _ = posMap["side"].(string)
		}
		if side == "" {
			side = "long"
		}
	}
	price := closePrice
	if v, ok := action["price"].(float64); ok && v > 0 {
		price = v
	}
	orderType, _ := action["order_type"].(string)
	if orderType == "" {
		orderType = "market"
	}
	reason, _ := action["reason"].(string)
	var stopLoss, takeProfit *float64
	if v, ok := action["stop_loss"].(float64); ok {
		stopLoss = &v
	}
	if v, ok := action["take_profit"].(float64); ok {
		takeProfit = &v
	}
	signalAction := "enter"
	switch kind {
	case "exit":
		signalAction = "exit"
	case "move_sl_be", "modify_sl_tp":
		signalAction = "modify_sl_tp"
		if kind == "move_sl_be" {
			if posMap, ok := position.(map[string]any); ok {
				if ep, ok := posMap["entry_price"].(float64); ok {
					stopLoss = &ep
				}
			}
		} else if v, ok := action["stop_loss"].(float64); ok {
			stopLoss = &v
		}
	case "enter":
		if position != nil {
			return
		}
	default:
		return
	}
	if signalAction == "exit" || signalAction == "modify_sl_tp" {
		if position == nil {
			return
		}
		qty := 0.0
		if posMap, ok := position.(map[string]any); ok {
			if q, ok := posMap["qty"].(float64); ok {
				qty = q
			}
		}
		s.insertSignal(ctx, runtimeID, name, mode, symbol, barUnix, signalAction, side, orderType,
			price, qty, stopLoss, takeProfit, reason, confirmTTL, telegramChatID, true, seq)
		return
	}
	s.insertSignal(ctx, runtimeID, name, mode, symbol, barUnix, "enter", side, orderType,
		price, 0, stopLoss, takeProfit, reason, confirmTTL, telegramChatID, false, seq)
}

func (s *ControlService) insertSignal(
	ctx context.Context, runtimeID uuid.UUID, name, mode, symbol string, barUnix int64,
	action, side, orderType string, price, qty float64, stopLoss, takeProfit *float64,
	reason string, confirmTTL int, telegramChatID *int64, autoConfirm bool, seq int,
) {
	var userID uuid.UUID
	_ = s.pool.QueryRow(ctx, `SELECT user_id FROM backtestthis.strategy_runtime WHERE id=$1`, runtimeID).Scan(&userID)
	if reason == "" {
		reason = strings.ToUpper(action)
	}
	keyRaw := fmt.Sprintf("%s|%s|%d|%d|%s|%s|%s", runtimeID, symbol, barUnix, seq, action, side, orderType)
	sum := sha256.Sum256([]byte(keyRaw))
	signalKey := hex.EncodeToString(sum[:])
	expires := s.now().UTC().Add(time.Duration(confirmTTL) * time.Second)
	status := "awaiting_confirm"
	if autoConfirm {
		status = "confirmed"
	} else if mode == "autopilot" {
		status = "confirmed"
	} else if mode == "notify_only" {
		status = "skipped"
	}
	var expiresPtr *time.Time
	if status == "awaiting_confirm" {
		expiresPtr = &expires
	}
	var qtyPtr *float64
	if qty > 0 {
		q := qty
		qtyPtr = &q
	}
	var signalID uuid.UUID
	err := s.pool.QueryRow(ctx, `
		INSERT INTO backtestthis.live_signals
			(signal_key, strategy_runtime_id, user_id, symbol, bar_time, action, side, order_type,
			 reference_price, qty, stop_loss, take_profit, reason, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		ON CONFLICT (signal_key) DO NOTHING
		RETURNING id`,
		signalKey, runtimeID, userID, symbol, time.Unix(barUnix, 0).UTC(), action, side, orderType,
		price, qtyPtr, stopLoss, takeProfit, reason, status, expiresPtr).Scan(&signalID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("live signal insert failed", "error", err)
		}
		return
	}
	sig := &signalRecord{
		ID: signalID, RuntimeID: runtimeID, Symbol: symbol, Side: side, Action: action,
		OrderType: orderType, ReferencePrice: price, Qty: qtyPtr, StopLoss: stopLoss,
		TakeProfit: takeProfit, Reason: reason,
	}
	text := fmt.Sprintf("Сигнал %s — %s (%s)\nСтратегия: %s\nЦена: %.4f", strings.ToUpper(side), symbol, name, name, price)
	if stopLoss != nil {
		text += fmt.Sprintf("\nСтоп: %.4f", *stopLoss)
	}
	if takeProfit != nil {
		text += fmt.Sprintf("\nТейк: %.4f", *takeProfit)
	}
	if status == "awaiting_confirm" {
		if telegramChatID == nil {
			_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET status='rejected', error=$2, resolved_at=now() WHERE id=$1`, signalID, "Telegram не привязан")
			s.journal(ctx, "event", &runtimeID, &symbol, "Вход отклонён: привяжите Telegram для подтверждения")
			return
		}
		msgID, err := s.sendSignalMessage(ctx, *telegramChatID, signalID, text+"\nПодтвердите вход или пропустите.", true)
		if err != nil {
			slog.Warn("telegram send failed", "error", err)
		} else {
			_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.live_signals SET telegram_chat_id=$2, telegram_message_id=$3 WHERE id=$1`, signalID, *telegramChatID, msgID)
		}
		_, _ = s.pool.Exec(ctx, `UPDATE backtestthis.strategy_runtime SET requires_manual=true, updated_at=now() WHERE id=$1`, runtimeID)
		s.journal(ctx, "event", &runtimeID, &symbol, "Сигнал на вход отправлен на подтверждение в Telegram")
		return
	}
	if mode == "notify_only" && !autoConfirm {
		if telegramChatID != nil {
			_, _ = s.sendSignalMessage(ctx, *telegramChatID, signalID, text+" (режим только уведомления)", false)
		}
		s.journal(ctx, "event", &runtimeID, &symbol, "Сигнал отправлен в Telegram (notify_only)")
		return
	}
	result := s.executeSignal(ctx, sig)
	if status == "confirmed" && telegramChatID != nil && (mode == "autopilot" || autoConfirm) {
		_, _ = s.sendSignalMessage(ctx, *telegramChatID, signalID, text+"\n"+result, false)
	}
}

func (s *ControlService) expireSignals(ctx context.Context) {
	rows, err := s.pool.Query(ctx, `
		UPDATE backtestthis.live_signals
		SET status='expired', resolved_at=now()
		WHERE status='awaiting_confirm' AND expires_at IS NOT NULL AND expires_at < now()
		RETURNING id, strategy_runtime_id, symbol, side, telegram_chat_id, telegram_message_id`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, runtimeID uuid.UUID
		var symbol, side string
		var chatID, msgID *int64
		if err := rows.Scan(&id, &runtimeID, &symbol, &side, &chatID, &msgID); err != nil {
			continue
		}
		s.clearRequiresManual(ctx, runtimeID)
		s.journal(ctx, "event", &runtimeID, &symbol, fmt.Sprintf("Срок подтверждения %s %s истёк", side, symbol))
		if chatID != nil && msgID != nil {
			s.editSignalMessage(ctx, *chatID, *msgID, fmt.Sprintf("⌛ Срок подтверждения %s %s истёк", side, symbol))
		}
	}
}

// ---- Handlers

// ControlHandlers serves live-control and Telegram routes.
type ControlHandlers struct {
	Svc *ControlService
}

func controlFail(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		web.Error(w, http.StatusUnprocessableEntity, validation.Detail)
	case errors.Is(err, ErrNotFound):
		web.Error(w, http.StatusNotFound, "Не найдено")
	case errors.Is(err, ErrUnauthorized):
		web.Error(w, http.StatusUnauthorized, "Неверный секрет вебхука")
	case errors.Is(err, ErrWebhookNotConfigured):
		web.Error(w, http.StatusServiceUnavailable, "TELEGRAM_WEBHOOK_SECRET не задан, вебхук отключён")
	default:
		slog.Error("live control failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

// StartLive handles POST /api/StartLiveStrategy.
func (h *ControlHandlers) StartLive(w http.ResponseWriter, r *http.Request) {
	var in StartLiveInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	card, err := h.Svc.StartLive(r.Context(), actor, in)
	if err != nil {
		controlFail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, card)
}

// StopLive handles POST /api/StopLiveStrategy.
func (h *ControlHandlers) StopLive(w http.ResponseWriter, r *http.Request) {
	var in struct {
		StrategyID uuid.UUID `json:"strategy_id"`
	}
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	card, err := h.Svc.StopLive(r.Context(), actor, in.StrategyID)
	if err != nil {
		controlFail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, card)
}

// UpdateMode handles POST /api/UpdateLiveStrategyMode.
func (h *ControlHandlers) UpdateMode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		StrategyID    uuid.UUID `json:"strategy_id"`
		ExecutionMode string    `json:"execution_mode"`
	}
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	card, err := h.Svc.UpdateMode(r.Context(), actor, in.StrategyID, in.ExecutionMode)
	if err != nil {
		controlFail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, card)
}

// TelegramLink handles POST /api/TelegramLink.
func (h *ControlHandlers) TelegramLink(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	out, err := h.Svc.TelegramLink(r.Context(), actor)
	if err != nil {
		controlFail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, out)
}

// ConfirmSignal handles POST /api/ConfirmLiveSignal for manual approval.
func (h *ControlHandlers) ConfirmSignal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SignalID uuid.UUID `json:"signal_id"`
		Action   string    `json:"action"`
	}
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	if err := h.Svc.DecideSignal(r.Context(), &actor.User.ID, nil, in.SignalID, in.Action); err != nil {
		controlFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// TelegramWebhook handles POST /api/TelegramWebhook.
func (h *ControlHandlers) TelegramWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if err := h.Svc.TelegramWebhook(r.Context(), r.Header.Get("X-Telegram-Bot-Api-Secret-Token"), body); err != nil {
		controlFail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
