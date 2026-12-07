package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "secret.key")
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte('a' + i%26)
	}
	if err := os.WriteFile(keyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(keyFile)
	if err != nil {
		t.Fatal(err)
	}

	plain := "super-secret-value"
	enc, err := s.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if enc == plain {
		t.Error("encrypted value should differ from plaintext")
	}
	if !strings.HasPrefix(enc, "v1:") {
		t.Errorf("encrypted value should have v1: prefix, got %q", enc)
	}

	dec, err := s.Decrypt(enc)
	if err != nil {
		t.Fatal(err)
	}
	if dec != plain {
		t.Errorf("decrypted = %q, want %q", dec, plain)
	}
}

func TestEncryptMapDecryptMap(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "secret.key")
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte('z' - i%26)
	}
	if err := os.WriteFile(keyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(keyFile)
	if err != nil {
		t.Fatal(err)
	}

	secrets := map[string]string{"DB_PASSWORD": "s3cr3t", "API_KEY": "key-123"}
	enc, err := s.EncryptMap(secrets)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range enc {
		if v == secrets[k] {
			t.Errorf("key %q should be encrypted", k)
		}
	}
	dec, err := s.DecryptMap(enc)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range secrets {
		if dec[k] != v {
			t.Errorf("key %q: decrypted = %q, want %q", k, dec[k], v)
		}
	}
}

func TestPlaintextPassthrough(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "secret.key")
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte('k')
	}
	if err := os.WriteFile(keyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(keyFile)
	if err != nil {
		t.Fatal(err)
	}

	// Values without v1: prefix are returned unchanged.
	dec, err := s.Decrypt("plain-value")
	if err != nil {
		t.Fatal(err)
	}
	if dec != "plain-value" {
		t.Errorf("plaintext passthrough failed: %q", dec)
	}
}

func TestNoKey(t *testing.T) {
	s, err := New("")
	if err == nil {
		t.Error("expected error for empty key file")
	}
	_ = s
}

func TestShortKey(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(keyFile, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := New(keyFile)
	if err == nil {
		t.Error("expected error for short key")
	}
}
