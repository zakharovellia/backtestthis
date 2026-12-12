package providers

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/trading_helper/streamer/internal/vault"
)

// testSchemaSQL повторяет минимально нужные колонки таблиц 001, 003, 004, 006.
const testSchemaSQL = `
CREATE TABLE providers (
    code text PRIMARY KEY,
    name text NOT NULL
);
CREATE TABLE provider_endpoints (
    provider_code text    NOT NULL,
    channel       text    NOT NULL,
    protocol      text    NOT NULL,
    url           text    NOT NULL,
    is_active     boolean NOT NULL DEFAULT true,
    PRIMARY KEY (provider_code, channel)
);
CREATE TABLE provider_exchanges (
    exchange_code text     NOT NULL,
    channel       text     NOT NULL,
    provider_code text     NOT NULL,
    priority      smallint NOT NULL,
    PRIMARY KEY (exchange_code, channel, provider_code)
);
CREATE TABLE provider_connections (
    id            uuid PRIMARY KEY,
    user_id       uuid,
    provider_code text NOT NULL,
    label         text NOT NULL,
    settings      jsonb NOT NULL DEFAULT '{}'::jsonb,
    is_active     boolean NOT NULL DEFAULT true
);
CREATE TABLE provider_connection_secrets (
    connection_id uuid     NOT NULL,
    field_key     text     NOT NULL,
    key_version   smallint NOT NULL,
    nonce         bytea    NOT NULL,
    ciphertext    bytea    NOT NULL,
    PRIMARY KEY (connection_id, field_key)
);
CREATE TABLE symbols (
    id            uuid PRIMARY KEY,
    exchange_code text    NOT NULL,
    symbol        text    NOT NULL,
    is_active     boolean NOT NULL DEFAULT true
);
CREATE TABLE symbol_provider_mappings (
    symbol_id       uuid NOT NULL,
    provider_code   text NOT NULL,
    external_symbol text NOT NULL,
    external_market text,
    valid_from      date,
    valid_to        date,
    is_active       boolean NOT NULL DEFAULT true
);
CREATE TABLE quotes (
    symbol_id  uuid        NOT NULL,
    "interval" varchar(10) NOT NULL,
    datetime   timestamptz NOT NULL,
    PRIMARY KEY (symbol_id, "interval", datetime)
);
`

const testDataSQL = `
INSERT INTO providers (code, name) VALUES
    ('finam', 'Finam'),
    ('hyperliquid', 'Hyperliquid'),
    ('bybit', 'Bybit'),
    ('bybit_old', 'Bybit Old'),
    ('tradingview', 'TradingView');

INSERT INTO provider_endpoints (provider_code, channel, protocol, url, is_active) VALUES
    ('finam', 'quotes', 'ws', 'wss://api.finam.ru/ws', true),
    ('finam', 'history', 'rest', 'https://api.finam.ru', true),
    ('hyperliquid', 'quotes', 'ws', 'wss://api.hyperliquid.xyz/ws', true),
    ('hyperliquid', 'history', 'rest', 'https://api.hyperliquid.xyz/info', true),
    ('bybit', 'quotes', 'ws', 'wss://stream.bybit.com/v5/public/linear', true),
    ('bybit', 'history', 'rest', 'https://api.bybit.com', true),
    ('bybit_old', 'quotes', 'ws', 'wss://old.bybit.example/ws', false),
    ('tradingview', 'history', 'ws', 'wss://data.tradingview.com/socket.io/websocket', true);

INSERT INTO provider_exchanges (exchange_code, channel, provider_code, priority) VALUES
    ('MOEX', 'quotes', 'finam', 100),
    ('MOEX', 'history', 'tradingview', 100),
    ('NYSE', 'quotes', 'finam', 100),
    ('HYPERLIQUID', 'quotes', 'hyperliquid', 100),
    ('BYBIT', 'quotes', 'bybit_old', 50),
    ('BYBIT', 'quotes', 'bybit', 100);

INSERT INTO symbols (id, exchange_code, symbol, is_active) VALUES
    ('aaaaaaaa-0000-0000-0000-000000000001', 'MOEX', 'SBER', true),
    ('aaaaaaaa-0000-0000-0000-000000000002', 'MOEX', 'GAZP', true),
    ('aaaaaaaa-0000-0000-0000-000000000003', 'HYPERLIQUID', 'BTCUSDT', true),
    ('aaaaaaaa-0000-0000-0000-000000000004', 'NASDAQ', 'AAPL', true),
    ('aaaaaaaa-0000-0000-0000-000000000005', 'MOEX', 'VTBR', false);

INSERT INTO symbol_provider_mappings (symbol_id, provider_code, external_symbol, external_market, valid_from, valid_to, is_active) VALUES
    ('aaaaaaaa-0000-0000-0000-000000000001', 'finam', 'SBER', 'MOEX', NULL, NULL, true),
    ('aaaaaaaa-0000-0000-0000-000000000002', 'tradingview', 'GAZP', 'MOEX', NULL, NULL, true),
    ('aaaaaaaa-0000-0000-0000-000000000003', 'hyperliquid', 'BTC', 'perp', NULL, NULL, true),
    ('aaaaaaaa-0000-0000-0000-000000000004', 'finam', 'AAPL', 'NASDAQ', NULL, NULL, true),
    ('aaaaaaaa-0000-0000-0000-000000000005', 'finam', 'VTBR', 'MOEX', NULL, NULL, true);

INSERT INTO quotes (symbol_id, "interval", datetime) VALUES
    ('aaaaaaaa-0000-0000-0000-000000000001', '1min', '2026-12-03T09:59:00Z'),
    ('aaaaaaaa-0000-0000-0000-000000000001', '1D', '2026-12-03T23:00:00Z');
`

var testFinamConnectionID = uuid.MustParse("11111111-1111-1111-1111-111111111111")

type testEnv struct {
	pool  *pgxpool.Pool
	vault *vault.Vault
}

// setupTestEnv поднимает временную схему в BT_TEST_DATABASE_URL с фикстурами
// каталога и служебным подключением finam.
func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()
	databaseURL := os.Getenv("BT_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("BT_TEST_DATABASE_URL не задан")
	}
	ctx := context.Background()
	schema := "streamer_test_" + randHex(t)

	admin, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	})
	for _, statement := range []string{"SET search_path TO " + schema, testSchemaSQL, testDataSQL} {
		if _, err := admin.Exec(ctx, statement); err != nil {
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
	if _, err := admin.Exec(ctx,
		`INSERT INTO provider_connections (id, user_id, provider_code, label, settings, is_active)
		 VALUES ($1, NULL, 'finam', 'Finam служебное', '{"profile":"prod"}', true)`,
		testFinamConnectionID); err != nil {
		t.Fatal(err)
	}
	for fieldKey, value := range map[string]string{"token": "tok-123", "account": "acc-1"} {
		nonce, ciphertext := sealSecret(t, key, testFinamConnectionID, fieldKey, value)
		if _, err := admin.Exec(ctx,
			`INSERT INTO provider_connection_secrets (connection_id, field_key, key_version, nonce, ciphertext)
			 VALUES ($1, $2, 1, $3, $4)`,
			testFinamConnectionID, fieldKey, nonce, ciphertext); err != nil {
			t.Fatal(err)
		}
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
	return &testEnv{pool: pool, vault: secrets}
}

func randHex(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 4)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(raw)
}

func sealSecret(t *testing.T, key []byte, connectionID uuid.UUID, fieldKey, value string) ([]byte, []byte) {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	aad := make([]byte, 0, len(connectionID)+len(fieldKey))
	aad = append(aad, connectionID[:]...)
	aad = append(aad, fieldKey...)
	return nonce, aead.Seal(nil, nonce, []byte(value), aad)
}
