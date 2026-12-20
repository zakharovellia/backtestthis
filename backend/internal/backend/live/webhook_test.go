package live

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

const webhookSecret = "webhook-secret-0123456789"

// webhookService builds a ControlService with the given bot settings and
// no pool, redis, or runtime: the secret check runs before any of them.
// The Telegram API points at a local stub so a passing update never
// leaves the process.
func webhookService(t *testing.T, secret string) *ControlService {
	t.Helper()
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	t.Cleanup(stub.Close)
	return NewControl(ControlConfig{Telegram: TelegramConfig{
		Token: "bot-token", WebhookSecret: secret, APIBase: stub.URL,
	}})
}

// startUpdate is the /start update the webhook links a chat with.
var startUpdate = []byte(`{"message":{"message_id":1,"text":"/start abc","chat":{"id":42,"username":"trader"}}}`)

func TestTelegramWebhookFailsClosedWithoutSecret(t *testing.T) {
	svc := webhookService(t, "")
	for _, header := range []string{"", "anything", webhookSecret} {
		err := svc.TelegramWebhook(context.Background(), header, startUpdate)
		if !errors.Is(err, ErrWebhookNotConfigured) {
			t.Fatalf("unconfigured secret with header %q err %v, want ErrWebhookNotConfigured", header, err)
		}
	}
}

func TestTelegramWebhookSecretCheck(t *testing.T) {
	svc := webhookService(t, webhookSecret)
	for _, header := range []string{"", "wrong", webhookSecret + "x", webhookSecret[:len(webhookSecret)-1]} {
		if err := svc.TelegramWebhook(context.Background(), header, startUpdate); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("header %q err %v, want ErrUnauthorized", header, err)
		}
	}
	// A matching secret passes the check and reaches the body handling.
	// Without redis the /start flow answers the user instead of linking.
	if err := svc.TelegramWebhook(context.Background(), webhookSecret, startUpdate); err != nil {
		t.Fatalf("matching secret err %v, want nil", err)
	}
	if err := svc.TelegramWebhook(context.Background(), webhookSecret, []byte(`{"message":{"text":"hello"}}`)); err != nil {
		t.Fatalf("non-start update err %v, want nil", err)
	}
}

func TestTelegramWebhookHandlerStatuses(t *testing.T) {
	post := func(svc *ControlService, header string) *httptest.ResponseRecorder {
		handlers := &ControlHandlers{Svc: svc}
		req := httptest.NewRequest(http.MethodPost, "/api/TelegramWebhook", nil)
		if header != "" {
			req.Header.Set("X-Telegram-Bot-Api-Secret-Token", header)
		}
		rec := httptest.NewRecorder()
		handlers.TelegramWebhook(rec, req)
		return rec
	}

	cases := []struct {
		name   string
		secret string
		header string
		status int
	}{
		{"unconfigured secret fails closed", "", webhookSecret, http.StatusServiceUnavailable},
		{"unconfigured secret without a header", "", "", http.StatusServiceUnavailable},
		{"missing header", webhookSecret, "", http.StatusUnauthorized},
		{"wrong header", webhookSecret, "wrong", http.StatusUnauthorized},
		{"matching header", webhookSecret, webhookSecret, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if rec := post(webhookService(t, tc.secret), tc.header); rec.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
		})
	}
}
