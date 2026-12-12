// Package vault расшифровывает секреты подключений провайдеров (AES-256-GCM):
// AAD — id подключения и имя поля, мастер-ключ — PROVIDER_SECRETS_KEY в base64.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// currentKeyVersion — версия ключа, которой зашифрованы секреты (как в backend).
const currentKeyVersion int16 = 1

// Vault — расшифровка секретов мастер-ключом.
type Vault struct {
	keyVersion int16
	aead       cipher.AEAD
}

// NewFromBase64 разбирает мастер-ключ (base64, ровно 32 байта).
func NewFromBase64(raw string) (*Vault, error) {
	decoded, err := base64.StdEncoding.DecodeString(raw)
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

// Open расшифровывает секрет подключения; чужой AAD или версия ключа — ошибка.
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

// aad — id подключения (16 байт uuid) и имя поля.
func aad(connectionID uuid.UUID, fieldKey string) []byte {
	result := make([]byte, 0, len(connectionID)+len(fieldKey))
	result = append(result, connectionID[:]...)
	result = append(result, fieldKey...)
	return result
}
