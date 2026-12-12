//go:build cgo

package audit

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hacrex/Deploy-Panel/internal/store"
)

func openAuditTestDB(t *testing.T) *sql.DB {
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

func TestInsertRedactsSecretDetailKeys(t *testing.T) {
	db := openAuditTestDB(t)
	svc := New(NewDBStore(db))
	ctx := context.Background()

	if err := svc.Record(ctx, db, Entry{
		TeamID:     "t1",
		ActorType:  "user",
		ActorID:    "u1",
		Action:     "site.create",
		TargetType: "site",
		TargetID:   "s1",
		IP:         "127.0.0.1",
		Detail: map[string]any{
			"slug":          "app",
			"name":          "App",
			"db_password":   "hunter2",
			"api_key":       "sk-live-123",
			"notes":         "visible",
		},
	}); err != nil {
		t.Fatalf("record: %v", err)
	}

	var detail string
	if err := db.QueryRowContext(ctx, `SELECT detail FROM audit_log WHERE action='site.create'`).Scan(&detail); err != nil {
		t.Fatalf("read audit row: %v", err)
	}
	if strings.Contains(detail, "hunter2") || strings.Contains(detail, "sk-live-123") {
		t.Errorf("secret values leaked into audit detail: %s", detail)
	}
	if !strings.Contains(detail, `"db_password":"REDACTED"`) || !strings.Contains(detail, `"api_key":"REDACTED"`) {
		t.Errorf("secret keys not redacted: %s", detail)
	}
	if !strings.Contains(detail, `"slug":"app"`) || !strings.Contains(detail, `"notes":"visible"`) {
		t.Errorf("non-secret detail lost: %s", detail)
	}
}

func TestInsertRecordsAllColumns(t *testing.T) {
	db := openAuditTestDB(t)
	svc := New(NewDBStore(db))
	ctx := context.Background()

	if err := svc.Record(ctx, db, Entry{
		TeamID:     "t1",
		ActorType:  "token",
		ActorID:    "tk1",
		Action:     "site.delete",
		TargetType: "site",
		TargetID:   "s1",
		IP:         "10.0.0.5",
		Detail:     map[string]any{"slug": "app"},
	}); err != nil {
		t.Fatalf("record: %v", err)
	}

	var (
		id, at, teamID, actorType, actorID, action, targetType, targetID, ip, detail string
	)
	if err := db.QueryRowContext(ctx,
		`SELECT id, at, team_id, actor_type, actor_id, action, target_type, target_id, ip, detail FROM audit_log LIMIT 1`,
	).Scan(&id, &at, &teamID, &actorType, &actorID, &action, &targetType, &targetID, &ip, &detail); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if id == "" || at == "" {
		t.Errorf("id/at not populated: %q/%q", id, at)
	}
	if teamID != "t1" || actorType != "token" || actorID != "tk1" || action != "site.delete" ||
		targetType != "site" || targetID != "s1" || ip != "10.0.0.5" {
		t.Errorf("row = %q %q %q %q %q %q %q %q %q", id, at, teamID, actorType, actorID, action, targetType, targetID, ip)
	}
}

func TestDetailDefaultsToEmptyObject(t *testing.T) {
	db := openAuditTestDB(t)
	svc := New(NewDBStore(db))
	ctx := context.Background()

	if err := svc.Record(ctx, db, Entry{Action: "site.create", ActorType: "system"}); err != nil {
		t.Fatalf("record: %v", err)
	}
	var detail string
	if err := db.QueryRowContext(ctx, `SELECT detail FROM audit_log`).Scan(&detail); err != nil {
		t.Fatalf("read: %v", err)
	}
	if detail != "{}" {
		t.Errorf("detail = %q, want {}", detail)
	}
}
