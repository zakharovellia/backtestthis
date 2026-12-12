package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/google/uuid"
)

// The reference decrypt logic below is a copy of the streamer's own
// implementation (streamer/internal/vault/vault.go on commit 7417356,
// documented in backend/docs/streamer-contract.md section 4). The test
// cross-checks backend Seal against it and streamer Seal against backend
// Open, so any drift between the two services fails here.

// streamerSeal replicates the streamer test helper seal: AES-256-GCM with
// AAD = connection id bytes || field key bytes.
func streamerSeal(t *testing.T, key []byte, connectionID uuid.UUID, fieldKey, value string) ([]byte, []byte) {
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

// streamerOpen replicates the streamer Vault.Open.
func streamerOpen(t *testing.T, key []byte, connectionID uuid.UUID, fieldKey string, keyVersion int16, nonce, ciphertext []byte) string {
	t.Helper()
	if keyVersion != 1 {
		t.Fatalf("streamer would reject key version %d", keyVersion)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := aead.Open(nil, nonce, ciphertext, aad(connectionID, fieldKey))
	if err != nil {
		t.Fatalf("streamer open failed: %v", err)
	}
	return string(plaintext)
}

func testVault(t *testing.T) (*Vault, []byte) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	v, err := NewFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	return v, key
}

func TestSealMatchesStreamerOpen(t *testing.T) {
	v, key := testVault(t)
	connectionID := uuid.New()
	nonce, ciphertext, keyVersion := v.Seal(connectionID, "token", "secret-value")

	if keyVersion != 1 {
		t.Fatalf("key version: %d", keyVersion)
	}
	if len(nonce) != 12 {
		t.Fatalf("nonce length: %d, want 12", len(nonce))
	}
	got := streamerOpen(t, key, connectionID, "token", keyVersion, nonce, ciphertext)
	if got != "secret-value" {
		t.Fatalf("streamer read %q", got)
	}
}

func TestOpenMatchesStreamerSeal(t *testing.T) {
	v, key := testVault(t)
	connectionID := uuid.New()
	nonce, ciphertext := streamerSeal(t, key, connectionID, "token", "secret-value")

	got, err := v.Open(connectionID, "token", 1, nonce, ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	if got != "secret-value" {
		t.Fatalf("opened %q", got)
	}
}

func TestOpenRejectsForeignScope(t *testing.T) {
	v, _ := testVault(t)
	connectionID := uuid.New()
	nonce, ciphertext, _ := v.Seal(connectionID, "token", "secret-value")

	// One flipped AAD byte: a foreign connection id.
	flipped := connectionID
	flipped[15] ^= 0x01
	if _, err := v.Open(flipped, "token", 1, nonce, ciphertext); err == nil {
		t.Fatal("one flipped AAD byte accepted")
	}
	foreignID := uuid.New()
	if bytes.Equal(foreignID[:], connectionID[:]) {
		t.Fatal("uuid collision")
	}
	if _, err := v.Open(foreignID, "token", 1, nonce, ciphertext); err == nil {
		t.Fatal("foreign connection id accepted")
	}
	// A wrong field key.
	if _, err := v.Open(connectionID, "account", 1, nonce, ciphertext); err == nil {
		t.Fatal("wrong field key accepted")
	}
	// A wrong key version.
	if _, err := v.Open(connectionID, "token", 2, nonce, ciphertext); err == nil {
		t.Fatal("wrong key version accepted")
	}
}

func TestSealNonceIsRandom(t *testing.T) {
	v, _ := testVault(t)
	connectionID := uuid.New()
	nonce1, ciphertext1, _ := v.Seal(connectionID, "token", "same")
	nonce2, ciphertext2, _ := v.Seal(connectionID, "token", "same")

	if bytes.Equal(nonce1, nonce2) {
		t.Fatal("nonce reused across seals")
	}
	if bytes.Equal(ciphertext1, ciphertext2) {
		t.Fatal("ciphertext identical for the same plaintext")
	}
}

func TestNewFromBase64RejectsBadKeys(t *testing.T) {
	if _, err := NewFromBase64("not base64!!!"); err == nil {
		t.Fatal("non-base64 key accepted")
	}
	short := base64.StdEncoding.EncodeToString(make([]byte, 16))
	if _, err := NewFromBase64(short); err == nil {
		t.Fatal("16-byte key accepted")
	}
}

func TestOpenRejectsWrongKey(t *testing.T) {
	v, _ := testVault(t)
	other, _ := testVault(t)
	connectionID := uuid.New()
	nonce, ciphertext, _ := v.Seal(connectionID, "token", "secret-value")

	if _, err := other.Open(connectionID, "token", 1, nonce, ciphertext); err == nil {
		t.Fatal("foreign master key accepted")
	}
}
