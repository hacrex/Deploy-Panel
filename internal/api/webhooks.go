// Package api serves the DeployPanel control plane HTTP API.
//
// File: webhooks.go — inbound Git provider webhooks (F-D2 / F-D3, v0.2).
// GitHub / GitLab / Bitbucket / Gitea push webhooks are received here,
// verified against git_sources.webhook_secret, and turned into deployments
// through the site service. Contract stub today: returns 501.

package api

import (
	"encoding/json"
	"net/http"
)

// receiveWebhookRequest matches the /v1/sites/{siteId}/webhooks request body
// in api/openapi.yaml.
type receiveWebhookRequest struct {
	Provider   string          `json:"provider"`
	Event      string          `json:"event"`
	DeliveryID string          `json:"delivery_id,omitempty"`
	Payload    json.RawMessage `json:"payload"`
}

// handleReceiveWebhook receives an inbound webhook from a Git provider.
//
// Authentication: webhooks are not bearer/session authenticated; the caller
// proves ownership with an HMAC signature verified against
// git_sources.webhook_secret (TODO: signature verification and
// webhook_deliveries recording).
//
// On success it enqueues a deployment (source_kind git/buildpack/push,
// triggered_by=webhook) through s.sites.CreateDeployment and returns 202.
// Because there is no authenticated user, CreateDeployment's RBAC check needs
// a webhook-specific service method — also TODO.
func (s *Server) handleReceiveWebhook(w http.ResponseWriter, r *http.Request) {
	siteID := r.PathValue("siteId")
	var req receiveWebhookRequest
	if err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to parse webhook")
		return
	}
	if siteID == "" {
		writeError(w, http.StatusNotFound, "site.not_found", "site not found")
		return
	}
	// TODO:
	//   1. Look up git_sources for siteID; reject unknown provider or missing secret.
	//   2. Verify the provider HMAC signature against git_sources.webhook_secret.
	//   3. Record a webhook_delivery (event, status_code, duration_ms).
	//   4. Extract source_ref = "<repo>@<sha>" from req.Payload, pick
	//      source_kind = git (or buildpack after DetectBuildpack runs on the clone).
	//   5. d, err := s.sites.CreateDeploymentByWebhook(ctx, siteID, ...)
	//      -> 202 with the deployment record.
	writeError(w, http.StatusNotImplemented, "not_implemented", "git webhooks not yet implemented")
}
