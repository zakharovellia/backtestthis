package providers

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/streamer/internal/vault"
)

// Идентификаторы фикстур совпадают с testDataSQL через Sprintf.
const (
	sberSymbolID = "aaaaaaaa-0000-0000-0000-000000000001"
	btcSymbolID  = "aaaaaaaa-0000-0000-0000-000000000002"
	vtbrSymbolID = "aaaaaaaa-0000-0000-0000-000000000003"
	tieSymbolID  = "aaaaaaaa-0000-0000-0000-000000000004"
	dualSymbolID = "aaaaaaaa-0000-0000-0000-000000000005"
)

// testDataSQL дополняет стартовые данные sql/backend/*.sql строками, на
// которых проверяются границы боевой схемы: выключенный провайдер, приоритет
// больше int16, NULL-протокол, HTTP-адрес в ws-канале, равные приоритеты и
// несколько активных маппингов одного символа.
var testDataSQL = fmt.Sprintf(`
INSERT INTO exchanges (code, timezone, is_24_7) VALUES
    ('QUOTEOFF', 'UTC', true),
    ('PRIORITY', 'UTC', true),
    ('PROTOCOLNULL', 'UTC', true),
    ('HTTPURL', 'UTC', true),
    ('TIE', 'UTC', true),
    ('DORMANT', 'UTC', true);

INSERT INTO providers (code, name, quote_load) VALUES
    ('noquote', 'NoQuote', false),
    ('highnum', 'HighNum', true),
    ('lowprio', 'LowPrio', true),
    ('nullproto', 'NullProto', true),
    ('httpquote', 'HttpQuote', true),
    ('tiea', 'TieA', true),
    ('tieb', 'TieB', true),
    ('dormant_a', 'DormantA', true),
    ('dormant_b', 'DormantB', true);

INSERT INTO provider_endpoints (provider_code, channel, protocol, url, is_active) VALUES
    ('noquote', 'quotes', 'ws', 'wss://noquote.example/ws', true),
    ('highnum', 'quotes', 'ws', 'wss://highnum.example/ws', true),
    ('lowprio', 'quotes', 'ws', 'wss://lowprio.example/ws', true),
    ('nullproto', 'quotes', NULL, 'wss://nullproto.example/ws', true),
    ('httpquote', 'quotes', 'ws', 'https://httpquote.example/ws', true),
    ('tiea', 'quotes', 'ws', 'wss://tiea.example/ws', true),
    ('tieb', 'quotes', 'ws', 'wss://tieb.example/ws', true),
    ('dormant_a', 'quotes', 'ws', 'wss://dormant-a.example/ws', true),
    ('dormant_b', 'quotes', 'ws', 'wss://dormant-b.example/ws', true);

INSERT INTO provider_exchanges (exchange_code, channel, provider_code, priority, is_active) VALUES
    ('QUOTEOFF', 'quotes', 'noquote', 10, true),
    ('PRIORITY', 'quotes', 'highnum', 50000, true),
    ('PRIORITY', 'quotes', 'lowprio', 40000, true),
    ('PROTOCOLNULL', 'quotes', 'nullproto', 100, true),
    ('HTTPURL', 'quotes', 'httpquote', 100, true),
    ('TIE', 'quotes', 'tiea', 100, true),
    ('TIE', 'quotes', 'tieb', 100, true),
    ('DORMANT', 'quotes', 'dormant_a', 50, false),
    ('DORMANT', 'quotes', 'dormant_b', 100, true);

INSERT INTO symbols (id, exchange_code, symbol, is_active) VALUES
    ('%s', 'MOEX', 'SBER', true),
    ('%s', 'HYPERLIQUID', 'BTCUSDT', true),
    ('%s', 'MOEX', 'VTBR', false),
    ('%s', 'TIE', 'TIEUSDT', true),
    ('%s', 'MOEX', 'DUAL', true);

INSERT INTO symbol_provider_mappings (symbol_id, provider_code, external_symbol, external_market, valid_from, valid_to, is_active) VALUES
    ('%s', 'finam', 'SBER', 'MOEX', DATE '2026-01-01', NULL, true),
    ('%s', 'hyperliquid', 'BTC', 'perp', DATE '2026-01-01', NULL, true),
    ('%s', 'finam', 'VTBR', 'MOEX', DATE '2026-01-01', NULL, true),
    ('%s', 'tiea', 'TIE', 'perp', DATE '2026-01-01', NULL, true),
    ('%s', 'finam', 'DUAL_OLD', 'MOEX', DATE '2026-01-01', NULL, true),
    ('%s', 'finam', 'DUAL_NEW', 'MOEX', DATE '2026-06-01', NULL, true);

INSERT INTO quotes (symbol_id, "interval", datetime) VALUES
    ('%s', '1min', '2026-12-03T09:59:00Z'),
    ('%s', '1D', '2026-12-03T23:00:00Z'),
    ('%s', '1min', '2026-12-03T10:30:00Z');
`,
	sberSymbolID, btcSymbolID, vtbrSymbolID, tieSymbolID, dualSymbolID,
	sberSymbolID, btcSymbolID, vtbrSymbolID, tieSymbolID, dualSymbolID, dualSymbolID,
	sberSymbolID, sberSymbolID, btcSymbolID)

var testFinamConnectionID = uuid.MustParse("11111111-1111-1111-1111-111111111111")

type testEnv struct {
	pool  *pgxpool.Pool
	vault *vault.Vault
}

// testDatabaseURL читает TEST_DATABASE_URL, затем BT_TEST_DATABASE_URL и
// пропускает тест, если не задан ни один.
func testDatabaseURL(t *testing.T) string {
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

// setupTestEnv поднимает временную схему streamer_test_<rand>, накатывает в неё
// боевые миграции sql/backend/*.sql и добавляет фикстуры.
func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()
	databaseURL := testDatabaseURL(t)
	ctx := context.Background()
	schema := "streamer_test_" + randHex(t)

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
	applyMigrations(t, ctx, admin, schema)
	if _, err := admin.Exec(ctx, testDataSQL); err != nil {
		t.Fatal(err)
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	secrets, err := vault.NewFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	// settings содержит нестроковые значения: пакет не читает их и не должен
	// падать на разборе.
	if _, err := admin.Exec(ctx,
		`INSERT INTO provider_connections (id, user_id, provider_code, label, settings, is_active)
		 VALUES ($1, NULL, 'finam', 'Finam служебное', '{"retries":3,"enabled":true}', true)`,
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

// applyMigrations накатывает sql/backend/*.sql по возрастанию имени в схему
// schema, подменяя в тексте имя боевой схемы.
func applyMigrations(t *testing.T, ctx context.Context, conn *pgx.Conn, schema string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(repoRoot(t), "sql", "backend", "*.sql"))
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

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("не определён путь к тесту")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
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
