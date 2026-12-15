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
	"github.com/hacrex/Deploy-Panel/internal/secrets"
)

// Actor is the authenticated caller. Roles maps team id -> membership role
// (owner, admin, developer, viewer, billing).
type Actor struct {
	UserID string
	Roles  map[string]string
}

// Role returns the caller's role in teamID.
func (a Actor) Role(teamID string) string { return a.Roles[teamID] }

// CanWrite reports whether the role may create or change Sites.
func CanWrite(role string) bool {
	return role == "owner" || role == "admin" || role == "developer"
}

// CanRead reports whether the role may see Sites.
func CanRead(role string) bool {
	return CanWrite(role) || role == "viewer"
}

// CanDelete reports whether the role may delete a Site. Developers can deploy
// but not destroy, matching the role matrix in docs/API_CONVENTIONS.md.
func CanDelete(role string) bool {
	return role == "owner" || role == "admin"
}

var (
	// ErrForbidden is returned when the caller has no access to the team.
	ErrForbidden = errors.New("not allowed")
	// ErrInvalidInput is returned for a malformed create or update request.
	ErrInvalidInput = errors.New("invalid site input")
	// ErrGitSourceConflict is returned when a Site already has a Git source.
	ErrGitSourceConflict = errors.New("git source already exists")
	// ErrGitSourceNotFound is returned when no Git source matches the lookup.
	ErrGitSourceNotFound = errors.New("git source not found")
)

// Service is the Site business logic: validation, authorization, state rules
// and revision bumps. Persistence is delegated to a Store.
type Service struct {
	store   Store
	secrets *secrets.Service // nil means secret writes are rejected
	deploy  *deploy.Service  // nil means deployments are rejected
}

func NewService(store Store) *Service { return &Service{store: store} }

// WithSecrets enables encrypted secret storage.
func (s *Service) WithSecrets(svc *secrets.Service) *Service {
	s.secrets = svc
	return s
}

// WithDeploy enables deployment pipeline integration.
func (s *Service) WithDeploy(svc *deploy.Service) *Service {
	s.deploy = svc
	return s
}

// CreateInput is the validated shape of a create request.
type CreateInput struct {
	TeamID  string
	NodeID  string
	Slug    string
	Name    string
	Type    Type
	Spec    json.RawMessage
	Limits  Limits
	Domains []string
	Env     map[string]string
	// Secrets are encrypted at rest and never returned by GET. Requires
	// Service.WithSecrets to be configured; otherwise writes are rejected.
	Secrets map[string]string
}

// UpdateInput carries optional changes. Nil fields are left untouched.
type UpdateInput struct {
	Name         *string
	Spec         json.RawMessage
	Limits       *Limits
	DesiredState *DesiredState
}

func validSlug(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '-' && i > 0 && i < len(s)-1:
		default:
			return false
		}
	}
	return true
}

// Create validates the input, checks the caller's role and persists a draft
// Site with its domains, plain environment variables and encrypted secrets.
func (s *Service) Create(ctx context.Context, actor Actor, in CreateInput) (*Site, error) {
	if !CanWrite(actor.Role(in.TeamID)) {
		return nil, ErrForbidden
	}
	if err := validateCreate(in); err != nil {
		return nil, err
	}
	if len(in.Secrets) > 0 && s.secrets == nil {
		return nil, fmt.Errorf("%w: secret encryption not configured", ErrInvalidInput)
	}
	domains, err := normalizeDomains(in.Domains)
	if err != nil {
		return nil, err
	}
	si := &Site{
		TeamID:       in.TeamID,
		NodeID:       in.NodeID,
		Slug:         in.Slug,
		Name:         strings.TrimSpace(in.Name),
		Type:         in.Type,
		State:        StateDraft,
		Desired:      DesiredRunning,
		Spec:         in.Spec,
		SpecRevision: 1,
		Limits:       in.Limits,
		CreatedBy:    actor.UserID,
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}
	encryptedSecrets := in.Secrets
	if s.secrets != nil {
		encryptedSecrets, err = s.secrets.EncryptMap(in.Secrets)
		if err != nil {
			return nil, fmt.Errorf("encrypt secrets: %w", err)
		}
	}
	if err := s.store.Create(ctx, si, domains, in.Env, encryptedSecrets); err != nil {
		return nil, err
	}
	return si, nil
}

// Get returns a Site if the caller can read its team.
func (s *Service) Get(ctx context.Context, actor Actor, siteID string) (*Site, error) {
	si, err := s.store.Get(ctx, siteID)
	if err != nil {
		return nil, err
	}
	if !CanRead(actor.Role(si.TeamID)) {
		return nil, ErrForbidden
	}
	return si, nil
}

// List returns Sites for every team the caller can read, clamped to a page.
func (s *Service) List(ctx context.Context, actor Actor, f ListFilter) ([]Site, error) {
	teams := make([]string, 0, len(actor.Roles))
	for teamID, role := range actor.Roles {
		if CanRead(role) {
			teams = append(teams, teamID)
		}
	}
	if len(teams) == 0 {
		return nil, nil
	}
	f.TeamIDs = teams
	if f.Limit <= 0 {
		f.Limit = 50
	}
	if f.Limit > 200 {
		f.Limit = 200
	}
	if f.Type != "" && !validType(f.Type) {
		return nil, fmt.Errorf("%w: unknown type %q", ErrInvalidInput, f.Type)
	}
	if f.State != "" && !validState(f.State) {
		return nil, fmt.Errorf("%w: unknown state %q", ErrInvalidInput, f.State)
	}
	return s.store.List(ctx, f)
}

// Update applies name, spec, limits or desired-state changes. Changing the spec
// bumps spec_revision.
func (s *Service) Update(ctx context.Context, actor Actor, siteID string, in UpdateInput) (*Site, error) {
	si, err := s.store.Get(ctx, siteID)
	if err != nil {
		return nil, err
	}
	if !CanWrite(actor.Role(si.TeamID)) {
		return nil, ErrForbidden
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return nil, fmt.Errorf("%w: name must not be empty", ErrInvalidInput)
		}
		si.Name = name
	}
	if len(in.Spec) > 0 {
		if _, err := ParseSpec(si.Type, in.Spec); err != nil {
			return nil, err
		}
		si.Spec = in.Spec
		si.SpecRevision++
	}
	if in.Limits != nil {
		if err := validateLimits(*in.Limits); err != nil {
			return nil, err
		}
		si.Limits = *in.Limits
	}
	if in.DesiredState != nil {
		switch *in.DesiredState {
		case DesiredRunning, DesiredStopped:
		default:
			return nil, fmt.Errorf("%w: desired_state must be running or stopped", ErrInvalidInput)
		}
		si.Desired = *in.DesiredState
		next := StateRunning
		if si.Desired == DesiredStopped {
			next = StateStopped
		}
		if CanTransition(si.State, next) {
			si.State = next
		}
	}
	si.UpdatedAt = time.Now().UTC()
	if err := s.store.Update(ctx, si); err != nil {
		return nil, err
	}
	return si, nil
}

// Delete soft-deletes a Site.
func (s *Service) Delete(ctx context.Context, actor Actor, siteID string) error {
	si, err := s.store.Get(ctx, siteID)
	if err != nil {
		return err
	}
	if !CanDelete(actor.Role(si.TeamID)) {
		return ErrForbidden
	}
	return s.store.SoftDelete(ctx, siteID, time.Now().UTC())
}

// Domains returns the domains of a Site the caller can read.
func (s *Service) Domains(ctx context.Context, actor Actor, siteID string) ([]Domain, error) {
	si, err := s.Get(ctx, actor, siteID)
	if err != nil {
		return nil, err
	}
	return s.store.Domains(ctx, si.ID)
}

// AddDomain adds a domain to a Site. The caller must have write access.
func (s *Service) AddDomain(ctx context.Context, actor Actor, siteID string, hostname string) error {
	si, err := s.Get(ctx, actor, siteID)
	if err != nil {
		return err
	}
	if !CanWrite(actor.Role(si.TeamID)) {
		return ErrForbidden
	}
	hostname = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostname), "."))
	if !validHostname(hostname) {
		return fmt.Errorf("%w: bad hostname %q", ErrInvalidInput, hostname)
	}
	d := Domain{Hostname: hostname, IsPrimary: false, PathPrefix: "/", TLSMode: "acme-http"}
	if err := s.store.AddDomain(ctx, si.ID, d); err != nil {
		return err
	}
	return nil
}

// RemoveDomain removes a domain from a Site. The caller must have write access.
func (s *Service) RemoveDomain(ctx context.Context, actor Actor, siteID, domainID string) error {
	si, err := s.Get(ctx, actor, siteID)
	if err != nil {
		return err
	}
	if !CanWrite(actor.Role(si.TeamID)) {
		return ErrForbidden
	}
	return s.store.RemoveDomain(ctx, si.ID, domainID)
}

// SetPrimaryDomain sets a domain as primary for a Site. The caller must have write access.
func (s *Service) SetPrimaryDomain(ctx context.Context, actor Actor, siteID, domainID string) error {
	si, err := s.Get(ctx, actor, siteID)
	if err != nil {
		return err
	}
	if !CanWrite(actor.Role(si.TeamID)) {
		return ErrForbidden
	}
	return s.store.SetPrimaryDomain(ctx, si.ID, domainID)
}

// ListDeployments returns deployments for a Site. The caller must have read access.
func (s *Service) ListDeployments(ctx context.Context, actor Actor, siteID string, limit int, cursor string) ([]deploy.Deployment, error) {
	_, err := s.Get(ctx, actor, siteID)
	if err != nil {
		return nil, err
	}
	return s.store.ListDeployments(ctx, siteID, limit, cursor)
}

// CreateDeployment creates a new deployment for a Site. The caller must have write access.
func (s *Service) CreateDeployment(ctx context.Context, actor Actor, siteID string, req deploy.CreateRequest) (*deploy.Deployment, error) {
	si, err := s.Get(ctx, actor, siteID)
	if err != nil {
		return nil, err
	}
	if !CanWrite(actor.Role(si.TeamID)) {
		return nil, ErrForbidden
	}
	if s.deploy == nil {
		return nil, fmt.Errorf("%w: deployment pipeline not configured", ErrInvalidInput)
	}
	req.SiteID = siteID
	req.TriggeredBy = actor.UserID
	return s.deploy.Create(ctx, req)
}

// Rollback creates a deployment that re-applies an earlier revision of a Site.
// The caller must have write access to the site.
func (s *Service) Rollback(ctx context.Context, actor Actor, siteID string, targetRevision int64) (*deploy.Deployment, error) {
	si, err := s.store.Get(ctx, siteID)
	if err != nil {
		return nil, err
	}
	if !CanWrite(actor.Role(si.TeamID)) {
		return nil, ErrForbidden
	}
	if s.deploy == nil {
		return nil, fmt.Errorf("%w: deployment pipeline not configured", ErrInvalidInput)
	}
	if targetRevision < 1 {
		return nil, fmt.Errorf("%w: target revision must be a positive integer", ErrInvalidInput)
	}
	return s.deploy.Rollback(ctx, siteID, targetRevision, actor.UserID)
}

// CreateGitSource configures a Site's Git remote. The caller must have write
// access to the Site. A Site holds at most one Git source.
func (s *Service) CreateGitSource(ctx context.Context, actor Actor, siteID string, in CreateGitSourceInput) (*GitSource, error) {
	si, err := s.store.Get(ctx, siteID)
	if err != nil {
		return nil, err
	}
	if !CanWrite(actor.Role(si.TeamID)) {
		return nil, ErrForbidden
	}
	if !validProvider(in.Provider) {
		return nil, fmt.Errorf("%w: unknown provider %q", ErrInvalidInput, in.Provider)
	}
	if strings.TrimSpace(in.RepoURL) == "" {
		return nil, fmt.Errorf("%w: repo_url is required", ErrInvalidInput)
	}
	branch := strings.TrimSpace(in.Branch)
	if branch == "" {
		branch = "main"
	}
	gs := &GitSource{
		SiteID:        siteID,
		Provider:      in.Provider,
		RepoURL:       strings.TrimSpace(in.RepoURL),
		Branch:        branch,
		AutoDeploy:    true,
		CreatedAt:     time.Now().UTC(),
		WebhookSecret: strings.TrimSpace(in.WebhookSecret),
	}
	if err := s.store.CreateGitSource(ctx, gs); err != nil {
		if errors.Is(err, ErrConflict) {
			return nil, ErrGitSourceConflict
		}
		return nil, err
	}
	return gs, nil
}

// ListGitSources returns a Site's Git sources. The caller must have read
// access to the Site. Webhook secrets are never returned.
func (s *Service) ListGitSources(ctx context.Context, actor Actor, siteID string) ([]GitSource, error) {
	si, err := s.store.Get(ctx, siteID)
	if err != nil {
		return nil, err
	}
	if !CanRead(actor.Role(si.TeamID)) {
		return nil, ErrForbidden
	}
	return s.store.ListGitSources(ctx, siteID)
}

// GitSourceSecret returns a Site's webhook secret for a provider. It is used
// to verify inbound webhooks and is never returned by the API.
func (s *Service) GitSourceSecret(ctx context.Context, siteID, provider string) (string, error) {
	secret, err := s.store.GitSourceSecret(ctx, siteID, provider)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrGitSourceNotFound
	}
	return secret, err
}

// CreateDeploymentByWebhook enqueues a Git deployment for a Site on behalf of
// a verified webhook. There is no authenticated actor; the site only has to
// exist and the deployment pipeline must be configured.
func (s *Service) CreateDeploymentByWebhook(ctx context.Context, siteID string, req deploy.CreateRequest) (*deploy.Deployment, error) {
	if _, err := s.store.Get(ctx, siteID); err != nil {
		return nil, err
	}
	if s.deploy == nil {
		return nil, fmt.Errorf("%w: deployment pipeline not configured", ErrInvalidInput)
	}
	req.SiteID = siteID
	req.TriggeredBy = "webhook"
	return s.deploy.Create(ctx, req)
}

// RecordWebhookDelivery persists one inbound webhook delivery attempt.
func (s *Service) RecordWebhookDelivery(ctx context.Context, siteID string, provider string, event string, deliveryID string, statusCode int, errMsg string, durationMs int64) error {
	return s.store.RecordWebhookDelivery(ctx, siteID, provider, event, deliveryID, statusCode, errMsg, durationMs)
}

// ---- Volumes ---------------------------------------------------------------

// CreateVolume validates the input, checks the caller's role and persists a
// volume for the Site.
func (s *Service) CreateVolume(ctx context.Context, actor Actor, siteID string, in CreateVolumeInput) (*Volume, error) {
	si, err := s.store.Get(ctx, siteID)
	if err != nil {
		return nil, err
	}
	if !CanWrite(actor.Role(si.TeamID)) {
		return nil, ErrForbidden
	}
	if err := validateCreateVolume(in); err != nil {
		return nil, err
	}
	v := &Volume{SiteID: siteID, Name: in.Name, MountPath: in.MountPath, SizeMB: in.SizeMB, BackedUp: true}
	created, err := s.store.CreateVolume(ctx, siteID, *v)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return nil, ErrVolumeConflict
		}
		return nil, err
	}
	return created, nil
}

// ListVolumes returns the volumes of a Site. The caller must have read access.
func (s *Service) ListVolumes(ctx context.Context, actor Actor, siteID string) ([]Volume, error) {
	if _, err := s.Get(ctx, actor, siteID); err != nil {
		return nil, err
	}
	return s.store.ListVolumes(ctx, siteID)
}

// RemoveVolume removes a volume from a Site. The caller must be able to
// delete the Site, since removing a volume destroys its data.
func (s *Service) RemoveVolume(ctx context.Context, actor Actor, siteID, volumeID string) error {
	si, err := s.store.Get(ctx, siteID)
	if err != nil {
		return err
	}
	if !CanDelete(actor.Role(si.TeamID)) {
		return ErrForbidden
	}
	if err := s.store.RemoveVolume(ctx, si.ID, volumeID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrVolumeNotFound
		}
		return err
	}
	return nil
}

// AttachVolume records that a volume should be mounted on the Site. The
// caller must have write access; the agent mounts the Docker volume at the
// next site.apply or on a volume.mount job.
func (s *Service) AttachVolume(ctx context.Context, actor Actor, siteID, volumeID string) error {
	if _, err := s.Get(ctx, actor, siteID); err != nil {
		return err
	}
	if err := s.store.AttachVolume(ctx, siteID, volumeID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrVolumeNotFound
		}
		return err
	}
	return nil
}

// DetachVolume records that a volume should no longer be mounted on the Site.
// The caller must have write access; the agent removes the Docker volume on a
// volume.unmount job.
func (s *Service) DetachVolume(ctx context.Context, actor Actor, siteID, volumeID string) error {
	if _, err := s.Get(ctx, actor, siteID); err != nil {
		return err
	}
	if err := s.store.DetachVolume(ctx, siteID, volumeID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrVolumeNotFound
		}
		return err
	}
	return nil
}

func validateCreateVolume(in CreateVolumeInput) error {
	if !validVolumeName(in.Name) {
		return fmt.Errorf("%w: bad volume name %q", ErrInvalidInput, in.Name)
		}
		if !validMountPath(in.MountPath) {
			return fmt.Errorf("mount_path must be an absolute path without '..': %w", ErrInvalidInput)
		}
		if in.SizeMB < 0 {
		return fmt.Errorf("%w: size_mb must not be negative", ErrInvalidInput)
	}
	return nil
}

func validateCreate(in CreateInput) error {
	if in.TeamID == "" {
		return fmt.Errorf("%w: team_id is required", ErrInvalidInput)
	}
	if !validSlug(in.Slug) {
		return fmt.Errorf("%w: slug must match ^[a-z0-9][a-z0-9-]{0,62}$", ErrInvalidInput)
	}
	if strings.TrimSpace(in.Name) == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	if !validType(in.Type) {
		return fmt.Errorf("%w: unknown type %q", ErrInvalidInput, in.Type)
	}
	if len(in.Spec) == 0 {
		return fmt.Errorf("%w: spec is required", ErrInvalidInput)
	}
	if _, err := ParseSpec(in.Type, in.Spec); err != nil {
		return err
	}
	if err := validateLimits(in.Limits); err != nil {
		return err
	}
	for k := range in.Env {
		if !envKeyPattern(k) {
			return fmt.Errorf("%w: bad env key %q", ErrInvalidInput, k)
		}
	}
	return nil
}

func validateLimits(l Limits) error {
	if l.CPUMilli < 0 || l.MemMB < 0 || l.Pids < 0 || l.DiskMB < 0 || l.IOWeight < 0 {
		return fmt.Errorf("%w: limits must not be negative", ErrInvalidInput)
	}
	return nil
}

func envKeyPattern(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r == '_':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

func validType(t Type) bool {
	switch t {
	case TypeContainer, TypeCompose, TypePHP, TypeWordPress, TypeNode, TypePython, TypeStatic, TypeProxy:
		return true
	}
	return false
}

func validState(s State) bool {
	switch s {
	case StateDraft, StateProvisioning, StateRunning, StateStopped, StateDegraded,
		StateFailed, StateSuspended, StateDeleting, StateDeleted:
		return true
	}
	return false
}

// normalizeDomains lowercases and validates hostnames, sets the first as
// primary and rejects duplicates in the request.
func normalizeDomains(hosts []string) ([]Domain, error) {
	seen := map[string]bool{}
	out := make([]Domain, 0, len(hosts))
	for i, h := range hosts {
		h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
		if !validHostname(h) {
			return nil, fmt.Errorf("%w: bad hostname %q", ErrInvalidInput, h)
		}
		if seen[h] {
			return nil, fmt.Errorf("%w: duplicate hostname %q", ErrInvalidInput, h)
		}
		seen[h] = true
		out = append(out, Domain{Hostname: h, IsPrimary: i == 0, PathPrefix: "/", TLSMode: "acme-http"})
	}
	return out, nil
}

// validHostname accepts lowercase DNS names and single labels (for local
// development). It deliberately rejects wildcards until the proxy layer can
// express them.
func validHostname(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for i, r := range label {
			switch {
			case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			case r == '-' && i > 0 && i < len(label)-1:
			default:
				return false
			}
		}
	}
	return true
}
