package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/core/iam"
)

// loginRequest matches api/openapi.yaml LoginRequest.
type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	// TOTP is accepted by the schema for forward compatibility, but 2FA is not
	// implemented yet; non-empty values are rejected rather than silently ignored.
	TOTP string `json:"totp,omitempty"`
}

// meResponse matches api/openapi.yaml Me.
type meResponse struct {
	ID          string       `json:"id"`
	Email       string       `json:"email"`
	Memberships []membership `json:"memberships"`
}

type membership struct {
	TeamID string `json:"team_id"`
	Role   string `json:"role"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	status := "ok"
	code := http.StatusOK
	if s.ping != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.ping(ctx); err != nil {
			s.logger.Error("health: database check failed", "err", err)
			status = "degraded"
			code = http.StatusServiceUnavailable
		}
	}
	writeJSON(w, code, map[string]string{"status": status, "version": s.version})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to parse body")
		return
	}
	if req.Email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "email and password are required")
		return
	}
	if req.TOTP != "" {
		writeError(w, http.StatusBadRequest, "mfa_not_supported", "two-factor authentication is not supported yet")
		return
	}

	ip := s.clientIP(r)
	ses, plainToken, err := s.svc.Login(r.Context(), req.Email, req.Password, ip, r.UserAgent())
	if err != nil {
		var limitErr *iam.RateLimitedError
		switch {
		case errors.As(err, &limitErr):
			w.Header().Set("Retry-After", retryAfterSeconds(limitErr.RetryAfter))
			writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts, try again later")
		case errors.Is(err, iam.ErrInvalidCredentials), errors.Is(err, iam.ErrUserDisabled):
			// Disabled accounts return the same response as bad credentials so
			// login does not confirm which emails exist.
			writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid email or password")
		default:
			s.logger.Error("login failed", "err", err)
			writeError(w, http.StatusInternalServerError, "login_failed", "unable to sign in")
		}
		return
	}

	setSessionCookie(w, s.cfg, plainToken, ses.ExpiresAt)

	u, ms, err := s.svc.Me(r.Context(), ses)
	if err != nil {
		// Session was created but we can't load the user — log out and error.
		s.logger.Error("login: load user", "err", err)
		_ = s.svc.Logout(r.Context(), ses.TokenHash)
		clearSessionCookie(w, s.cfg)
		writeError(w, http.StatusInternalServerError, "login_failed", "unable to sign in")
		return
	}

	writeJSON(w, http.StatusOK, meResponse{
		ID:          u.ID,
		Email:       u.Email,
		Memberships: memberships(ms),
	})
}

// retryAfterSeconds rounds up so Retry-After never tells a client to retry early.
func retryAfterSeconds(d time.Duration) string {
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		secs = 1
	}
	return strconv.Itoa(secs)
}

func memberships(ms []iam.Membership) []membership {
	out := make([]membership, 0, len(ms))
	for _, m := range ms {
		out = append(out, membership{TeamID: m.TeamID, Role: m.Role})
	}
	return out
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	tokenHash, kind := s.extractToken(r)
	if tokenHash == "" || kind != "session" {
		writeError(w, http.StatusUnauthorized, "authentication_required", "no session to log out")
		return
	}
	if err := s.svc.Logout(r.Context(), tokenHash); err != nil {
		s.logger.Error("logout failed", "err", err)
		writeError(w, http.StatusInternalServerError, "logout_failed", "unable to log out")
		return
	}
	clearSessionCookie(w, s.cfg)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := UserFromCtx(r)
	ms := MembershipsFromCtx(r)
	if u == nil {
		writeError(w, http.StatusUnauthorized, "authentication_required", "no user on request")
		return
	}
	writeJSON(w, http.StatusOK, meResponse{
		ID:          u.ID,
		Email:       u.Email,
		Memberships: memberships(ms),
	})
}
