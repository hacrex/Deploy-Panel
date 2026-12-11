//go:build cgo

package iam

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/store"
)

// openTestDB returns a migrated SQLite database. These tests need CGO because
// the store uses mattn/go-sqlite3; CI builds with CGO_ENABLED=1.
func openTestDB(t *testing.T) *sql.DB {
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

func TestDBStoreBootstrapAndLogin(t *testing.T) {
	db := openTestDB(t)
	svc := New(NewDBStore(db), 5, time.Minute)

	u, team, err := svc.Bootstrap(context.Background(), "Acme", "owner@example.com", "longpassword")
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}

	ses, _, err := svc.Login(context.Background(), "owner@example.com", "longpassword", "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	_, ms, err := svc.Me(context.Background(), ses)
	if err != nil {
		t.Fatalf("me: %v", err)
	}
	if len(ms) != 1 || ms[0].TeamID != team.ID || ms[0].Role != "owner" {
		t.Errorf("memberships = %+v, want owner of %s", ms, team.ID)
	}
	if _, _, err := svc.Bootstrap(context.Background(), "Other", "x@example.com", "longpassword"); err != ErrAlreadyInitialized {
		t.Errorf("second bootstrap: %v", err)
	}
	_ = u
}

// TestDBStoreAPITokenNullableColumns covers the regression where an empty team
// id or expiry was stored as "" instead of NULL, breaking the foreign key and
// the RFC3339 parse on read.
func TestDBStoreAPITokenNullableColumns(t *testing.T) {
	db := openTestDB(t)
	svc := New(NewDBStore(db), 5, time.Minute)

	u, team, err := svc.Bootstrap(context.Background(), "Acme", "owner@example.com", "longpassword")
	if err != nil {
		t.Fatal(err)
	}

	// No team, no expiry.
	_, plain, err := svc.IssueAPIToken(context.Background(), u.ID, "", "no-team", `[]`, nil)
	if err != nil {
		t.Fatalf("issue without team/expiry: %v", err)
	}
	got, err := svc.ValidateAPIToken(context.Background(), HashToken(plain))
	if err != nil {
		t.Fatalf("validate without team/expiry: %v", err)
	}
	if got.TeamID != "" || got.ExpiresAt != nil {
		t.Errorf("token = %+v, want empty team and nil expiry", got)
	}

	// With team and expiry.
	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	_, plain2, err := svc.IssueAPIToken(context.Background(), u.ID, team.ID, "with-team", `["sites:read"]`, &expires)
	if err != nil {
		t.Fatalf("issue with team/expiry: %v", err)
	}
	got2, err := svc.ValidateAPIToken(context.Background(), HashToken(plain2))
	if err != nil {
		t.Fatalf("validate with team/expiry: %v", err)
	}
	if got2.TeamID != team.ID || got2.ExpiresAt == nil || !got2.ExpiresAt.Equal(expires) {
		t.Errorf("token = %+v, want team %s and expiry %s", got2, team.ID, expires)
	}
}
