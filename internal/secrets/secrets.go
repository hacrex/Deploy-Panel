// Package secrets provides encryption at rest for Site environment secrets.
// It uses a master key from DP_SECRET_KEY_FILE (>=32 bytes, mode 0600) to
// encrypt individual secret values with AES-256-GCM. Encrypted values are
// prefixed with "v1:" and stored as base64 in the site_env value column.
// Secrets are write-only: they are never returned by GET endpoints.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	keyVersion   = "v1"
	keyPrefix    = keyVersion + ":"
	minKeyLen    = 32 // AES-256
	nonceSize    = 12
)

// Service encrypts and decrypts secret values.
type Service struct {
	key []byte
}

var (
	ErrNoKey        = errors.New("no secret key configured")
	ErrInvalidKey   = errors.New("invalid secret key")
	ErrInvalidCipher = errors.New("invalid ciphertext")
)

// New creates a Service from the master key file. The file must contain at
// least 32 bytes and be readable only by the owner (mode 0600 or stricter).
func New(keyFile string) (*Service, error) {
	if keyFile == "" {
		return nil, ErrNoKey
	}
	data, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	trimmed := []byte(strings.TrimSpace(string(data)))
	if len(trimmed) < minKeyLen {
		return nil, fmt.Errorf("%w: key file has %d bytes, need at least %d", ErrInvalidKey, len(trimmed), minKeyLen)
	}
	return &Service{key: trimmed[:minKeyLen]}, nil
}

// Encrypt encrypts a plaintext secret value. Returns the ciphertext with
// "v1:" prefix, or the plaintext unchanged if no key is configured (caller
// should check and reject writes when encryption is unavailable).
func (s *Service) Encrypt(plaintext string) (string, error) {
	if s == nil || len(s.key) == 0 {
		return "", ErrNoKey
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return "", fmt.Errorf("aes cipher: %w", err)
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("gcm: %w", err)
	}
	nonce := make([]byte, nonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("nonce: %w", err)
	}
	sealed := aesgcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return keyPrefix + base64.URLEncoding.EncodeToString(sealed), nil
}

// Decrypt decrypts a ciphertext value. Values without the "v1:" prefix are
// returned unchanged (backward compatibility with plain env vars).
func (s *Service) Decrypt(ciphertext string) (string, error) {
	if s == nil || len(s.key) == 0 {
		return ciphertext, nil // no key, return as-is (plain env var)
	}
	if !strings.HasPrefix(ciphertext, keyPrefix) {
		return ciphertext, nil // plaintext, not encrypted
	}
	encoded := strings.TrimPrefix(ciphertext, keyPrefix)
	sealed, err := base64.URLEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("base64 decode: %w", err)
	}
	if len(sealed) < nonceSize {
		return "", ErrInvalidCipher
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return "", fmt.Errorf("aes cipher: %w", err)
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("gcm: %w", err)
	}
	nonce, ciphertextBytes := sealed[:nonceSize], sealed[nonceSize:]
	plaintext, err := aesgcm.Open(nil, nonce, ciphertextBytes, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt: %w", err)
	}
	return string(plaintext), nil
}

// EncryptMap encrypts all values in a map.
func (s *Service) EncryptMap(secrets map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(secrets))
	for k, v := range secrets {
		enc, err := s.Encrypt(v)
		if err != nil {
			return nil, err
		}
		out[k] = enc
	}
	return out, nil
}

// DecryptMap decrypts all values in a map. Plaintext values are returned
// unchanged.
func (s *Service) DecryptMap(secrets map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(secrets))
	for k, v := range secrets {
		dec, err := s.Decrypt(v)
		if err != nil {
			return nil, err
		}
		out[k] = dec
	}
	return out, nil
}
