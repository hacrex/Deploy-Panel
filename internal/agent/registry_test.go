//go:build cgo

package agent

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/store"
)

// openTestDB returns a migrated SQLite database. These tests need CGO because
// the store uses mattn/go-sqlite3; CI builds with CGO_ENABLED=1.
func openAgentTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "dpd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := store.Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestRegistryEnrollAndGetNode(t *testing.T) {
	db := openAgentTestDB(t)
	store := NewDBStore(db)
	reg := NewRegistry(store)
	signer := NewSigner()

	ctx := context.Background()

	node, certPEM, err := reg.Enroll(ctx, "tok1234567", "node-1", "", NodeInfo{
		Arch:     "amd64",
		AgentVer: "0.0.0-dev",
	})
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	if node.ID == "" || certPEM == "" {
		t.Fatalf("enroll returned incomplete: %+v, cert=%q", node, certPEM)
	}
	if len(signer.PublicKey()) != ed25519.PublicKeySize {
		t.Errorf("signer pubkey len = %d, want %d", len(signer.PublicKey()), ed25519.PublicKeySize)
	}

	got, err := reg.GetNode(ctx, node.ID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if got.Name != "node-1" || got.Status != "pending" {
		t.Errorf("node = %+v, want name=node-1 status=pending", got)
	}

	// Re-enroll same name should fail.
	if _, _, err := reg.Enroll(ctx, "tok1234567", "node-1", "", NodeInfo{}); err != ErrNodeExists {
		t.Errorf("duplicate enroll: want ErrNodeExists, got %v", err)
	}

	// Heartbeat should mark online.
	if err := reg.Heartbeat(ctx, node.ID, time.Now().UTC()); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	got, err = reg.GetNode(ctx, node.ID)
	if err != nil {
		t.Fatalf("get node after heartbeat: %v", err)
	}
	if got.Status != "online" {
		t.Errorf("status = %q, want online", got.Status)
	}
}

func TestRegistryJobSigning(t *testing.T) {
	signer := NewSigner()
	sig, err := signer.SignJob("job1", "site.apply", "site1", 1, []byte(`{"image":"nginx"}`), time.Now().UnixMilli()+3600000)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if !signer.VerifyJob("job1", "site.apply", "site1", 1, []byte(`{"image":"nginx"}`), sig, time.Now().UnixMilli()+3600000) {
		t.Error("verify: valid signature rejected")
	}
	if signer.VerifyJob("job1", "site.apply", "site1", 1, []byte(`{"image":"evil"}`), sig, time.Now().UnixMilli()+3600000) {
		t.Error("verify: tampered payload accepted")
	}
}
