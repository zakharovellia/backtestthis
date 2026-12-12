// Package vault encrypts provider connection secrets in the streamer's
// format: AES-256-GCM, AAD binding each ciphertext to its connection and
// field, key version stored alongside. The streamer decrypts
// (streamer/internal/vault/vault.go); only the backend encrypts.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// currentKeyVersion is the key version backend seals with and the only
// version the streamer accepts.
const currentKeyVersion int16 = 1

// Vault seals and opens connection secrets under the master key.
type Vault struct {
	keyVersion int16
	aead       cipher.AEAD
}

// NewFromBase64 builds a Vault from the PROVIDER_SECRETS_KEY value: trimmed
// standard base64 decoding to exactly 32 bytes.
func NewFromBase64(raw string) (*Vault, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(decoded) != 32 {
		return nil, errors.New("vault: ключ секретов задан неверно")
	}
	block, err := aes.NewCipher(decoded)
	if err != nil {
		return nil, fmt.Errorf("vault: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("vault: %w", err)
	}
	return &Vault{keyVersion: currentKeyVersion, aead: aead}, nil
}

// Seal encrypts one secret field. The nonce is random and returned
// separately from the ciphertext; the GCM tag travels inside the
// ciphertext, exactly as the streamer expects.
func (v *Vault) Seal(connectionID uuid.UUID, fieldKey, plaintext string) (nonce, ciphertext []byte, keyVersion int16) {
	nonce = make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		// crypto/rand never fails on the platforms backend runs on; a
		// failure here must not produce a reusable nonce.
		panic("vault: " + err.Error())
	}
	ciphertext = v.aead.Seal(nil, nonce, []byte(plaintext), aad(connectionID, fieldKey))
	return nonce, ciphertext, v.keyVersion
}

// Open decrypts one secret field. A foreign connection id, field key, or
// key version all fail the GCM authentication or the version check.
func (v *Vault) Open(connectionID uuid.UUID, fieldKey string, keyVersion int16, nonce, ciphertext []byte) (string, error) {
	if keyVersion != v.keyVersion {
		return "", fmt.Errorf("vault: неизвестная версия ключа %d", keyVersion)
	}
	plaintext, err := v.aead.Open(nil, nonce, ciphertext, aad(connectionID, fieldKey))
	if err != nil {
		return "", errors.New("vault: секрет не расшифрован")
	}
	return string(plaintext), nil
}

// aad binds the ciphertext to the connection id (16 raw UUID bytes)
// followed by the field key bytes, with no separator.
func aad(connectionID uuid.UUID, fieldKey string) []byte {
	result := make([]byte, 0, len(connectionID)+len(fieldKey))
	result = append(result, connectionID[:]...)
	result = append(result, fieldKey...)
	return result
}
