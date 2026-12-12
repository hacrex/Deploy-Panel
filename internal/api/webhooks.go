// Package api serves the DeployPanel control plane HTTP API.
//
// File: webhooks.go — inbound Git provider webhooks.
// GitHub / GitLab / Bitbucket / Gitea push webhooks are received here,
// verified against git_sources.webhook_secret, and turned into deployments
// through the site service. Every attempt is recorded in
// git_webhook_deliveries.

package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/core/site"
	"github.com/hacrex/Deploy-Panel/internal/deploy"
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
// git_sources.webhook_secret:
//
//	- GitHub:    X-Hub-Signature-256: sha256=hex(HMAC(secret, body))
//	- Gitea:     X-Gitea-Signature: sha256=hex(HMAC(secret, body)) (bare hex accepted too)
//	- GitLab:    X-Gitlab-Token: the secret compared in constant time
//	- generic:   X-Hub-Signature-256
//
// On success it enqueues a git deployment (triggered_by=webhook) and returns
// 202. Every attempt is recorded in git_webhook_deliveries with the
// responding status code and duration, even when verification fails.
func (s *Server) handleReceiveWebhook(w http.ResponseWriter, r *http.Request) {
	siteID := r.PathValue("siteId")
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to read webhook body")
		return
	}
	var req receiveWebhookRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to parse webhook")
		return
	}
	if siteID == "" {
		writeError(w, http.StatusNotFound, "site.not_found", "site not found")
		return
	}
	started := time.Now()

	respond := func(code int, codeID, message string) {
		durationMs := time.Since(started).Milliseconds()
		if err := s.sites.RecordWebhookDelivery(r.Context(), siteID, req.Provider, req.Event, req.DeliveryID, code, message, durationMs); err != nil {
			s.logger.Error("record webhook delivery", "err", err)
		}
		writeError(w, code, codeID, message)
	}

	if req.Provider == "" {
		respond(http.StatusBadRequest, "webhook.invalid_input", "provider is required")
		return
	}
	secret, err := s.sites.GitSourceSecret(r.Context(), siteID, req.Provider)
	switch {
	case errors.Is(err, site.ErrGitSourceNotFound):
		respond(http.StatusUnauthorized, "webhook.unconfigured", "no git source configured for this provider")
		return
	case err != nil:
		s.logger.Error("lookup git source", "site", siteID, "provider", req.Provider, "err", err)
		respond(http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !verifyWebhookSignature(req.Provider, secret, body, r.Header) {
		respond(http.StatusUnauthorized, "webhook.invalid_signature", "signature verification failed")
		return
	}

	d, err := s.sites.CreateDeploymentByWebhook(r.Context(), siteID, deploy.CreateRequest{
		SiteID:      siteID,
		SourceKind:  deploy.SourceGit,
		SourceRef:   extractSourceRef(req.Provider, req.Payload),
		TriggeredBy: "webhook",
	})
	if err != nil {
		s.logger.Error("webhook: create deployment", "site", siteID, "provider", req.Provider, "err", err)
		respond(http.StatusInternalServerError, "internal_error", "deployment could not be queued")
		return
	}
	durationMs := time.Since(started).Milliseconds()
	if err := s.sites.RecordWebhookDelivery(r.Context(), siteID, req.Provider, req.Event, req.DeliveryID, http.StatusAccepted, "", durationMs); err != nil {
		s.logger.Error("record webhook delivery", "err", err)
	}
	writeJSON(w, http.StatusAccepted, deploymentResponse(d))
}

// verifyWebhookSignature checks the provider's signature header over the raw
// request body using the site's webhook secret.
func verifyWebhookSignature(provider, secret string, body []byte, header http.Header) bool {
	if secret == "" {
		return false
	}
	switch provider {
	case "gitlab":
		// GitLab sends the secret token in X-Gitlab-Token rather than an HMAC.
		return subtle.ConstantTimeCompare([]byte(header.Get("X-Gitlab-Token")), []byte(secret)) == 1
	default:
		// GitHub: X-Hub-Signature-256; Gitea: X-Gitea-Signature; generic/bitbucket: X-Hub-Signature-256.
		sig := header.Get("X-Hub-Signature-256")
		if sig == "" {
			sig = header.Get("X-Gitea-Signature")
		}
		return verifyHMACSHA256(secret, body, sig)
	}
}

func verifyHMACSHA256(secret string, body []byte, sig string) bool {
	sig = strings.TrimPrefix(sig, "sha256=")
	if sig == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) == 1
}

// extractSourceRef derives "repo@sha" from a provider payload, best effort.
// An empty result is valid: the deployment is still queued with an unknown ref.
func extractSourceRef(provider string, payload json.RawMessage) string {
	var p map[string]any
	if err := json.Unmarshal(payload, &p); err != nil {
		return ""
	}
	var repo, sha string
	switch provider {
	case "github", "gitea", "generic":
		repo = payloadString(p, "repository", "full_name")
		sha = payloadString(p, "after")
	case "gitlab":
		repo = payloadString(p, "repository", "git_ssh_url")
		if repo == "" {
			repo = strings.TrimSuffix(payloadString(p, "repository", "homepage"), ".git")
		}
		sha = payloadString(p, "after")
	case "bitbucket":
		repo = payloadString(p, "repository", "full_name")
		sha = bitbucketHeadHash(p)
	}
	if repo == "" || sha == "" {
		return ""
	}
	return repo + "@" + sha
}

func payloadString(m map[string]any, keys ...string) string {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = mm[k]
	}
	s, _ := cur.(string)
	return s
}

func bitbucketHeadHash(p map[string]any) string {
	push, ok := p["push"].(map[string]any)
	if !ok {
		return ""
	}
	changes, ok := push["changes"].([]any)
	if !ok || len(changes) == 0 {
		return ""
	}
	first, ok := changes[0].(map[string]any)
	if !ok {
		return ""
	}
	newv, ok := first["new"].(map[string]any)
	if !ok {
		return ""
	}
	target, ok := newv["target"].(map[string]any)
	if !ok {
		return ""
	}
	hash, _ := target["hash"].(string)
	return hash
}
