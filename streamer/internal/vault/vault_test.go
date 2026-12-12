package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/google/uuid"
)

func testKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return key
}

// seal повторяет формат backend: AES-256-GCM, AAD = id подключения || имя поля.
func seal(t *testing.T, key []byte, connectionID uuid.UUID, fieldKey, value string) ([]byte, []byte) {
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
	return nonce, aead.Seal(nil, nonce, []byte(value), aad(connectionID, fieldKey))
}

func TestOpenRoundTrip(t *testing.T) {
	key := testKey(t)
	v, err := NewFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	connectionID := uuid.New()
	nonce, ciphertext := seal(t, key, connectionID, "token", "secret-value")

	value, err := v.Open(connectionID, "token", currentKeyVersion, nonce, ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	if value != "secret-value" {
		t.Fatalf("значение: %q", value)
	}
}

func TestOpenRejectsForeignScope(t *testing.T) {
	key := testKey(t)
	v, err := NewFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	connectionID := uuid.New()
	nonce, ciphertext := seal(t, key, connectionID, "token", "secret-value")

	if _, err := v.Open(uuid.New(), "token", currentKeyVersion, nonce, ciphertext); err == nil {
		t.Fatal("чужое подключение")
	}
	if _, err := v.Open(connectionID, "other", currentKeyVersion, nonce, ciphertext); err == nil {
		t.Fatal("чужое поле")
	}
}

func TestOpenRejectsUnknownKeyVersion(t *testing.T) {
	key := testKey(t)
	v, err := NewFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	connectionID := uuid.New()
	nonce, ciphertext := seal(t, key, connectionID, "token", "secret-value")

	if _, err := v.Open(connectionID, "token", currentKeyVersion+1, nonce, ciphertext); err == nil {
		t.Fatal("неизвестная версия ключа")
	}
}

func TestNewFromBase64RejectsBadKey(t *testing.T) {
	if _, err := NewFromBase64("not-base64!"); err == nil {
		t.Fatal("не base64")
	}
	short := base64.StdEncoding.EncodeToString(make([]byte, 16))
	if _, err := NewFromBase64(short); err == nil {
		t.Fatal("короткий ключ")
	}
}
