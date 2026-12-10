//go:build cgo

package agent

import (
	"crypto/ed25519"
	"testing"
	"time"
)

func TestSignerRepro(t *testing.T) {
	signer := NewSigner()
	if len(signer.PublicKey()) != ed25519.PublicKeySize {
		t.Fatalf("bad pubkey len: %d", len(signer.PublicKey()))
	}
	sig, err := signer.SignJob("job1", "site.apply", "site1", 1, []byte(`{"image":"nginx"}`), time.Now().UnixMilli()+300000)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if !signer.VerifyJob("job1", "site.apply", "site1", 1, []byte(`{"image":"nginx"}`), sig, time.Now().UnixMilli()+300000) {
		t.Error("verify failed")
	}
}
