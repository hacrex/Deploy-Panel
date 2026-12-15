package site

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/deploy"
	"github.com/hacrex/Deploy-Panel/internal/id"
)

// Store is the persistence port for Sites. It mirrors the IAM store pattern:
// SQL lives here, business rules and authorization live in the service.
type Store interface {
	Create(ctx context.Context, s *Site, domains []Domain, env map[string]string, secrets map[string]string) error
	Get(ctx context.Context, id string) (*Site, error)
	List(ctx context.Context, f ListFilter) ([]Site, error)
	Update(ctx context.Context, s *Site) error
	SoftDelete(ctx context.Context, id string, at time.Time) error
	Domains(ctx context.Context, siteID string) ([]Domain, error)
	AddDomain(ctx context.Context, siteID string, d Domain) error
	RemoveDomain(ctx context.Context, siteID, domainID string) error
	SetPrimaryDomain(ctx context.Context, siteID, domainID string) error
	ListDeployments(ctx context.Context, siteID string, limit int, cursor string) ([]deploy.Deployment, error)
	// Git sources (one per Site). Webhook secrets are write-only.
	CreateGitSource(ctx context.Context, gs *GitSource) error
	ListGitSources(ctx context.Context, siteID string) ([]GitSource, error)
	GitSourceSecret(ctx context.Context, siteID, provider string) (string, error)
	// RecordWebhookDelivery persists one inbound webhook delivery attempt.
	RecordWebhookDelivery(ctx context.Context, siteID, provider, event, deliveryID string, statusCode int, errMsg string, durationMs int64) error
	// Volumes. Attach/Detach validate the volume exists; v0.1 does not persist
	// an attached flag (site_volumes has none) — the agent materializes mounts
	// at site.apply and via volume.mount/volume.unmount jobs.
	CreateVolume(ctx context.Context, siteID string, v Volume) (*Volume, error)
	ListVolumes(ctx context.Context, siteID string) ([]Volume, error)
	RemoveVolume(ctx context.Context, siteID, volumeID string) error
	AttachVolume(ctx context.Context, siteID, volumeID string) error
	DetachVolume(ctx context.Context, siteID, volumeID string) error
}

var (
	// ErrNotFound is returned when no live Site matches the lookup.
	ErrNotFound = errors.New("site not found")
	// ErrConflict is returned when a slug or hostname is already taken.
	ErrConflict = errors.New("site conflicts with an existing record")
)

// ListFilter narrows a Site list. TeamIDs is required and is intersected with
// the caller's readable memberships by the service.
type ListFilter struct {
	TeamIDs []string
	Type    Type
	State   State
	Limit   int
	Cursor  string // last id of the previous page
}

// DBStore implements Store over *sql.DB.
type DBStore struct{ db *sql.DB }

func NewDBStore(db *sql.DB) *DBStore { return &DBStore{db: db} }

const siteColumns = `id, team_id, node_id, parent_site_id, slug, name, type, state, desired_state,
	spec, spec_revision, limits, system_user, system_uid, created_by, created_at, updated_at, deleted_at`

func (s *DBStore) Create(ctx context.Context, si *Site, domains []Domain, env map[string]string, secrets map[string]string) error {
	if si.ID == "" {
		si.ID = id.New()
	}
	now := time.Now().UTC()
	if si.CreatedAt.IsZero() {
		si.CreatedAt = now
	}
	if si.UpdatedAt.IsZero() {
		si.UpdatedAt = now
	}
	spec := si.Spec
	if len(spec) == 0 {
		spec = json.RawMessage(`{}`)
	}
	limits, err := json.Marshal(si.Limits)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO sites (id, team_id, node_id, parent_site_id, slug, name, type, state, desired_state,
			spec, spec_revision, limits, system_user, system_uid, created_by, created_at, updated_at, deleted_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)`,
		si.ID, si.TeamID, nullable(si.NodeID), nullable(si.ParentSiteID), si.Slug, si.Name,
		string(si.Type), string(si.State), string(si.Desired), string(spec), si.SpecRevision, string(limits),
		nullable(si.SystemUser), nullableInt(si.SystemUID), nullable(si.CreatedBy), fmtTime(si.CreatedAt), fmtTime(si.UpdatedAt))
	if err != nil {
		if isUnique(err) {
			return ErrConflict
		}
		return err
	}
	for i := range domains {
		d := &domains[i]
		if d.ID == "" {
			d.ID = id.New()
		}
		if d.PathPrefix == "" {
			d.PathPrefix = "/"
		}
		if d.TLSMode == "" {
			d.TLSMode = "acme-http"
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO site_domains (id, site_id, hostname, is_primary, redirect_to, tls_mode, path_prefix, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			d.ID, si.ID, d.Hostname, boolInt(d.IsPrimary), nullable(d.RedirectTo), d.TLSMode, d.PathPrefix, fmtTime(now))
		if err != nil {
			if isUnique(err) {
				return ErrConflict
			}
			return err
		}
	}
	for k, v := range env {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO site_env (site_id, key, value, is_secret, updated_at) VALUES (?, ?, ?, 0, ?)`,
			si.ID, k, v, fmtTime(now))
		if err != nil {
			return err
		}
	}
	for k, v := range secrets {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO site_env (site_id, key, value, is_secret, updated_at) VALUES (?, ?, ?, 1, ?)`,
			si.ID, k, v, fmtTime(now))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *DBStore) Get(ctx context.Context, siteID string) (*Site, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+siteColumns+` FROM sites WHERE id=? AND deleted_at IS NULL`, siteID)
	si, err := scanSite(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return si, err
}

func (s *DBStore) List(ctx context.Context, f ListFilter) ([]Site, error) {
	if len(f.TeamIDs) == 0 {
		return nil, nil
	}
	var (
		where = []string{"deleted_at IS NULL"}
		args  []any
	)
	placeholders := make([]string, len(f.TeamIDs))
	for i, t := range f.TeamIDs {
		placeholders[i] = "?"
		args = append(args, t)
	}
	where = append(where, "team_id IN ("+strings.Join(placeholders, ",")+")")
	if f.Type != "" {
		where = append(where, "type = ?")
		args = append(args, string(f.Type))
	}
	if f.State != "" {
		where = append(where, "state = ?")
		args = append(args, string(f.State))
	}
	if f.Cursor != "" {
		where = append(where, "id < ?")
		args = append(args, f.Cursor)
	}
	args = append(args, f.Limit)
	q := `SELECT ` + siteColumns + ` FROM sites WHERE ` + strings.Join(where, " AND ") + ` ORDER BY id DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Site
	for rows.Next() {
		si, err := scanSite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *si)
	}
	return out, rows.Err()
}

func (s *DBStore) Update(ctx context.Context, si *Site) error {
	spec := si.Spec
	if len(spec) == 0 {
		spec = json.RawMessage(`{}`)
	}
	limits, err := json.Marshal(si.Limits)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE sites SET node_id=?, parent_site_id=?, name=?, type=?, state=?, desired_state=?,
			spec=?, spec_revision=?, limits=?, system_user=?, system_uid=?, updated_at=? , deleted_at=?
		 WHERE id=? AND deleted_at IS NULL`,
		nullable(si.NodeID), nullable(si.ParentSiteID), si.Name, string(si.Type), string(si.State), string(si.Desired),
		string(spec), si.SpecRevision, string(limits), nullable(si.SystemUser), nullableInt(si.SystemUID),
		fmtTime(si.UpdatedAt), nullableTime(si.DeletedAt), si.ID)
	if err != nil {
		if isUnique(err) {
			return ErrConflict
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *DBStore) SoftDelete(ctx context.Context, siteID string, at time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE sites SET state='deleted', desired_state='deleted', deleted_at=?, updated_at=? WHERE id=? AND deleted_at IS NULL`,
		fmtTime(at), fmtTime(at), siteID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *DBStore) Domains(ctx context.Context, siteID string) ([]Domain, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, site_id, hostname, is_primary, redirect_to, tls_mode, path_prefix
		 FROM site_domains WHERE site_id=? ORDER BY is_primary DESC, hostname`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Domain
	for rows.Next() {
		var (
			d          Domain
			primary    int
			redirectTo sql.NullString
		)
		if err := rows.Scan(&d.ID, &d.SiteID, &d.Hostname, &primary, &redirectTo, &d.TLSMode, &d.PathPrefix); err != nil {
			return nil, err
		}
		d.IsPrimary = primary != 0
		d.RedirectTo = redirectTo.String
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *DBStore) AddDomain(ctx context.Context, siteID string, d Domain) error {
	if d.ID == "" {
		d.ID = id.New()
	}
	if d.PathPrefix == "" {
		d.PathPrefix = "/"
	}
	if d.TLSMode == "" {
		d.TLSMode = "acme-http"
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO site_domains (id, site_id, hostname, is_primary, redirect_to, tls_mode, path_prefix, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, siteID, d.Hostname, boolInt(d.IsPrimary), nullable(d.RedirectTo), d.TLSMode, d.PathPrefix, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		if isUnique(err) {
			return ErrConflict
		}
		return err
	}
	return nil
}

func (s *DBStore) RemoveDomain(ctx context.Context, siteID, domainID string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM site_domains WHERE id=? AND site_id=?`, domainID, siteID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *DBStore) SetPrimaryDomain(ctx context.Context, siteID, domainID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Unset existing primary for this site.
	if _, err := tx.ExecContext(ctx,
		`UPDATE site_domains SET is_primary=0 WHERE site_id=? AND is_primary=1`, siteID); err != nil {
		return err
	}
	// Set the new primary.
	res, err := tx.ExecContext(ctx,
		`UPDATE site_domains SET is_primary=1 WHERE id=? AND site_id=?`, domainID, siteID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *DBStore) ListDeployments(ctx context.Context, siteID string, limit int, cursor string) ([]deploy.Deployment, error) {
	where := []string{"site_id = ?"}
	args := []any{siteID}
	if cursor != "" {
		where = append(where, "id < ?")
		args = append(args, cursor)
	}
	args = append(args, limit)
	q := `SELECT id, site_id, revision, source_kind, source_ref, image, status, triggered_by,
		log_ref, started_at, finished_at, created_at FROM deployments WHERE ` +
		joinWhere(where) + ` ORDER BY created_at DESC, id DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDeployments(rows)
}

// ---- Volumes ---------------------------------------------------------------

func (s *DBStore) CreateVolume(ctx context.Context, siteID string, v Volume) (*Volume, error) {
	if v.ID == "" {
		v.ID = id.New()
	}
	v.CreatedAt = time.Now().UTC()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO site_volumes (id, site_id, name, mount_path, size_mb, backed_up)
		 VALUES (?, ?, ?, ?, ?, 1)`,
		v.ID, siteID, v.Name, v.MountPath, nullableInt(v.SizeMB))
	if err != nil {
		if isUnique(err) {
			return nil, ErrConflict
		}
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrConflict
	}
	return &v, nil
}

func (s *DBStore) ListVolumes(ctx context.Context, siteID string) ([]Volume, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, site_id, name, mount_path, size_mb, backed_up, created_at
		 FROM site_volumes WHERE site_id=? ORDER BY name`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Volume
	for rows.Next() {
		var (
			v         Volume
			sizeMB    sql.NullInt64
			backedUp  int
			createdAt string
		)
		if err := rows.Scan(&v.ID, &v.SiteID, &v.Name, &v.MountPath, &sizeMB, &backedUp, &createdAt); err != nil {
			return nil, err
		}
		if sizeMB.Valid {
			v.SizeMB = int(sizeMB.Int64)
		}
		v.BackedUp = backedUp != 0
		if v.CreatedAt, err = time.Parse(time.RFC3339, createdAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *DBStore) RemoveVolume(ctx context.Context, siteID, volumeID string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM site_volumes WHERE id=? AND site_id=?`, volumeID, siteID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *DBStore) AttachVolume(ctx context.Context, siteID, volumeID string) error {
	var id string
	if err := s.db.QueryRowContext(ctx,
		`SELECT id FROM site_volumes WHERE id=? AND site_id=?`, volumeID, siteID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	_ = id
	// v0.1 stores no attached flag: a successful check means the volume exists;
	// the agent mounts it at site.apply or on a volume.mount job.
	return nil
}

func (s *DBStore) DetachVolume(ctx context.Context, siteID, volumeID string) error {
	var id string
	if err := s.db.QueryRowContext(ctx,
		`SELECT id FROM site_volumes WHERE id=? AND site_id=?`, volumeID, siteID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	_ = id
	// Detach is validated here; the agent removes the Docker volume on a
	// volume.unmount job (refusing while a container still mounts it).
	return nil
}

func scanDeployments(rows *sql.Rows) ([]deploy.Deployment, error) {
	var out []deploy.Deployment
	for rows.Next() {
		var d deploy.Deployment
		var startedAt, finishedAt sql.NullString
		if err := rows.Scan(&d.ID, &d.SiteID, &d.Revision, &d.SourceKind, &d.SourceRef, &d.Image,
			&d.Status, &d.TriggeredBy, &d.LogRef, &startedAt, &finishedAt, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.Status = deploy.DeploymentStatus(d.Status)
		d.SourceKind = deploy.SourceKind(d.SourceKind)
		if startedAt.Valid {
			if t, perr := time.Parse(time.RFC3339, startedAt.String); perr == nil {
				d.StartedAt = &t
			}
		}
		if finishedAt.Valid {
			if t, perr := time.Parse(time.RFC3339, finishedAt.String); perr == nil {
				d.FinishedAt = &t
			}
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// scanner is satisfied by *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

func scanSite(sc scanner) (*Site, error) {
	var (
		si           Site
		nodeID       sql.NullString
		parentID     sql.NullString
		spec, limits string
		systemUser   sql.NullString
		systemUID    sql.NullInt64
		createdBy    sql.NullString
		createdAt    string
		updatedAt    string
		deletedAt    sql.NullString
	)
	err := sc.Scan(&si.ID, &si.TeamID, &nodeID, &parentID, &si.Slug, &si.Name, &si.Type, &si.State, &si.Desired,
		&spec, &si.SpecRevision, &limits, &systemUser, &systemUID, &createdBy, &createdAt, &updatedAt, &deletedAt)
	if err != nil {
		return nil, err
	}
	if si.CreatedAt, err = time.Parse(time.RFC3339, createdAt); err != nil {
		return nil, err
	}
	if si.UpdatedAt, err = time.Parse(time.RFC3339, updatedAt); err != nil {
		return nil, err
	}
	si.NodeID = nodeID.String
	si.ParentSiteID = parentID.String
	si.Spec = json.RawMessage(spec)
	if err := json.Unmarshal([]byte(limits), &si.Limits); err != nil {
		return nil, fmt.Errorf("decode limits for %s: %w", si.ID, err)
	}
	si.SystemUser = systemUser.String
	si.SystemUID = int(systemUID.Int64)
	si.CreatedBy = createdBy.String
	if deletedAt.Valid {
		t, err := time.Parse(time.RFC3339, deletedAt.String)
		if err != nil {
			return nil, err
		}
		si.DeletedAt = &t
	}
	return &si, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableInt(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

func nullableTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return fmtTime(*t)
}

func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// isUnique normalizes the driver's unique-violation error so the service can
// return a stable ErrConflict on SQLite and PostgreSQL.
func isUnique(err error) bool {
	s := err.Error()
	return strings.Contains(s, "UNIQUE constraint failed") ||
		strings.Contains(s, "duplicate key value") ||
		strings.Contains(s, "UNIQUE constraint")
}

func joinWhere(parts []string) string {
	result := ""
	for i, p := range parts {
		if i > 0 {
			result += " AND "
		}
		result += p
	}
	return result
}

// ---- Git sources -----------------------------------------------------------

func (s *DBStore) CreateGitSource(ctx context.Context, gs *GitSource) error {
	if gs.ID == "" {
		gs.ID = id.New()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO git_sources (id, site_id, provider, repo_url, branch, deploy_key, webhook_secret, auto_deploy)
		 VALUES (?, ?, ?, ?, ?, NULL, ?, 1)`,
		gs.ID, gs.SiteID, string(gs.Provider), gs.RepoURL, gs.Branch, nullable(gs.WebhookSecret))
	if err != nil {
		if isUnique(err) {
			return ErrConflict
		}
		return err
	}
	return nil
}

func (s *DBStore) ListGitSources(ctx context.Context, siteID string) ([]GitSource, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, site_id, provider, repo_url, branch, auto_deploy, created_at
		 FROM git_sources WHERE site_id=? ORDER BY created_at DESC`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GitSource
	for rows.Next() {
		var (
			gs         GitSource
			provider   string
			autoDeploy int
			createdAt  string
		)
		if err := rows.Scan(&gs.ID, &gs.SiteID, &provider, &gs.RepoURL, &gs.Branch, &autoDeploy, &createdAt); err != nil {
			return nil, err
		}
		gs.Provider = Provider(provider)
		gs.AutoDeploy = autoDeploy != 0
		if gs.CreatedAt, err = time.Parse(time.RFC3339, createdAt); err != nil {
			return nil, err
		}
		out = append(out, gs)
	}
	return out, rows.Err()
}

func (s *DBStore) GitSourceSecret(ctx context.Context, siteID, provider string) (string, error) {
	var secret sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT webhook_secret FROM git_sources WHERE site_id=? AND provider=?`, siteID, provider).Scan(&secret)
	if err != nil {
		return "", err
	}
	if !secret.Valid {
		return "", sql.ErrNoRows
	}
	return secret.String, nil
}

func (s *DBStore) RecordWebhookDelivery(ctx context.Context, siteID, provider, event, deliveryID string, statusCode int, errMsg string, durationMs int64) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO git_webhook_deliveries (id, site_id, provider, event, delivery_id, status_code, error, duration_ms, at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id.New(), siteID, provider, event, nullable(deliveryID), nullableInt(statusCode), nullable(errMsg), nullableInt64(durationMs), time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	return nil
}

func nullableInt64(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}
