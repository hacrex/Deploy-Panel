package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/config"
	"github.com/hacrex/Deploy-Panel/internal/core/iam"
	"github.com/hacrex/Deploy-Panel/internal/core/site"
	"github.com/hacrex/Deploy-Panel/internal/deploy"
)

// mockAuthService implements authService with controllable behavior.
type mockAuthService struct {
	loginSess        *iam.Session
	loginToken       string
	loginErr         error
	logoutErr        error
	validateSess     *iam.Session
	validateSessErr  error
	meUser           *iam.User
	meMemberships    []iam.Membership
	meErr            error
	validateToken    *iam.APIToken
	validateTokenErr error
	loginCalled      bool
	logoutCalled     bool
	lastLoginEmail   string
	lastLoginIP      string
}

func (m *mockAuthService) Login(ctx context.Context, email, password, ip, userAgent string) (*iam.Session, string, error) {
	m.loginCalled = true
	m.lastLoginEmail = email
	m.lastLoginIP = ip
	return m.loginSess, m.loginToken, m.loginErr
}
func (m *mockAuthService) Logout(ctx context.Context, tokenHash string) error {
	m.logoutCalled = true
	return m.logoutErr
}
func (m *mockAuthService) ValidateSession(ctx context.Context, tokenHash string) (*iam.Session, error) {
	return m.validateSess, m.validateSessErr
}
func (m *mockAuthService) Me(ctx context.Context, ses *iam.Session) (*iam.User, []iam.Membership, error) {
	return m.meUser, m.meMemberships, m.meErr
}
func (m *mockAuthService) GetUserByID(ctx context.Context, id string) (*iam.User, error) {
	return m.meUser, nil
}
func (m *mockAuthService) GetMemberships(ctx context.Context, userID string) ([]iam.Membership, error) {
	return m.meMemberships, nil
}
func (m *mockAuthService) ValidateAPIToken(ctx context.Context, tokenHash string) (*iam.APIToken, error) {
	return m.validateToken, m.validateTokenErr
}

type responseRecorder struct {
	header http.Header
	code   int
	body   *strings.Builder
}

func (rr *responseRecorder) Header() http.Header { return rr.header }
func (rr *responseRecorder) Write(b []byte) (int, error) {
	return rr.body.Write(b)
}
func (rr *responseRecorder) WriteHeader(code int) { rr.code = code }

// serve runs the request through the server mux and returns the response.
func serve(s *Server, method, path, body string, cookies []*http.Cookie, auth string) *http.Response {
	r, _ := http.NewRequest(method, path, strings.NewReader(body))
	for _, c := range cookies {
		r.AddCookie(c)
	}
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	r.RemoteAddr = "127.0.0.1:54321"
	rr := &responseRecorder{header: make(http.Header), body: &strings.Builder{}}
	s.mux.ServeHTTP(rr, r)
	resp := &http.Response{
		StatusCode: rr.code,
		Header:     rr.header,
		Body:       io.NopCloser(strings.NewReader(rr.body.String())),
		Request:    r,
	}
	// Capture Set-Cookie headers for the jar.
	resp.Header = rr.header
	return resp
}

func bodyString(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newServer(t *testing.T, svc authService) *Server {
	t.Helper()
	if svc == nil {
		svc = &mockAuthService{}
	}
	return New(svc, &config.Config{
		SessionCookieName: "dp_session",
		SessionLifetime:   24 * time.Hour,
		SessionInsecure:   true,
	})
}

func TestLoginSuccess(t *testing.T) {
	m := &mockAuthService{
		loginSess:     &iam.Session{ID: "s1", UserID: "u1", ExpiresAt: time.Now().UTC().Add(time.Hour)},
		loginToken:    "abc123",
		meUser:        &iam.User{ID: "u1", Email: "alice@example.com"},
		meMemberships: []iam.Membership{{TeamID: "t1", Role: "admin"}},
	}
	s := newServer(t, m)

	resp := serve(s, "POST", "/v1/auth/login", `{"email":"alice@example.com","password":"secret"}`, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login: status %d, body %s", resp.StatusCode, bodyString(t, resp))
	}
	if !m.loginCalled {
		t.Error("Login not called")
	}
	if m.lastLoginEmail != "alice@example.com" || m.lastLoginIP != "127.0.0.1" {
		t.Errorf("login called with email=%q ip=%q", m.lastLoginEmail, m.lastLoginIP)
	}
	// Cookie set.
	cookies := resp.Cookies()
	found := false
	for _, c := range cookies {
		if c.Name == "dp_session" && c.Value == "abc123" && c.HttpOnly && c.Path == "/" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected dp_session cookie with abc123, got %+v", cookies)
	}
	body := bodyString(t, resp)
	if !strings.Contains(body, `"id":"u1"`) || !strings.Contains(body, `"email":"alice@example.com"`) {
		t.Errorf("unexpected body: %s", body)
	}
}

func TestLoginInvalidCredentials(t *testing.T) {
	m := &mockAuthService{loginErr: iam.ErrInvalidCredentials}
	s := newServer(t, m)

	resp := serve(s, "POST", "/v1/auth/login", `{"email":"alice@example.com","password":"wrong"}`, nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	body := bodyString(t, resp)
	if !strings.Contains(body, `"code":"invalid_credentials"`) {
		t.Errorf("unexpected body: %s", body)
	}
}

func TestLoginMissingFields(t *testing.T) {
	m := &mockAuthService{}
	s := newServer(t, m)

	resp := serve(s, "POST", "/v1/auth/login", `{"email":"alice@example.com"}`, nil, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
}

func TestLogoutSuccess(t *testing.T) {
	m := &mockAuthService{}
	s := newServer(t, m)

	resp := serve(s, "POST", "/v1/auth/logout", "", []*http.Cookie{{Name: "dp_session", Value: "token-xyz"}}, "")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout: status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	if !m.logoutCalled {
		t.Error("Logout not called")
	}
	// Cookie cleared.
	cleared := false
	for _, c := range resp.Cookies() {
		if c.Name == "dp_session" && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Errorf("expected cleared dp_session cookie, got %+v", resp.Cookies())
	}
}

func TestLogoutNoSession(t *testing.T) {
	m := &mockAuthService{}
	s := newServer(t, m)

	resp := serve(s, "POST", "/v1/auth/logout", "", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
}

func TestMeWithSession(t *testing.T) {
	m := &mockAuthService{
		validateSess:  &iam.Session{UserID: "u1"},
		meUser:        &iam.User{ID: "u1", Email: "bob@example.com"},
		meMemberships: []iam.Membership{{TeamID: "t1", Role: "developer"}},
	}
	s := newServer(t, m)

	resp := serve(s, "GET", "/v1/me", "", []*http.Cookie{{Name: "dp_session", Value: "sess-tok"}}, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me: status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	body := bodyString(t, resp)
	if !strings.Contains(body, `"email":"bob@example.com"`) || !strings.Contains(body, `"role":"developer"`) {
		t.Errorf("unexpected body: %s", body)
	}
}

func TestMeNoAuth(t *testing.T) {
	m := &mockAuthService{}
	s := newServer(t, m)

	resp := serve(s, "GET", "/v1/me", "", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
}

func TestMeWithBearerToken(t *testing.T) {
	m := &mockAuthService{
		validateToken: &iam.APIToken{ID: "tk1", UserID: "u1"},
		meUser:        &iam.User{ID: "u1", Email: "carol@example.com"},
		meMemberships: []iam.Membership{{TeamID: "t1", Role: "billing"}},
	}
	s := newServer(t, m)

	resp := serve(s, "GET", "/v1/me", "", nil, "Bearer plain-token")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me bearer: status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
}

func TestMeSessionExpired(t *testing.T) {
	m := &mockAuthService{validateSessErr: iam.ErrSessionExpired}
	s := newServer(t, m)

	resp := serve(s, "GET", "/v1/me", "", []*http.Cookie{{Name: "dp_session", Value: "sess-tok"}}, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	body := bodyString(t, resp)
	if !strings.Contains(body, `"code":"session_invalid"`) {
		t.Errorf("unexpected body: %s", body)
	}
}

func TestHealthz(t *testing.T) {
	s := newServer(t, nil)
	resp := serve(s, "GET", "/healthz", "", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz: status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	body := bodyString(t, resp)
	if !strings.Contains(body, `"status":"ok"`) {
		t.Errorf("unexpected body: %s", body)
	}
}

func TestHealthzDegradedWhenDatabaseFails(t *testing.T) {
	s := newServer(t, nil)
	s.ping = func(context.Context) error { return io.ErrUnexpectedEOF }
	resp := serve(s, "GET", "/healthz", "", nil, "")
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("healthz: status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	if body := bodyString(t, resp); !strings.Contains(body, `"status":"degraded"`) {
		t.Errorf("unexpected body: %s", body)
	}
}

func TestHealthzVersionOption(t *testing.T) {
	s := New(&mockAuthService{}, &config.Config{SessionCookieName: "dp_session"}, WithVersion("1.2.3"))
	resp := serve(s, "GET", "/healthz", "", nil, "")
	if body := bodyString(t, resp); !strings.Contains(body, `"version":"1.2.3"`) {
		t.Errorf("unexpected body: %s", body)
	}
}

func TestLoginRateLimited(t *testing.T) {
	m := &mockAuthService{loginErr: &iam.RateLimitedError{RetryAfter: 90 * time.Second}}
	s := newServer(t, m)

	resp := serve(s, "POST", "/v1/auth/login", `{"email":"a@example.com","password":"x"}`, nil, "")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	if got := resp.Header.Get("Retry-After"); got != "90" {
		t.Errorf("Retry-After = %q, want 90", got)
	}
	if body := bodyString(t, resp); !strings.Contains(body, `"code":"rate_limited"`) {
		t.Errorf("unexpected body: %s", body)
	}
}

func TestLoginDisabledLooksLikeBadCredentials(t *testing.T) {
	m := &mockAuthService{loginErr: iam.ErrUserDisabled}
	s := newServer(t, m)

	resp := serve(s, "POST", "/v1/auth/login", `{"email":"a@example.com","password":"x"}`, nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	if body := bodyString(t, resp); !strings.Contains(body, `"code":"invalid_credentials"`) {
		t.Errorf("unexpected body: %s", body)
	}
}

func TestLoginRejectsTOTPUntilSupported(t *testing.T) {
	m := &mockAuthService{}
	s := newServer(t, m)

	resp := serve(s, "POST", "/v1/auth/login", `{"email":"a@example.com","password":"x","totp":"123456"}`, nil, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	if m.loginCalled {
		t.Error("Login must not be called when TOTP is unsupported")
	}
}

func TestInternalErrorsAreNotLeaked(t *testing.T) {
	m := &mockAuthService{loginErr: errors.New("sql: table users is locked")}
	s := newServer(t, m)

	resp := serve(s, "POST", "/v1/auth/login", `{"email":"a@example.com","password":"x"}`, nil, "")
	body := bodyString(t, resp)
	if strings.Contains(body, "sql:") || strings.Contains(body, "locked") {
		t.Errorf("internal error leaked: %s", body)
	}
}

func TestSecurityHeadersOnHandler(t *testing.T) {
	s := newServer(t, nil)
	r, _ := http.NewRequest("GET", "/healthz", nil)
	rr := &responseRecorder{header: make(http.Header), body: &strings.Builder{}}
	s.Handler().ServeHTTP(rr, r)
	if got := rr.header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if got := rr.header.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q", got)
	}
}

func TestClientIPIgnoresForwardedForFromUntrustedPeer(t *testing.T) {
	s := newServer(t, nil)
	r, _ := http.NewRequest("GET", "/healthz", nil)
	r.RemoteAddr = "198.51.100.7:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := s.clientIP(r); got != "198.51.100.7" {
		t.Errorf("clientIP = %q, want the direct peer", got)
	}
}

func TestClientIPTrustsConfiguredProxy(t *testing.T) {
	s := newServer(t, nil)
	s.cfg.TrustedProxies = []string{"127.0.0.0/8", "10.0.0.0/8"}
	r, _ := http.NewRequest("GET", "/healthz", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.9, 10.1.2.3")
	if got := s.clientIP(r); got != "203.0.113.9" {
		t.Errorf("clientIP = %q, want 203.0.113.9", got)
	}
}

// ---- Site route tests -----------------------------------------------------

type fakeSiteService struct {
	createFn           func(context.Context, site.Actor, site.CreateInput) (*site.Site, error)
	getFn              func(context.Context, site.Actor, string) (*site.Site, error)
	listFn             func(context.Context, site.Actor, site.ListFilter) ([]site.Site, error)
	updateFn           func(context.Context, site.Actor, string, site.UpdateInput) (*site.Site, error)
	deleteFn           func(context.Context, site.Actor, string) error
	domainsFn          func(context.Context, site.Actor, string) ([]site.Domain, error)
	addDomainFn        func(context.Context, site.Actor, string, string) error
	removeDomainFn     func(context.Context, site.Actor, string, string) error
	setPrimaryFn       func(context.Context, site.Actor, string, string) error
	listDeploymentsFn  func(context.Context, site.Actor, string, int, string) ([]deploy.Deployment, error)
	createDeploymentFn func(context.Context, site.Actor, string, deploy.CreateRequest) (*deploy.Deployment, error)
	rollbackFn         func(context.Context, site.Actor, string, int64) (*deploy.Deployment, error)
	createGitSourceFn  func(context.Context, site.Actor, string, site.CreateGitSourceInput) (*site.GitSource, error)
	listGitSourcesFn   func(context.Context, site.Actor, string) ([]site.GitSource, error)
	gitSourceSecretFn  func(string, string) (string, error)
	createWebhookFn    func(context.Context, string, deploy.CreateRequest) (*deploy.Deployment, error)
	recordWebhookFn    func(context.Context, string, string, string, string, int, string, int64) error
	attachVolumeFn     func(context.Context, site.Actor, string, string) error
	detachVolumeFn     func(context.Context, site.Actor, string, string) error
	createVolumeFn     func(context.Context, site.Actor, string, site.CreateVolumeInput) (*site.Volume, error)
	listVolumesFn      func(context.Context, site.Actor, string) ([]site.Volume, error)
	removeVolumeFn     func(context.Context, site.Actor, string, string) error
}

func (f *fakeSiteService) Create(ctx context.Context, a site.Actor, in site.CreateInput) (*site.Site, error) {
	if f.createFn == nil {
		return nil, errors.New("Create not expected")
	}
	return f.createFn(ctx, a, in)
}
func (f *fakeSiteService) Get(ctx context.Context, a site.Actor, id string) (*site.Site, error) {
	if f.getFn == nil {
		return nil, errors.New("Get not expected")
	}
	return f.getFn(ctx, a, id)
}
func (f *fakeSiteService) List(ctx context.Context, a site.Actor, fl site.ListFilter) ([]site.Site, error) {
	if f.listFn == nil {
		return nil, errors.New("List not expected")
	}
	return f.listFn(ctx, a, fl)
}
func (f *fakeSiteService) Update(ctx context.Context, a site.Actor, id string, in site.UpdateInput) (*site.Site, error) {
	if f.updateFn == nil {
		return nil, errors.New("Update not expected")
	}
	return f.updateFn(ctx, a, id, in)
}
func (f *fakeSiteService) Delete(ctx context.Context, a site.Actor, id string) error {
	if f.deleteFn == nil {
		return errors.New("Delete not expected")
	}
	return f.deleteFn(ctx, a, id)
}
func (f *fakeSiteService) Domains(ctx context.Context, a site.Actor, id string) ([]site.Domain, error) {
	if f.domainsFn == nil {
		return nil, nil
	}
	return f.domainsFn(ctx, a, id)
}
func (f *fakeSiteService) AddDomain(ctx context.Context, a site.Actor, siteID, hostname string) error {
	if f.addDomainFn == nil {
		return errors.New("AddDomain not expected")
	}
	return f.addDomainFn(ctx, a, siteID, hostname)
}
func (f *fakeSiteService) RemoveDomain(ctx context.Context, a site.Actor, siteID, domainID string) error {
	if f.removeDomainFn == nil {
		return errors.New("RemoveDomain not expected")
	}
	return f.removeDomainFn(ctx, a, siteID, domainID)
}
func (f *fakeSiteService) SetPrimaryDomain(ctx context.Context, a site.Actor, siteID, domainID string) error {
	if f.setPrimaryFn == nil {
		return errors.New("SetPrimaryDomain not expected")
	}
	return f.setPrimaryFn(ctx, a, siteID, domainID)
}
func (f *fakeSiteService) ListDeployments(ctx context.Context, a site.Actor, siteID string, limit int, cursor string) ([]deploy.Deployment, error) {
	if f.listDeploymentsFn == nil {
		return nil, nil
	}
	return f.listDeploymentsFn(ctx, a, siteID, limit, cursor)
}
func (f *fakeSiteService) CreateGitSource(ctx context.Context, a site.Actor, siteID string, in site.CreateGitSourceInput) (*site.GitSource, error) {
	if f.createGitSourceFn == nil {
		return nil, errors.New("CreateGitSource not expected")
	}
	return f.createGitSourceFn(ctx, a, siteID, in)
}
func (f *fakeSiteService) ListGitSources(ctx context.Context, a site.Actor, siteID string) ([]site.GitSource, error) {
	if f.listGitSourcesFn == nil {
		return nil, nil
	}
	return f.listGitSourcesFn(ctx, a, siteID)
}
func (f *fakeSiteService) GitSourceSecret(ctx context.Context, siteID string, provider string) (string, error) {
	if f.gitSourceSecretFn == nil {
		return "", errors.New("GitSourceSecret not expected")
	}
	return f.gitSourceSecretFn(siteID, provider)
}
func (f *fakeSiteService) CreateDeploymentByWebhook(ctx context.Context, siteID string, req deploy.CreateRequest) (*deploy.Deployment, error) {
	if f.createWebhookFn == nil {
		return nil, errors.New("CreateDeploymentByWebhook not expected")
	}
	return f.createWebhookFn(ctx, siteID, req)
}
func (f *fakeSiteService) RecordWebhookDelivery(ctx context.Context, siteID string, provider string, event string, deliveryID string, statusCode int, errMsg string, durationMs int64) error {
	if f.recordWebhookFn == nil {
		return nil
	}
	return f.recordWebhookFn(ctx, siteID, provider, event, deliveryID, statusCode, errMsg, durationMs)
}
func (f *fakeSiteService) Rollback(ctx context.Context, a site.Actor, siteID string, targetRevision int64) (*deploy.Deployment, error) {
	if f.rollbackFn == nil {
		return nil, errors.New("Rollback not expected")
	}
	return f.rollbackFn(ctx, a, siteID, targetRevision)
}
func (f *fakeSiteService) AttachVolume(ctx context.Context, a site.Actor, siteID, volumeID string) error {
	if f.attachVolumeFn == nil {
		return errors.New("AttachVolume not expected")
	}
	return f.attachVolumeFn(ctx, a, siteID, volumeID)
}
func (f *fakeSiteService) DetachVolume(ctx context.Context, a site.Actor, siteID, volumeID string) error {
	if f.detachVolumeFn == nil {
		return errors.New("DetachVolume not expected")
	}
	return f.detachVolumeFn(ctx, a, siteID, volumeID)
}
func (f *fakeSiteService) CreateVolume(ctx context.Context, a site.Actor, siteID string, in site.CreateVolumeInput) (*site.Volume, error) {
	if f.createVolumeFn == nil {
		return nil, errors.New("CreateVolume not expected")
	}
	return f.createVolumeFn(ctx, a, siteID, in)
}
func (f *fakeSiteService) ListVolumes(ctx context.Context, a site.Actor, siteID string) ([]site.Volume, error) {
	if f.listVolumesFn == nil {
		return nil, errors.New("ListVolumes not expected")
	}
	return f.listVolumesFn(ctx, a, siteID)
}
func (f *fakeSiteService) RemoveVolume(ctx context.Context, a site.Actor, siteID, volumeID string) error {
	if f.removeVolumeFn == nil {
		return errors.New("RemoveVolume not expected")
	}
	return f.removeVolumeFn(ctx, a, siteID, volumeID)
}
func (f *fakeSiteService) CreateDeployment(ctx context.Context, a site.Actor, siteID string, req deploy.CreateRequest) (*deploy.Deployment, error) {
	if f.createDeploymentFn == nil {
		return nil, errors.New("CreateDeployment not expected")
	}
	return f.createDeploymentFn(ctx, a, siteID, req)
}

var _ siteService = (*fakeSiteService)(nil)

func authedMock() *mockAuthService {
	return &mockAuthService{
		validateSess:  &iam.Session{UserID: "u1"},
		meUser:        &iam.User{ID: "u1", Email: "owner@example.com"},
		meMemberships: []iam.Membership{{TeamID: "t1", Role: "owner"}},
	}
}

func siteServer(t *testing.T, fake *fakeSiteService) *Server {
	t.Helper()
	return New(authedMock(), &config.Config{SessionCookieName: "dp_session", SessionInsecure: true}, WithSites(fake))
}

func TestCreateSiteRoute(t *testing.T) {
	var gotInput site.CreateInput
	var gotActor site.Actor
	fake := &fakeSiteService{
		createFn: func(_ context.Context, a site.Actor, in site.CreateInput) (*site.Site, error) {
			gotActor, gotInput = a, in
			return &site.Site{ID: "s1", TeamID: in.TeamID, Slug: in.Slug, Name: in.Name, Type: in.Type,
				State: site.StateDraft, Desired: site.DesiredRunning, Spec: in.Spec, SpecRevision: 1,
				CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}, nil
		},
		domainsFn: func(context.Context, site.Actor, string) ([]site.Domain, error) {
			return []site.Domain{{Hostname: "app.example.com", IsPrimary: true}}, nil
		},
	}
	s := siteServer(t, fake)
	body := `{"slug":"app","name":"App","type":"container","spec":{"image":"nginx:alpine","port":8080},"domains":["app.example.com"]}`
	resp := serve(s, "POST", "/v1/sites", body, []*http.Cookie{{Name: "dp_session", Value: "tok"}}, "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	if gotInput.TeamID != "t1" {
		t.Errorf("team_id = %q, want the caller's only writable team", gotInput.TeamID)
	}
	if gotActor.UserID != "u1" || gotActor.Role("t1") != "owner" {
		t.Errorf("actor = %+v", gotActor)
	}
	out := bodyString(t, resp)
	if !strings.Contains(out, `"hostname"`) && !strings.Contains(out, `"domains":["app.example.com"]`) {
		t.Errorf("domains missing: %s", out)
	}
}

func TestCreateSiteAcceptsSecrets(t *testing.T) {
	var gotSecrets map[string]string
	fake := &fakeSiteService{
		createFn: func(_ context.Context, _ site.Actor, in site.CreateInput) (*site.Site, error) {
			gotSecrets = in.Secrets
			return &site.Site{ID: "s1", TeamID: "t1", Slug: "app", Name: "App", Type: site.TypeContainer,
				State: site.StateDraft, Desired: site.DesiredRunning, Spec: in.Spec, SpecRevision: 1,
				CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}, nil
		},
	}
	s := siteServer(t, fake)
	body := `{"slug":"app","name":"App","type":"container","spec":{"image":"x","port":1},"secrets":{"DB":"pw"}}`
	resp := serve(s, "POST", "/v1/sites", body, []*http.Cookie{{Name: "dp_session", Value: "tok"}}, "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	if gotSecrets["DB"] != "pw" {
		t.Errorf("secrets = %v, want DB=pw passed through", gotSecrets)
	}
}

func TestSiteErrorMapping(t *testing.T) {
	cases := []struct {
		err  error
		code int
		body string
	}{
		{site.ErrForbidden, http.StatusForbidden, "auth.forbidden"},
		{site.ErrNotFound, http.StatusNotFound, "site.not_found"},
		{site.ErrConflict, http.StatusConflict, "site.conflict"},
		{site.ErrInvalidSpec, http.StatusUnprocessableEntity, "site.invalid_spec"},
		{errors.New("sql: boom"), http.StatusInternalServerError, "internal_error"},
	}
	for _, tc := range cases {
		fake := &fakeSiteService{
			getFn: func(context.Context, site.Actor, string) (*site.Site, error) { return nil, tc.err },
		}
		s := siteServer(t, fake)
		resp := serve(s, "GET", "/v1/sites/s1", "", []*http.Cookie{{Name: "dp_session", Value: "tok"}}, "")
		if resp.StatusCode != tc.code {
			t.Errorf("%v: status %d, want %d", tc.err, resp.StatusCode, tc.code)
		}
		if body := bodyString(t, resp); !strings.Contains(body, tc.body) {
			t.Errorf("%v: body %s, want %s", tc.err, body, tc.body)
		}
	}
}

func TestListSitesRoute(t *testing.T) {
	fake := &fakeSiteService{
		listFn: func(_ context.Context, _ site.Actor, f site.ListFilter) ([]site.Site, error) {
			if f.Limit != 2 || f.Type != site.TypeContainer {
				t.Errorf("filter = %+v", f)
			}
			return []site.Site{
				{ID: "b", TeamID: "t1", Slug: "b", Name: "B", Type: site.TypeContainer, State: site.StateDraft, Spec: []byte(`{}`)},
				{ID: "a", TeamID: "t1", Slug: "a", Name: "A", Type: site.TypeContainer, State: site.StateDraft, Spec: []byte(`{}`)},
			}, nil
		},
	}
	s := siteServer(t, fake)
	resp := serve(s, "GET", "/v1/sites?limit=2&type=container", "", []*http.Cookie{{Name: "dp_session", Value: "tok"}}, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", resp.StatusCode, bodyString(t, resp))
	}
	body := bodyString(t, resp)
	if !strings.Contains(body, `"next_cursor":"a"`) {
		t.Errorf("next cursor missing: %s", body)
	}
}

// Compile-time check that mockAuthService implements authService.
var _ authService = (*mockAuthService)(nil)
