//go:build cgo

package site

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/hacrex/Deploy-Panel/internal/core/iam"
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

// TestDBStoreLifecycle exercises the real SQL: inserts, nullable columns,
// TEXT timestamp parsing, domains inside the create transaction and soft
// delete filtering.
func TestDBStoreLifecycle(t *testing.T) {
	db := openTestDB(t)
	user, team, err := iam.New(iam.NewDBStore(db), 5, 0).Bootstrap(
		context.Background(), "Acme", "owner@example.com", "longpassword")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(NewDBStore(db))
	ctx := context.Background()
	actor := Actor{UserID: user.ID, Roles: map[string]string{team.ID: "owner"}}

	si, err := svc.Create(ctx, actor, CreateInput{
		TeamID: team.ID, Slug: "app", Name: "App", Type: TypeContainer,
		Spec:    []byte(`{"image":"nginx:alpine","port":8080}`),
		Domains: []string{"app.example.com", "www.example.com"},
		Env:     map[string]string{"FOO": "bar"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if si.ID == "" || si.CreatedAt.IsZero() || si.UpdatedAt.IsZero() {
		t.Fatalf("create returned an incomplete Site: %+v", si)
	}

	got, err := svc.Get(ctx, actor, si.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Slug != "app" || got.TeamID != team.ID || got.State != StateDraft ||
		got.Desired != DesiredRunning || got.SpecRevision != 1 {
		t.Errorf("round trip = %+v", got)
	}
	if got.CreatedAt.Unix() != si.CreatedAt.Unix() || got.UpdatedAt.Unix() != si.UpdatedAt.Unix() {
		t.Errorf("timestamps changed: create %v/%v, read %v/%v",
			si.CreatedAt, si.UpdatedAt, got.CreatedAt, got.UpdatedAt)
	}

	ds, err := svc.Domains(ctx, actor, si.ID)
	if err != nil {
		t.Fatalf("domains: %v", err)
	}
	if len(ds) != 2 || !ds[0].IsPrimary || ds[0].Hostname != "app.example.com" || ds[1].IsPrimary {
		t.Errorf("domains = %+v", ds)
	}

	list, err := svc.List(ctx, actor, ListFilter{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].ID != si.ID {
		t.Errorf("list = %+v", list)
	}

	// The UNIQUE(team_id, slug) constraint must surface as ErrConflict.
	if _, err := svc.Create(ctx, actor, CreateInput{
		TeamID: team.ID, Slug: "app", Name: "Other", Type: TypeContainer,
		Spec: []byte(`{"image":"nginx:alpine","port":8080}`),
	}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate slug: want ErrConflict, got %v", err)
	}
	// The UNIQUE(hostname, path_prefix) constraint too.
	if _, err := svc.Create(ctx, actor, CreateInput{
		TeamID: team.ID, Slug: "other", Name: "Other", Type: TypeContainer,
		Spec:    []byte(`{"image":"nginx:alpine","port":8080}`),
		Domains: []string{"app.example.com"},
	}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate hostname: want ErrConflict, got %v", err)
	}

	// Same hostname with a different path prefix is allowed by the schema.
	if _, err := db.ExecContext(ctx,
		`INSERT INTO site_domains (id, site_id, hostname, is_primary, tls_mode, path_prefix, created_at)
		 VALUES ('d2', ?, 'app.example.com', 0, 'acme-http', '/api', '2026-01-01T00:00:00Z')`,
		si.ID); err != nil {
		t.Errorf("same hostname with another path prefix should be allowed: %v", err)
	}

	name := "Renamed"
	updated, err := svc.Update(ctx, actor, si.ID, UpdateInput{Name: &name})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Name != "Renamed" || updated.SpecRevision != 1 {
		t.Errorf("update = %+v", updated)
	}

	if err := svc.Delete(ctx, actor, si.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := svc.Get(ctx, actor, si.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get after delete: want ErrNotFound, got %v", err)
	}
	if list, err := svc.List(ctx, actor, ListFilter{}); err != nil || len(list) != 0 {
		t.Errorf("list after delete = %+v, %v", list, err)
	}
}
