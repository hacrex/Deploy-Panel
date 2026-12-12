// Package audit writes an append-only audit trail for mutating actions.
//
// Audit rows are written with an Execer supplied by the caller: passing the
// same *sql.Tx as the data change makes the audit row part of the same
// transaction (docs/API_CONVENTIONS.md section 8). The audit_log table is
// created by migration 0001.
//
// Detail is redacted before it is persisted: keys that look like secrets
// (password, token, key, secret, credential, ...) are replaced with "REDACTED"
// so the audit trail never becomes a secret leakage channel itself.
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/id"
)

// Execer is anything that can execute a SQL statement: *sql.DB or *sql.Tx.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Entry is one audit log row.
type Entry struct {
	TeamID     string
	ActorType  string // user | token | system | agent
	ActorID    string
	Action     string // e.g. site.create, site.delete, auth.login.fail
	TargetType string // e.g. site
	TargetID   string
	IP         string
	Detail     map[string]any // JSON-serialisable; secret-like keys are redacted
}

var secretKey = regexp.MustCompile(`(?i)(^|_)(secret|password|passwd|pwd|token|api[ _]?key|private|credential)($|_)`)

// Redact returns a copy of detail with secret-like keys replaced by "REDACTED".
func Redact(detail map[string]any) map[string]any {
	out := make(map[string]any, len(detail))
	for k, v := range detail {
		if secretKey.MatchString(k) {
			out[k] = "REDACTED"
			continue
		}
		out[k] = v
	}
	return out
}

// Store persists audit entries.
type Store interface {
	Insert(ctx context.Context, ex Execer, e Entry) error
}

// Service writes audit rows.
type Service struct {
	store Store
}

// New builds an audit Service over the given store.
func New(store Store) *Service { return &Service{store: store} }

// Record writes e to the audit log with ex. ex should be the same transaction
// as the data change it describes; nil falls back to the store's own handle.
func (s *Service) Record(ctx context.Context, ex Execer, e Entry) error {
	if e.Detail == nil {
		e.Detail = map[string]any{}
	} else {
		e.Detail = Redact(e.Detail)
	}
	return s.store.Insert(ctx, ex, e)
}

// DBStore persists entries into the audit_log table.
type DBStore struct {
	db *sql.DB
}

func NewDBStore(db *sql.DB) *DBStore { return &DBStore{db: db} }

func (s *DBStore) Insert(ctx context.Context, ex Execer, e Entry) error {
	if ex == nil {
		ex = s.db
	}
	detail, err := json.Marshal(e.Detail)
	if err != nil {
		return fmt.Errorf("marshal audit detail: %w", err)
	}
	_, err = ex.ExecContext(ctx,
		`INSERT INTO audit_log (id, at, team_id, actor_type, actor_id, action, target_type, target_id, ip, detail)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id.New(), time.Now().UTC().Format(time.RFC3339), e.TeamID, e.ActorType, e.ActorID,
		e.Action, e.TargetType, e.TargetID, e.IP, string(detail))
	return err
}
