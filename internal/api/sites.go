package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/core/site"
	"github.com/hacrex/Deploy-Panel/internal/deploy"
)

// siteService is the Site surface the API handlers need. site.Service satisfies it.
type siteService interface {
	Create(ctx context.Context, actor site.Actor, in site.CreateInput) (*site.Site, error)
	Get(ctx context.Context, actor site.Actor, siteID string) (*site.Site, error)
	List(ctx context.Context, actor site.Actor, f site.ListFilter) ([]site.Site, error)
	Update(ctx context.Context, actor site.Actor, siteID string, in site.UpdateInput) (*site.Site, error)
	Delete(ctx context.Context, actor site.Actor, siteID string) error
	Domains(ctx context.Context, actor site.Actor, siteID string) ([]site.Domain, error)
	AddDomain(ctx context.Context, actor site.Actor, siteID, hostname string) error
	RemoveDomain(ctx context.Context, actor site.Actor, siteID, domainID string) error
	SetPrimaryDomain(ctx context.Context, actor site.Actor, siteID, domainID string) error
	ListDeployments(ctx context.Context, actor site.Actor, siteID string, limit int, cursor string) ([]deploy.Deployment, error)
	CreateDeployment(ctx context.Context, actor site.Actor, siteID string, req deploy.CreateRequest) (*deploy.Deployment, error)
	Rollback(ctx context.Context, actor site.Actor, siteID string, targetRevision int64) (*deploy.Deployment, error)
	CreateGitSource(ctx context.Context, actor site.Actor, siteID string, in site.CreateGitSourceInput) (*site.GitSource, error)
	ListGitSources(ctx context.Context, actor site.Actor, siteID string) ([]site.GitSource, error)
	GitSourceSecret(ctx context.Context, siteID string, provider string) (string, error)
	CreateDeploymentByWebhook(ctx context.Context, siteID string, req deploy.CreateRequest) (*deploy.Deployment, error)
	RecordWebhookDelivery(ctx context.Context, siteID string, provider string, event string, deliveryID string, statusCode int, errMsg string, durationMs int64) error
	// Volumes
	CreateVolume(ctx context.Context, actor site.Actor, siteID string, in site.CreateVolumeInput) (*site.Volume, error)
	ListVolumes(ctx context.Context, actor site.Actor, siteID string) ([]site.Volume, error)
	RemoveVolume(ctx context.Context, actor site.Actor, siteID, volumeID string) error
	AttachVolume(ctx context.Context, actor site.Actor, siteID, volumeID string) error
	DetachVolume(ctx context.Context, actor site.Actor, siteID, volumeID string) error
}

// createSiteRequest matches api/openapi.yaml SiteCreate.
type createSiteRequest struct {
	TeamID  string            `json:"team_id,omitempty"`
	NodeID  string            `json:"node_id,omitempty"`
	Slug    string            `json:"slug"`
	Name    string            `json:"name"`
	Type    string            `json:"type"`
	Spec    json.RawMessage   `json:"spec"`
	Limits  site.Limits       `json:"limits,omitempty"`
	Domains []string          `json:"domains,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// Secrets cannot be stored until the encryption service lands; non-empty
	// values are rejected rather than silently ignored.
	Secrets map[string]string `json:"secrets,omitempty"`
}

// updateSiteRequest matches api/openapi.yaml SiteUpdate.
type updateSiteRequest struct {
	Name         *string            `json:"name,omitempty"`
	Spec         json.RawMessage    `json:"spec,omitempty"`
	Limits       *site.Limits       `json:"limits,omitempty"`
	DesiredState *site.DesiredState `json:"desired_state,omitempty"`
}

// siteResponse matches api/openapi.yaml Site.
type siteResponse struct {
	ID           string          `json:"id"`
	TeamID       string          `json:"team_id"`
	NodeID       string          `json:"node_id,omitempty"`
	ParentSiteID string          `json:"parent_site_id,omitempty"`
	Slug         string          `json:"slug"`
	Name         string          `json:"name"`
	Type         string          `json:"type"`
	State        string          `json:"state"`
	DesiredState string          `json:"desired_state"`
	Spec         json.RawMessage `json:"spec"`
	SpecRevision int64           `json:"spec_revision"`
	Limits       site.Limits     `json:"limits"`
	Domains      []string        `json:"domains,omitempty"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
}

type siteListResponse struct {
	Items      []siteResponse `json:"items"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

func (s *Server) handleListSites(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 0
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "limit must be a positive integer")
			return
		}
		limit = n
	}
	f := site.ListFilter{
		Type:   site.Type(q.Get("type")),
		State:  site.State(q.Get("state")),
		Limit:  limit,
		Cursor: q.Get("cursor"),
	}
	// Clamp here so next_cursor is computed from the same page size the
	// service uses.
	if f.Limit == 0 {
		f.Limit = 50
	}
	if f.Limit > 200 {
		f.Limit = 200
	}
	sites, err := s.sites.List(r.Context(), actorFromRequest(r), f)
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	out := siteListResponse{Items: make([]siteResponse, 0, len(sites))}
	for i := range sites {
		out.Items = append(out.Items, toSiteResponse(&sites[i], nil))
	}
	if len(out.Items) == f.Limit {
		out.NextCursor = sites[len(sites)-1].ID
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateSite(w http.ResponseWriter, r *http.Request) {
	var req createSiteRequest
	if err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to parse body")
		return
	}
	actor := actorFromRequest(r)
	teamID := req.TeamID
	if teamID == "" {
		teamID = soleWritableTeam(actor)
		if teamID == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "team_id is required")
			return
		}
	}
	si, err := s.sites.Create(r.Context(), actor, site.CreateInput{
		TeamID:  teamID,
		NodeID:  req.NodeID,
		Slug:    req.Slug,
		Name:    req.Name,
		Type:    site.Type(req.Type),
		Spec:    req.Spec,
		Limits:  req.Limits,
		Domains: req.Domains,
		Env:     req.Env,
		Secrets: req.Secrets,
	})
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	domains, _ := s.sites.Domains(r.Context(), actor, si.ID)
	writeJSON(w, http.StatusCreated, toSiteResponse(si, domains))
}

func (s *Server) handleGetSite(w http.ResponseWriter, r *http.Request) {
	actor := actorFromRequest(r)
	si, err := s.sites.Get(r.Context(), actor, r.PathValue("siteId"))
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	domains, err := s.sites.Domains(r.Context(), actor, si.ID)
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toSiteResponse(si, domains))
}

func (s *Server) handleUpdateSite(w http.ResponseWriter, r *http.Request) {
	var req updateSiteRequest
	if err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to parse body")
		return
	}
	actor := actorFromRequest(r)
	si, err := s.sites.Update(r.Context(), actor, r.PathValue("siteId"), site.UpdateInput{
		Name:         req.Name,
		Spec:         req.Spec,
		Limits:       req.Limits,
		DesiredState: req.DesiredState,
	})
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	domains, _ := s.sites.Domains(r.Context(), actor, si.ID)
	writeJSON(w, http.StatusOK, toSiteResponse(si, domains))
}

func (s *Server) handleDeleteSite(w http.ResponseWriter, r *http.Request) {
	if err := s.sites.Delete(r.Context(), actorFromRequest(r), r.PathValue("siteId")); err != nil {
		s.writeSiteError(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// ---- Deployment request types -------------------------------------------

type createDeploymentRequest struct {
	SourceKind string `json:"source_kind"`
	SourceRef  string `json:"source_ref,omitempty"`
	Image      string `json:"image,omitempty"`
}

// ---- Deployment handlers ------------------------------------------------

func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "limit must be a positive integer")
			return
		}
		limit = n
	}
	if limit == 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	deps, err := s.sites.ListDeployments(r.Context(), actorFromRequest(r), r.PathValue("siteId"), limit, r.URL.Query().Get("cursor"))
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(deps))
	for _, d := range deps {
		item := map[string]any{
			"id":           d.ID,
			"site_id":      d.SiteID,
			"revision":     d.Revision,
			"source_kind":  d.SourceKind,
			"source_ref":   d.SourceRef,
			"image":        d.Image,
			"status":       d.Status,
			"triggered_by": d.TriggeredBy,
			"created_at":   d.CreatedAt.UTC().Format(time.RFC3339),
		}
		if d.StartedAt != nil {
			item["started_at"] = d.StartedAt.UTC().Format(time.RFC3339)
		}
		if d.FinishedAt != nil {
			item["finished_at"] = d.FinishedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	resp := map[string]any{"items": out}
	if len(out) == limit {
		resp["next_cursor"] = deps[len(deps)-1].CreatedAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateDeployment(w http.ResponseWriter, r *http.Request) {
	var req createDeploymentRequest
	if err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to parse body")
		return
	}
	d, err := s.sites.CreateDeployment(r.Context(), actorFromRequest(r), r.PathValue("siteId"), deploy.CreateRequest{
		SiteID:      r.PathValue("siteId"),
		SourceKind:  deploy.SourceKind(req.SourceKind),
		SourceRef:   req.SourceRef,
		Image:       req.Image,
		TriggeredBy: "user", // TODO: get from actor
	})
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"id":         d.ID,
		"site_id":    d.SiteID,
		"revision":   d.Revision,
		"status":     d.Status,
		"created_at": d.CreatedAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleRollbackDeployment(w http.ResponseWriter, r *http.Request) {
	rev, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil || rev < 1 {
		writeError(w, http.StatusUnprocessableEntity, "invalid_request", "revision must be a positive integer")
		return
	}
	d, err := s.sites.Rollback(r.Context(), actorFromRequest(r), r.PathValue("siteId"), rev)
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, deploymentResponse(d))
}

// deploymentResponse matches the Deployment schema in api/openapi.yaml.
func deploymentResponse(d *deploy.Deployment) map[string]any {
	out := map[string]any{
		"id":           d.ID,
		"site_id":      d.SiteID,
		"revision":     d.Revision,
		"source_kind":  d.SourceKind,
		"source_ref":   d.SourceRef,
		"image":        d.Image,
		"status":       d.Status,
		"triggered_by": d.TriggeredBy,
		"created_at":   d.CreatedAt.UTC().Format(time.RFC3339),
	}
	if d.StartedAt != nil {
		out["started_at"] = d.StartedAt.UTC().Format(time.RFC3339)
	}
	if d.FinishedAt != nil {
		out["finished_at"] = d.FinishedAt.UTC().Format(time.RFC3339)
	}
	return out
}

// ---- Logs and stats handlers --------------------------------------------

func (s *Server) handleStreamLogs(w http.ResponseWriter, r *http.Request) {
	tail := 200
	if v := r.URL.Query().Get("tail"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid_request", "tail must be a non-negative integer")
			return
		}
		tail = n
	}
	follow := true
	if v := r.URL.Query().Get("follow"); v != "" {
		follow = v == "true"
	}
	since := time.Time{}
	if v := r.URL.Query().Get("since"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			since = t
		}
	}
	q := r.URL.Query().Get("q")

	actor := actorFromRequest(r)
	if _, err := s.sites.Get(r.Context(), actor, r.PathValue("siteId")); err != nil {
		s.writeSiteError(w, err)
		return
	}

	container := r.URL.Query().Get("container")
	lines, err := s.obs.StreamLogs(r.Context(), r.PathValue("siteId"), container, follow, tail, since, q)
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, _ := w.(http.Flusher)
	flusher.Flush()
	for line := range lines {
		evt := map[string]any{
			"id":        line.ID,
			"site_id":   line.SiteID,
			"container": line.Container,
			"at":        line.At.UTC().Format(time.RFC3339),
			"stream":    line.Stream,
			"line":      line.Line,
		}
		data, _ := json.Marshal(evt)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}
}

func (s *Server) handleGetStats(w http.ResponseWriter, r *http.Request) {
	actor := actorFromRequest(r)
	if _, err := s.sites.Get(r.Context(), actor, r.PathValue("siteId")); err != nil {
		s.writeSiteError(w, err)
		return
	}
	container := r.URL.Query().Get("container")
	since := time.Time{}
	if v := r.URL.Query().Get("since"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			since = t
		}
	}
	samples, err := s.obs.StreamStats(r.Context(), r.PathValue("siteId"), container, since)
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	out := make([]map[string]any, 0)
	for sample := range samples {
		out = append(out, map[string]any{
			"id":        sample.ID,
			"site_id":   sample.SiteID,
			"container": sample.Container,
			"at":        sample.At.UTC().Format(time.RFC3339),
			"cpu_milli": sample.CPUMilli,
			"mem_bytes": sample.MemBytes,
			"net_rx":    sample.NetRx,
			"net_tx":    sample.NetTx,
			"blk_r":     sample.BlkR,
			"blk_w":     sample.BlkW,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"samples": out})
}

// ---- Git source management handlers ---------------------------------------

// createGitSourceRequest matches api/openapi.yaml GitSourceCreate.
type createGitSourceRequest struct {
	Provider      string `json:"provider"`
	RepoURL       string `json:"repo_url"`
	Branch        string `json:"branch,omitempty"`
	WebhookSecret string `json:"webhook_secret,omitempty"`
}

// gitSourceResponse matches api/openapi.yaml GitSource. Write-only fields
// (deploy key, webhook secret) are never returned.
type gitSourceResponse struct {
	ID         string `json:"id"`
	SiteID     string `json:"site_id"`
	Provider   string `json:"provider"`
	RepoURL    string `json:"repo_url"`
	Branch     string `json:"branch"`
	AutoDeploy bool   `json:"auto_deploy"`
	CreatedAt  string `json:"created_at"`
}

func toGitSourceResponse(gs *site.GitSource) gitSourceResponse {
	return gitSourceResponse{
		ID:         gs.ID,
		SiteID:     gs.SiteID,
		Provider:   string(gs.Provider),
		RepoURL:    gs.RepoURL,
		Branch:     gs.Branch,
		AutoDeploy: gs.AutoDeploy,
		CreatedAt:  gs.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func (s *Server) handleCreateGitSource(w http.ResponseWriter, r *http.Request) {
	var req createGitSourceRequest
	if err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to parse git source")
		return
	}
	if req.Provider == "" {
		writeError(w, http.StatusBadRequest, "git_sources.invalid_input", "provider is required")
		return
	}
	if req.RepoURL == "" {
		writeError(w, http.StatusBadRequest, "git_sources.invalid_input", "repo_url is required")
		return
	}
	gs, err := s.sites.CreateGitSource(r.Context(), actorFromRequest(r), r.PathValue("siteId"), site.CreateGitSourceInput{
		Provider:      site.Provider(req.Provider),
		RepoURL:       req.RepoURL,
		Branch:        req.Branch,
		WebhookSecret: req.WebhookSecret,
	})
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toGitSourceResponse(gs))
}

func (s *Server) handleListGitSources(w http.ResponseWriter, r *http.Request) {
	sources, err := s.sites.ListGitSources(r.Context(), actorFromRequest(r), r.PathValue("siteId"))
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	out := make([]gitSourceResponse, 0, len(sources))
	for i := range sources {
		out = append(out, toGitSourceResponse(&sources[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// ---- Incidents handler -----------------------------------------------------

func (s *Server) handleListIncidents(w http.ResponseWriter, r *http.Request) {
	if s.obs == nil {
		writeError(w, http.StatusServiceUnavailable, "obs.unavailable", "observability is not configured")
		return
	}
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "limit must be a positive integer")
			return
		}
		limit = n
	}
	if limit == 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	// Authorize against the Site first.
	if _, err := s.sites.Get(r.Context(), actorFromRequest(r), r.PathValue("siteId")); err != nil {
		s.writeSiteError(w, err)
		return
	}
	incs, err := s.obs.ListIncidents(r.Context(), r.PathValue("siteId"), limit, r.URL.Query().Get("cursor"))
	if err != nil {
		s.logger.Error("list incidents failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	out := make([]map[string]any, 0, len(incs))
	for _, inc := range incs {
		item := map[string]any{
			"id":            inc.ID,
			"site_id":       inc.SiteID,
			"node_id":       inc.NodeID,
			"container":     inc.Container,
			"kind":          inc.Kind,
			"exit_code":     inc.ExitCode,
			"oom_killed":    inc.OomKilled,
			"restart_count": inc.RestartCount,
			"last_logs":     inc.LastLogs,
			"last_stats":    inc.LastStats,
			"at":            inc.At.UTC().Format(time.RFC3339),
		}
		if inc.ExitCode == nil {
			item["exit_code"] = nil
		}
		if inc.LastLogs == nil {
			item["last_logs"] = []string{}
		}
		if inc.LastStats == nil {
			item["last_stats"] = []map[string]any{}
		}
		out = append(out, item)
	}
	resp := map[string]any{"items": out}
	if len(out) == limit {
		resp["next_cursor"] = incs[len(incs)-1].At.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---- helpers --------------------------------------------------------------

// decodeStrict decodes exactly one JSON object and rejects unknown fields.
func decodeStrict(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after the JSON object")
	}
	return nil
}

// actorFromRequest builds a Site actor from the authenticated user and the
// memberships attached by requireAuth.
func actorFromRequest(r *http.Request) site.Actor {
	roles := map[string]string{}
	for _, m := range MembershipsFromCtx(r) {
		roles[m.TeamID] = m.Role
	}
	a := site.Actor{Roles: roles}
	if u := UserFromCtx(r); u != nil {
		a.UserID = u.ID
	}
	return a
}

// soleWritableTeam returns the caller's only writable team, or "" when there
// are none or several (in which case team_id must be supplied).
func soleWritableTeam(a site.Actor) string {
	var found string
	for teamID, role := range a.Roles {
		if !site.CanWrite(role) {
			continue
		}
		if found != "" {
			return ""
		}
		found = teamID
	}
	return found
}

func toSiteResponse(si *site.Site, domains []site.Domain) siteResponse {
	out := siteResponse{
		ID:           si.ID,
		TeamID:       si.TeamID,
		NodeID:       si.NodeID,
		ParentSiteID: si.ParentSiteID,
		Slug:         si.Slug,
		Name:         si.Name,
		Type:         string(si.Type),
		State:        string(si.State),
		DesiredState: string(si.Desired),
		Spec:         si.Spec,
		SpecRevision: si.SpecRevision,
		Limits:       si.Limits,
		CreatedAt:    si.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:    si.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if len(si.Spec) == 0 {
		out.Spec = json.RawMessage(`{}`)
	}
	for _, d := range domains {
		out.Domains = append(out.Domains, d.Hostname)
	}
	return out
}

// ---- Domain management request types -------------------------------------

type addDomainRequest struct {
	Hostname string `json:"hostname"`
}

// ---- Domain management handlers ------------------------------------------

func (s *Server) handleAddDomain(w http.ResponseWriter, r *http.Request) {
	var req addDomainRequest
	if err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to parse body")
		return
	}
	if err := s.sites.AddDomain(r.Context(), actorFromRequest(r), r.PathValue("siteId"), req.Hostname); err != nil {
		s.writeSiteError(w, err)
		return
	}
	domains, _ := s.sites.Domains(r.Context(), actorFromRequest(r), r.PathValue("siteId"))
	writeJSON(w, http.StatusCreated, toDomainResponse(domains))
}

func (s *Server) handleRemoveDomain(w http.ResponseWriter, r *http.Request) {
	if err := s.sites.RemoveDomain(r.Context(), actorFromRequest(r), r.PathValue("siteId"), r.PathValue("domainId")); err != nil {
		s.writeSiteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSetPrimaryDomain(w http.ResponseWriter, r *http.Request) {
	if err := s.sites.SetPrimaryDomain(r.Context(), actorFromRequest(r), r.PathValue("siteId"), r.PathValue("domainId")); err != nil {
		s.writeSiteError(w, err)
		return
	}
	domains, _ := s.sites.Domains(r.Context(), actorFromRequest(r), r.PathValue("siteId"))
	writeJSON(w, http.StatusOK, toDomainResponse(domains))
}

type domainResponse struct {
	ID         string `json:"id"`
	Hostname   string `json:"hostname"`
	IsPrimary  bool   `json:"is_primary"`
	TLSMode    string `json:"tls_mode"`
	PathPrefix string `json:"path_prefix"`
}

func toDomainResponse(domains []site.Domain) []domainResponse {
	out := make([]domainResponse, 0, len(domains))
	for _, d := range domains {
		out = append(out, domainResponse{
			ID:         d.ID,
			Hostname:   d.Hostname,
			IsPrimary:  d.IsPrimary,
			TLSMode:    d.TLSMode,
			PathPrefix: d.PathPrefix,
		})
	}
	return out
}

// ---- Volume management request types -------------------------------------

type createVolumeRequest struct {
	Name      string `json:"name"`
	MountPath string `json:"mount_path"`
	SizeMB    int    `json:"size_mb,omitempty"`
}

type volumeResponse struct {
	ID        string `json:"id"`
	SiteID    string `json:"site_id"`
	Name      string `json:"name"`
	MountPath string `json:"mount_path"`
	SizeMB    int    `json:"size_mb,omitempty"`
	BackedUp  bool   `json:"backed_up,omitempty"`
	CreatedAt string `json:"created_at"`
}

func toVolumeResponse(v *site.Volume) volumeResponse {
	return volumeResponse{
		ID:        v.ID,
		SiteID:    v.SiteID,
		Name:      v.Name,
		MountPath: v.MountPath,
		SizeMB:    v.SizeMB,
		BackedUp:  v.BackedUp,
		CreatedAt: v.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// ---- Volume management handlers ------------------------------------------

func (s *Server) handleCreateVolume(w http.ResponseWriter, r *http.Request) {
	var req createVolumeRequest
	if err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to parse body")
		return
	}
	v, err := s.sites.CreateVolume(r.Context(), actorFromRequest(r), r.PathValue("siteId"), site.CreateVolumeInput{
		Name:      req.Name,
		MountPath: req.MountPath,
		SizeMB:    req.SizeMB,
	})
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toVolumeResponse(v))
}

func (s *Server) handleListVolumes(w http.ResponseWriter, r *http.Request) {
	vols, err := s.sites.ListVolumes(r.Context(), actorFromRequest(r), r.PathValue("siteId"))
	if err != nil {
		s.writeSiteError(w, err)
		return
	}
	out := make([]volumeResponse, 0, len(vols))
	for i := range vols {
		out = append(out, toVolumeResponse(&vols[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handleRemoveVolume(w http.ResponseWriter, r *http.Request) {
	if err := s.sites.RemoveVolume(r.Context(), actorFromRequest(r), r.PathValue("siteId"), r.PathValue("volumeId")); err != nil {
		s.writeSiteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAttachVolume(w http.ResponseWriter, r *http.Request) {
	if err := s.sites.AttachVolume(r.Context(), actorFromRequest(r), r.PathValue("siteId"), r.PathValue("volumeId")); err != nil {
		s.writeSiteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDetachVolume(w http.ResponseWriter, r *http.Request) {
	if err := s.sites.DetachVolume(r.Context(), actorFromRequest(r), r.PathValue("siteId"), r.PathValue("volumeId")); err != nil {
		s.writeSiteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeSiteError maps Site service errors to stable API codes without leaking
// driver or SQL details.
func (s *Server) writeSiteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, site.ErrForbidden):
		writeError(w, http.StatusForbidden, "auth.forbidden", "you do not have access to this team")
	case errors.Is(err, site.ErrVolumeNotFound):
		writeError(w, http.StatusNotFound, "volume.not_found", err.Error())
	case errors.Is(err, site.ErrNotFound):
		writeError(w, http.StatusNotFound, "site.not_found", "site not found")
	case errors.Is(err, deploy.ErrDeploymentNotFound):
		writeError(w, http.StatusNotFound, "deployment.not_found", "deployment not found")
	case errors.Is(err, site.ErrVolumeConflict):
		writeError(w, http.StatusConflict, "volume.conflict", err.Error())
	case errors.Is(err, site.ErrConflict):
		writeError(w, http.StatusConflict, "site.conflict", "slug or hostname already in use")
	case errors.Is(err, site.ErrGitSourceConflict):
		writeError(w, http.StatusConflict, "git_sources.conflict", "a git source is already configured for this site")
	case errors.Is(err, site.ErrGitSourceNotFound):
		writeError(w, http.StatusNotFound, "git_sources.not_found", "git source not found")
	case errors.Is(err, site.ErrInvalidSpec), errors.Is(err, site.ErrInvalidInput):
		writeError(w, http.StatusUnprocessableEntity, "site.invalid_spec", err.Error())
	default:
		s.logger.Error("site operation failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}
