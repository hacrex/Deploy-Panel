// Package deploy implements the deployment pipeline: creating deployments,
// dispatching site.apply jobs to agents, tracking status, and rollback.
package deploy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
	d.CreatedAt = time.Now().UTC()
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
	var d Deployment
	var startedAt, finishedAt sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT id, site_id, revision, source_kind, source_ref, image, status, triggered_by,
			log_ref, started_at, finished_at, created_at FROM deployments WHERE id=?`,
		id).Scan(&d.ID, &d.SiteID, &d.Revision, &d.SourceKind, &d.SourceRef, &d.Image,
		&d.Status, &d.TriggeredBy, &d.LogRef, &startedAt, &finishedAt, &d.CreatedAt)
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
	return &d, nil
}

func (s *DBStore) ListDeployments(ctx context.Context, siteID string, limit int, cursor string) ([]Deployment, error) {
	where := []string{"site_id = ?"}
	args := []any{siteID}
	if cursor != "" {
		where = append(where, "created_at < ?")
		args = append(args, cursor)
	}
	args = append(args, limit)
	q := `SELECT id, site_id, revision, source_kind, source_ref, image, status, triggered_by,
		log_ref, started_at, finished_at, created_at FROM deployments WHERE ` +
		joinWhere(where) + ` ORDER BY created_at DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDeployments(rows)
}

func (s *DBStore) UpdateDeploymentStatus(ctx context.Context, id string, status DeploymentStatus, startedAt, finishedAt *time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE deployments SET status=?, started_at=?, finished_at=? WHERE id=?`,
		string(status), nullableTime(startedAt), nullableTime(finishedAt), id)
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

// Rollback creates a new deployment that rolls back to an earlier revision.
func (s *Service) Rollback(ctx context.Context, siteID string, targetRevision int64, triggeredBy string) (*Deployment, error) {
	revision, err := s.nextRevision(ctx, siteID)
	if err != nil {
		return nil, err
	}
	d := &Deployment{
		SiteID:      siteID,
		Revision:    revision,
		SourceKind:  SourceCompose, // rollback uses the previous compose/image spec
		Status:      StatusQueued,
		TriggeredBy: triggeredBy,
		CreatedAt:   time.Now().UTC(),
	}
	if err := s.store.InsertDeployment(ctx, d); err != nil {
		return nil, err
	}
	idempotencyKey := fmt.Sprintf("site.apply:%s:%d", siteID, revision)
	expiresAt := time.Now().UTC().Add(10 * time.Minute)
	if _, err := s.dispatcher.Dispatch(ctx, "site.apply", siteID, revision,
		map[string]any{"rollback_to": fmt.Sprintf("%d", targetRevision)},
		idempotencyKey, expiresAt); err != nil {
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
		var startedAt, finishedAt sql.NullString
		if err := rows.Scan(&d.ID, &d.SiteID, &d.Revision, &d.SourceKind, &d.SourceRef, &d.Image,
			&d.Status, &d.TriggeredBy, &d.LogRef, &startedAt, &finishedAt, &d.CreatedAt); err != nil {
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
		out = append(out, d)
	}
	return out, rows.Err()
}

// Ensure DeploymentStatus and SourceKind are string types.
var _ = DeploymentStatus("")
var _ = SourceKind("")
