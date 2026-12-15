// Package api serves the DeployPanel control plane HTTP API. It is transport
// logic only: routing, middleware, request decoding and response encoding.
// Business logic lives in internal/core/iam. See docs/API_CONVENTIONS.md.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/config"
	"github.com/hacrex/Deploy-Panel/internal/core/iam"
	"github.com/hacrex/Deploy-Panel/internal/obs"
)

// maxBodyBytes caps request bodies so a single client cannot exhaust memory.
const maxBodyBytes = 1 << 20 // 1 MiB

// authService is the IAM surface the API handlers need. iam.Service satisfies it.
type authService interface {
	Login(ctx context.Context, email, password, ip, userAgent string) (*iam.Session, string, error)
	Logout(ctx context.Context, tokenHash string) error
	ValidateSession(ctx context.Context, tokenHash string) (*iam.Session, error)
	Me(ctx context.Context, ses *iam.Session) (*iam.User, []iam.Membership, error)
	GetUserByID(ctx context.Context, id string) (*iam.User, error)
	GetMemberships(ctx context.Context, userID string) ([]iam.Membership, error)
	ValidateAPIToken(ctx context.Context, tokenHash string) (*iam.APIToken, error)
}

// Server wires auth routes with middleware. It returns an http.Handler that
// cmd/dpd mounts on its mux.
type Server struct {
	mux     *http.ServeMux
	svc     authService
	cfg     *config.Config
	version string
	// ping checks the database for /healthz; nil skips the check.
	ping func(context.Context) error
	// sites is nil until the Site service is wired, which keeps the routes off.
	sites  siteService
	obs    obsService
	logger *slog.Logger
}

// Option customizes the API server.
type Option func(*Server)

// WithVersion reports the binary version from /healthz.
func WithVersion(v string) Option {
	return func(s *Server) {
		if v != "" {
			s.version = v
		}
	}
}

// WithDBPing makes /healthz report 503 when the database is unreachable.
func WithDBPing(fn func(context.Context) error) Option {
	return func(s *Server) { s.ping = fn }
}

// WithSites enables the /v1/sites routes on a Site service.
func WithSites(svc siteService) Option {
	return func(s *Server) { s.sites = svc }
}

// obsService is the observability surface for logs and stats.
type obsService interface {
	StreamLogs(ctx context.Context, siteID, container string, follow bool, tail int, since time.Time, q string) (<-chan obs.LogLine, error)
	StreamStats(ctx context.Context, siteID, container string, since time.Time) (<-chan obs.StatsSample, error)
	// ListIncidents returns crash snapshots for a Site.
	ListIncidents(ctx context.Context, siteID string, limit int, cursor string) ([]obs.Incident, error)
}

// WithObs enables log/stat streaming routes.
func WithObs(svc obsService) Option {
	return func(s *Server) { s.obs = svc }
}

// WithLogger sets the structured logger used for server-side errors.
func WithLogger(l *slog.Logger) Option {
	return func(s *Server) {
		if l != nil {
			s.logger = l
		}
	}
}

// New builds the API server. It does not bind a listener; cmd/dpd does that.
func New(svc authService, cfg *config.Config, opts ...Option) *Server {
	s := &Server{svc: svc, cfg: cfg, mux: http.NewServeMux(), version: "0.0.0-dev", logger: slog.Default()}
	for _, opt := range opts {
		opt(s)
	}
	s.routes()
	return s
}

// Handler returns the http.Handler with the common middleware applied.
func (s *Server) Handler() http.Handler {
	return s.recoverPanic(securityHeaders(limitBody(s.mux)))
}

func (s *Server) routes() {
	// Public (no auth)
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("POST /v1/auth/login", s.handleLogin)
	// Auth required
	s.mux.HandleFunc("POST /v1/auth/logout", s.requireAuth(s.handleLogout))
	s.mux.HandleFunc("GET /v1/me", s.requireAuth(s.handleMe))

	if s.sites != nil {
		s.mux.HandleFunc("GET /v1/sites", s.requireAuth(s.handleListSites))
		s.mux.HandleFunc("POST /v1/sites", s.requireAuth(s.handleCreateSite))
		s.mux.HandleFunc("GET /v1/sites/{siteId}", s.requireAuth(s.handleGetSite))
		s.mux.HandleFunc("PATCH /v1/sites/{siteId}", s.requireAuth(s.handleUpdateSite))
		s.mux.HandleFunc("DELETE /v1/sites/{siteId}", s.requireAuth(s.handleDeleteSite))
		s.mux.HandleFunc("POST /v1/sites/{siteId}/domains", s.requireAuth(s.handleAddDomain))
		s.mux.HandleFunc("DELETE /v1/sites/{siteId}/domains/{domainId}", s.requireAuth(s.handleRemoveDomain))
		s.mux.HandleFunc("PUT /v1/sites/{siteId}/domains/{domainId}/primary", s.requireAuth(s.handleSetPrimaryDomain))
		s.mux.HandleFunc("GET /v1/sites/{siteId}/deployments", s.requireAuth(s.handleListDeployments))
		s.mux.HandleFunc("POST /v1/sites/{siteId}/deployments", s.requireAuth(s.handleCreateDeployment))
		s.mux.HandleFunc("POST /v1/sites/{siteId}/deployments/{revision}/rollback", s.requireAuth(s.handleRollbackDeployment))
		// Volumes
		s.mux.HandleFunc("POST /v1/sites/{siteId}/volumes", s.requireAuth(s.handleCreateVolume))
		s.mux.HandleFunc("GET /v1/sites/{siteId}/volumes", s.requireAuth(s.handleListVolumes))
		s.mux.HandleFunc("DELETE /v1/sites/{siteId}/volumes/{volumeId}", s.requireAuth(s.handleRemoveVolume))
		s.mux.HandleFunc("POST /v1/sites/{siteId}/volumes/{volumeId}/attach", s.requireAuth(s.handleAttachVolume))
		s.mux.HandleFunc("POST /v1/sites/{siteId}/volumes/{volumeId}/detach", s.requireAuth(s.handleDetachVolume))
		// Webhooks are authenticated by provider HMAC (git_sources.webhook_secret),
		// not by bearer/session auth.
		s.mux.HandleFunc("POST /v1/sites/{siteId}/webhooks", s.handleReceiveWebhook)
		// Git sources and incidents require an authenticated caller.
		s.mux.HandleFunc("GET /v1/sites/{siteId}/git/sources", s.requireAuth(s.handleListGitSources))
		s.mux.HandleFunc("POST /v1/sites/{siteId}/git/sources", s.requireAuth(s.handleCreateGitSource))
		s.mux.HandleFunc("GET /v1/sites/{siteId}/incidents", s.requireAuth(s.handleListIncidents))
		s.mux.HandleFunc("GET /v1/sites/{siteId}/logs", s.requireAuth(s.handleStreamLogs))
		s.mux.HandleFunc("GET /v1/sites/{siteId}/stats", s.requireAuth(s.handleGetStats))
	}
}

// ctxKey is a private type for context values.
type ctxKey int

const (
	userCtxKey ctxKey = iota
	sessionCtxKey
)

// UserFromCtx returns the authenticated user, or nil if none.
func UserFromCtx(r *http.Request) *iam.User {
	u, _ := r.Context().Value(userCtxKey).(*iam.User)
	return u
}

// SessionFromCtx returns the authenticated session, or nil.
func SessionFromCtx(r *http.Request) *iam.Session {
	ses, _ := r.Context().Value(sessionCtxKey).(*iam.Session)
	return ses
}

// ---- middleware -----------------------------------------------------------

// requireAuth wraps a handler so it only runs for an authenticated caller.
// It accepts either the dp_session cookie or a Bearer API token.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tokenHash, kind := s.extractToken(r)
		if tokenHash == "" {
			writeError(w, http.StatusUnauthorized, "authentication_required", "log in or provide an API token")
			return
		}

		switch kind {
		case "session":
			ses, err := s.svc.ValidateSession(r.Context(), tokenHash)
			if err != nil {
				clearSessionCookie(w, s.cfg)
				if errors.Is(err, iam.ErrSessionExpired) || errors.Is(err, iam.ErrSessionRevoked) {
					writeError(w, http.StatusUnauthorized, "session_invalid", "session is no longer valid")
				} else {
					writeError(w, http.StatusUnauthorized, "authentication_required", "invalid session")
				}
				return
			}
			u, ms, err := s.svc.Me(r.Context(), ses)
			if err != nil {
				s.logger.Error("load user for session", "err", err)
				writeError(w, http.StatusUnauthorized, "authentication_required", "invalid session")
				return
			}
			r = r.WithContext(context.WithValue(context.WithValue(r.Context(), userCtxKey, u), sessionCtxKey, ses))
			// attach memberships for route handlers that need them
			r = r.WithContext(context.WithValue(r.Context(), membershipsCtxKey, ms))
			next(w, r)
		case "bearer":
			t, err := s.svc.ValidateAPIToken(r.Context(), tokenHash)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "authentication_required", "invalid api token")
				return
			}
			u, err := s.svc.GetUserByID(r.Context(), t.UserID)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "authentication_required", "token user not found")
				return
			}
			if u.Disabled {
				writeError(w, http.StatusUnauthorized, "authentication_required", "user disabled")
				return
			}
			ms, err := s.svc.GetMemberships(r.Context(), u.ID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "authentication_required", "could not load memberships")
				return
			}
			r = r.WithContext(context.WithValue(context.WithValue(r.Context(), userCtxKey, u), tokenCtxKey, t))
			r = r.WithContext(context.WithValue(r.Context(), membershipsCtxKey, ms))
			next(w, r)
		default:
			// Unknown token kind must fail closed, never fall through.
			writeError(w, http.StatusUnauthorized, "authentication_required", "log in or provide an API token")
		}
	}
}

// ---- common middleware ----------------------------------------------------

// limitBody caps every request body at maxBodyBytes.
func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

// securityHeaders sets conservative defaults for every API response.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// recoverPanic turns a handler panic into a 500 without leaking internals.
func (s *Server) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.logger.Error("panic serving request", "method", r.Method, "path", r.URL.Path, "panic", v)
				writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// extractToken returns the token hash to validate and its kind ("session" or "bearer").
// Cookie takes precedence when both are present.
func (s *Server) extractToken(r *http.Request) (string, string) {
	cookie, err := r.Cookie(s.cfg.SessionCookieName)
	if err == nil && cookie.Value != "" {
		return iam.HashToken(cookie.Value), "session"
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return iam.HashToken(strings.TrimPrefix(auth, "Bearer ")), "bearer"
	}
	return "", ""
}

// membershipsCtxKey carries the caller's memberships on the request context.
type membershipsCtxKeyT int

const membershipsCtxKey membershipsCtxKeyT = iota

// MembershipsFromCtx returns the caller's team memberships, or nil.
func MembershipsFromCtx(r *http.Request) []iam.Membership {
	ms, _ := r.Context().Value(membershipsCtxKey).([]iam.Membership)
	return ms
}

// tokenCtxKey carries the validated API token.
type tokenCtxKeyT int

const tokenCtxKey tokenCtxKeyT = 100

// APITokenFromCtx returns the validated API token, or nil.
func APITokenFromCtx(r *http.Request) *iam.APIToken {
	t, _ := r.Context().Value(tokenCtxKey).(*iam.APIToken)
	return t
}

// ---- response helpers -----------------------------------------------------

// writeJSON writes a JSON response with the given status code.
func writeJSON(w http.ResponseWriter, code int, v any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	return json.NewEncoder(w).Encode(v)
}

// writeError writes the standard Error envelope.
func writeError(w http.ResponseWriter, code int, codeID, message string) {
	writeJSON(w, code, map[string]any{
		"code":    codeID,
		"message": message,
	})
}

// setSessionCookie issues the dp_session cookie with the plain token.
func setSessionCookie(w http.ResponseWriter, cfg *config.Config, token string, expires time.Time) {
	maxAge := int(time.Until(expires).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	secure := !cfg.SessionInsecure
	cookie := http.Cookie{
		Name:     cfg.SessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
		Expires:  expires,
	}
	http.SetCookie(w, &cookie)
}

// clearSessionCookie removes the dp_session cookie. It mirrors the Secure and
// SameSite settings used when the cookie was set, or browsers may ignore it.
func clearSessionCookie(w http.ResponseWriter, cfg *config.Config) {
	http.SetCookie(w, &http.Cookie{
		Name:     cfg.SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   !cfg.SessionInsecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}

// clientIP returns the request's IP without port. Forwarding headers are only
// trusted when the direct peer is a configured trusted proxy, so a client
// cannot spoof its address to evade per-IP login limits.
func (s *Server) clientIP(r *http.Request) string {
	remote := hostOnly(r.RemoteAddr)
	if !s.isTrustedProxy(remote) {
		return remote
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			ip := strings.TrimSpace(parts[i])
			if ip == "" {
				continue
			}
			if !s.isTrustedProxy(hostOnly(ip)) {
				return hostOnly(ip)
			}
		}
	}
	if xr := strings.TrimSpace(r.Header.Get("X-Real-IP")); xr != "" {
		return hostOnly(xr)
	}
	return remote
}

func hostOnly(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

// isTrustedProxy reports whether ip matches one of DP_TRUSTED_PROXIES.
func (s *Server) isTrustedProxy(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, entry := range s.cfg.TrustedProxies {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if _, cidr, err := net.ParseCIDR(entry); err == nil {
			if cidr.Contains(parsed) {
				return true
			}
			continue
		}
		if t := net.ParseIP(entry); t != nil && t.Equal(parsed) {
			return true
		}
	}
	return false
}
