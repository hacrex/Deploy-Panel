// Package deploy implements the deployment pipeline: creating deployments,
// dispatching site.apply jobs to agents, tracking status, and rollback.
package deploy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/id"
)

// SourceKind describes where the deployable artifact comes from.
type SourceKind string

const (
	SourceImage      SourceKind = "image"
	SourceDockerfile SourceKind = "dockerfile"
	SourceCompose    SourceKind = "compose"
	SourceArchive    SourceKind = "archive"
	SourceGit        SourceKind = "git"
	SourceBuildpack  SourceKind = "buildpack"
	SourcePush       SourceKind = "push"
)

// DeploymentStatus describes where a deployment is in its lifecycle.
type DeploymentStatus string

const (
	StatusQueued     DeploymentStatus = "queued"
	StatusBuilding   DeploymentStatus = "building"
	StatusStarting   DeploymentStatus = "starting"
	StatusLive       DeploymentStatus = "live"
	StatusSuperseded DeploymentStatus = "superseded"
	StatusFailed     DeploymentStatus = "failed"
	StatusRolledBack DeploymentStatus = "rolled_back"
)

// Deployment is a record of deploying a site revision.
type Deployment struct {
	ID          string
	SiteID      string
	Revision    int64
	SourceKind  SourceKind
	SourceRef   string
	Image       string
	Status      DeploymentStatus
	TriggeredBy string
	LogRef      string
	StartedAt   *time.Time
	FinishedAt  *time.Time
	CreatedAt   time.Time
}

// CreateRequest is the input for creating a deployment.
type CreateRequest struct {
	SiteID      string
	SourceKind  SourceKind
	SourceRef   string
	Image       string
	TriggeredBy string // user ID or token ID
}

// Store is the persistence port for deployments.
type Store interface {
	InsertDeployment(ctx context.Context, d *Deployment) error
	GetDeployment(ctx context.Context, id string) (*Deployment, error)
	GetDeploymentByRevision(ctx context.Context, siteID string, revision int64) (*Deployment, error)
	ListDeployments(ctx context.Context, siteID string, limit int, cursor string) ([]Deployment, error)
	UpdateDeploymentStatus(ctx context.Context, id string, status DeploymentStatus, startedAt, finishedAt *time.Time) error
}

// DBStore implements Store over *sql.DB using the deployments table.
type DBStore struct{ db *sql.DB }

func NewDBStore(db *sql.DB) *DBStore { return &DBStore{db: db} }

func (s *DBStore) InsertDeployment(ctx context.Context, d *Deployment) error {
	if d.ID == "" {
		d.ID = id.New()
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO deployments (id, site_id, revision, source_kind, source_ref, image, status,
			triggered_by, log_ref, started_at, finished_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.SiteID, d.Revision, string(d.SourceKind), d.SourceRef, d.Image,
		string(d.Status), d.TriggeredBy, d.LogRef,
		nullableTime(d.StartedAt), nullableTime(d.FinishedAt), d.CreatedAt.UTC().Format(time.RFC3339))
	return err
}

func (s *DBStore) GetDeployment(ctx context.Context, id string) (*Deployment, error) {
	return s.findDeployment(ctx,
		`SELECT id, site_id, revision, source_kind, source_ref, image, status, triggered_by,
			log_ref, started_at, finished_at, created_at FROM deployments WHERE id=?`,
		id)
}

func (s *DBStore) GetDeploymentByRevision(ctx context.Context, siteID string, revision int64) (*Deployment, error) {
	return s.findDeployment(ctx,
		`SELECT id, site_id, revision, source_kind, source_ref, image, status, triggered_by,
			log_ref, started_at, finished_at, created_at FROM deployments WHERE site_id=? AND revision=?`,
		siteID, revision)
}

func (s *DBStore) findDeployment(ctx context.Context, query string, args ...any) (*Deployment, error) {
	var d Deployment
	var startedAt, finishedAt, createdAt sql.NullString
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&d.ID, &d.SiteID, &d.Revision, &d.SourceKind, &d.SourceRef, &d.Image,
		&d.Status, &d.TriggeredBy, &d.LogRef, &startedAt, &finishedAt, &createdAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrDeploymentNotFound
		}
		return nil, err
	}
	d.Status = DeploymentStatus(d.Status)
	d.SourceKind = SourceKind(d.SourceKind)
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
	if createdAt.Valid {
		if t, perr := time.Parse(time.RFC3339, createdAt.String); perr == nil {
			d.CreatedAt = t
		}
	}
	return &d, nil
}

func (s *DBStore) ListDeployments(ctx context.Context, siteID string, limit int, cursor string) ([]Deployment, error) {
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

func (s *DBStore) UpdateDeploymentStatus(ctx context.Context, id string, status DeploymentStatus, startedAt, finishedAt *time.Time) error {
	sets := []string{"status = ?"}
	args := []any{string(status)}
	if startedAt != nil {
		sets = append(sets, "started_at = ?")
		args = append(args, nullableTime(startedAt))
	}
	if finishedAt != nil {
		sets = append(sets, "finished_at = ?")
		args = append(args, nullableTime(finishedAt))
	}
	args = append(args, id)
	q := "UPDATE deployments SET " + strings.Join(sets, ", ") + " WHERE id = ?"
	_, err := s.db.ExecContext(ctx, q, args...)
	return err
}

// Service is the deployment business logic.
type Service struct {
	store      Store
	dispatcher Dispatcher
}

type Dispatcher interface {
	Dispatch(ctx context.Context, jobType, siteID string, revision int64, payload map[string]any, idempotencyKey string, expiresAt time.Time) (string, error)
}

func NewService(store Store, dispatcher Dispatcher) *Service {
	return &Service{store: store, dispatcher: dispatcher}
}

// Create creates a new deployment, dispatches a site.apply job to the agent,
// and returns the deployment record.
func (s *Service) Create(ctx context.Context, req CreateRequest) (*Deployment, error) {
	// Get the next revision for this site.
	revision, err := s.nextRevision(ctx, req.SiteID)
	if err != nil {
		return nil, err
	}

	d := &Deployment{
		SiteID:      req.SiteID,
		Revision:    revision,
		SourceKind:  req.SourceKind,
		SourceRef:   req.SourceRef,
		Image:       req.Image,
		Status:      StatusQueued,
		TriggeredBy: req.TriggeredBy,
		CreatedAt:   time.Now().UTC(),
	}
	if err := s.store.InsertDeployment(ctx, d); err != nil {
		return nil, err
	}

	// Dispatch a site.apply job to the agent.
	payload := map[string]any{
		"image":       d.Image,
		"source_kind": string(d.SourceKind),
		"source_ref":  d.SourceRef,
	}
	idempotencyKey := fmt.Sprintf("site.apply:%s:%d", req.SiteID, revision)
	expiresAt := time.Now().UTC().Add(10 * time.Minute)
	if _, err := s.dispatcher.Dispatch(ctx, "site.apply", req.SiteID, revision, payload, idempotencyKey, expiresAt); err != nil {
		// Job dispatch failed; mark deployment failed.
		_ = s.store.UpdateDeploymentStatus(ctx, d.ID, StatusFailed, nil, nil)
		return nil, fmt.Errorf("dispatch job: %w", err)
	}

	return d, nil
}

// MarkStarted records that work on a deployment has begun (queued -> building).
func (s *Service) MarkStarted(ctx context.Context, id string) error {
	now := time.Now().UTC()
	return s.store.UpdateDeploymentStatus(ctx, id, StatusBuilding, &now, nil)
}

// MarkLive records that a deployment is serving traffic (building/starting -> live).
func (s *Service) MarkLive(ctx context.Context, id string) error {
	now := time.Now().UTC()
	return s.store.UpdateDeploymentStatus(ctx, id, StatusLive, nil, &now)
}

// MarkFailed records that a deployment failed (queued/building/starting -> failed).
func (s *Service) MarkFailed(ctx context.Context, id string) error {
	now := time.Now().UTC()
	return s.store.UpdateDeploymentStatus(ctx, id, StatusFailed, nil, &now)
}

// Complete marks a deployment terminal based on the agent job outcome: live on
// success, failed on failure. On failure the previous live revision is rolled
// back automatically, reverting the site to the last known good deployment.
// Returns the (now terminal) deployment.
func (s *Service) Complete(ctx context.Context, id string, ok bool) (*Deployment, error) {
	d, err := s.store.GetDeployment(ctx, id)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if ok {
		if err := s.store.UpdateDeploymentStatus(ctx, id, StatusLive, nil, &now); err != nil {
			return nil, err
		}
		d.Status = StatusLive
		d.FinishedAt = &now
		return d, nil
	}
	if err := s.store.UpdateDeploymentStatus(ctx, id, StatusFailed, nil, &now); err != nil {
		return nil, err
	}
	d.Status = StatusFailed
	d.FinishedAt = &now
	// Revert to the previous live revision, if any.
	if prev := s.previousLiveRevision(ctx, d.SiteID, d.Revision); prev != 0 {
		if _, rerr := s.Rollback(ctx, d.SiteID, prev, "system"); rerr != nil {
			return d, fmt.Errorf("rollback to revision %d: %w", prev, rerr)
		}
	}
	return d, nil
}

// previousLiveRevision returns the greatest revision below `before` whose
// deployment is live, or zero when there is nothing to roll back to.
func (s *Service) previousLiveRevision(ctx context.Context, siteID string, before int64) int64 {
	deployments, err := s.store.ListDeployments(ctx, siteID, 1000, "")
	if err != nil {
		return 0
	}
	var best int64
	for _, d := range deployments {
		if d.Revision >= before || d.Status != StatusLive {
			continue
		}
		if d.Revision > best {
			best = d.Revision
		}
	}
	return best
}

// Rollback creates a new deployment that re-applies an earlier revision of a
// Site. The rollback deployment reuses the target revision's artifact
// (image/source kind/ref) so the agent re-deploys that exact revision instead
// of rebuilding from scratch.
func (s *Service) Rollback(ctx context.Context, siteID string, targetRevision int64, triggeredBy string) (*Deployment, error) {
	revision, err := s.nextRevision(ctx, siteID)
	if err != nil {
		return nil, err
	}
	target, err := s.store.GetDeploymentByRevision(ctx, siteID, targetRevision)
	if err != nil {
		return nil, err
	}
	d := &Deployment{
		SiteID:      siteID,
		Revision:    revision,
		SourceKind:  target.SourceKind,
		SourceRef:   target.SourceRef,
		Image:       target.Image,
		Status:      StatusQueued,
		TriggeredBy: triggeredBy,
		CreatedAt:   time.Now().UTC(),
	}
	if err := s.store.InsertDeployment(ctx, d); err != nil {
		return nil, err
	}

	payload := map[string]any{
		"rollback_to":  fmt.Sprintf("%d", targetRevision),
		"image":        target.Image,
		"source_kind":  string(target.SourceKind),
		"source_ref":   target.SourceRef,
	}
	idempotencyKey := fmt.Sprintf("site.rollback:%s:%d", siteID, revision)
	expiresAt := time.Now().UTC().Add(10 * time.Minute)
	if _, err := s.dispatcher.Dispatch(ctx, "site.rollback", siteID, revision, payload, idempotencyKey, expiresAt); err != nil {
		_ = s.store.UpdateDeploymentStatus(ctx, d.ID, StatusFailed, nil, nil)
		return nil, fmt.Errorf("dispatch rollback job: %w", err)
	}
	return d, nil
}

func (s *Service) nextRevision(ctx context.Context, siteID string) (int64, error) {
	// For MVP, revision is simply the count of existing deployments + 1.
	// This is called within a transaction context in production.
	deployments, err := s.store.ListDeployments(ctx, siteID, 1000, "")
	if err != nil {
		return 0, err
	}
	return int64(len(deployments)) + 1, nil
}

// List returns deployments for a site.
func (s *Service) List(ctx context.Context, siteID string, limit int, cursor string) ([]Deployment, error) {
	return s.store.ListDeployments(ctx, siteID, limit, cursor)
}

var (
	ErrDeploymentNotFound = errors.New("deployment not found")
)

func nullableTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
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

func scanDeployments(rows *sql.Rows) ([]Deployment, error) {
	var out []Deployment
	for rows.Next() {
		var d Deployment
		var startedAt, finishedAt, createdAt sql.NullString
		if err := rows.Scan(&d.ID, &d.SiteID, &d.Revision, &d.SourceKind, &d.SourceRef, &d.Image,
			&d.Status, &d.TriggeredBy, &d.LogRef, &startedAt, &finishedAt, &createdAt); err != nil {
			return nil, err
		}
		d.Status = DeploymentStatus(d.Status)
		d.SourceKind = SourceKind(d.SourceKind)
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
		if createdAt.Valid {
			if t, perr := time.Parse(time.RFC3339, createdAt.String); perr == nil {
				d.CreatedAt = t
			}
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Ensure DeploymentStatus and SourceKind are string types.
var _ = DeploymentStatus("")
var _ = SourceKind("")
