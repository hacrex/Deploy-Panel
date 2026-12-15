package site

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/deploy"
	"github.com/hacrex/Deploy-Panel/internal/id"
)

// memStore is an in-memory Store for service tests.
type memStore struct {
	sites     map[string]*Site
	domains   map[string][]Domain
	volumes   map[string][]Volume
	env       map[string]map[string]string
	sec       map[string]map[string]string
	gitSources []*GitSource
}

func newMemStore() *memStore {
	return &memStore{
		sites:     map[string]*Site{},
		domains:   map[string][]Domain{},
		volumes:   map[string][]Volume{},
		env:       map[string]map[string]string{},
		sec:       map[string]map[string]string{},
		gitSources: []*GitSource{},
	}
}

func (m *memStore) Create(_ context.Context, s *Site, ds []Domain, env map[string]string, secrets map[string]string) error {
	for _, other := range m.sites {
		if other.TeamID == s.TeamID && other.Slug == s.Slug {
			return ErrConflict
		}
	}
	if s.ID == "" {
		s.ID = id.New()
	}
	copy := *s
	m.sites[s.ID] = &copy
	m.domains[s.ID] = append([]Domain(nil), ds...)
	if len(env) > 0 {
		m.env[s.ID] = env
	}
	if len(secrets) > 0 {
		m.sec[s.ID] = secrets
	}
	return nil
}

func (m *memStore) Get(_ context.Context, siteID string) (*Site, error) {
	s, ok := m.sites[siteID]
	if !ok || s.DeletedAt != nil {
		return nil, ErrNotFound
	}
	copy := *s
	return &copy, nil
}

func (m *memStore) List(_ context.Context, f ListFilter) ([]Site, error) {
	teams := map[string]bool{}
	for _, t := range f.TeamIDs {
		teams[t] = true
	}
	var out []Site
	for _, s := range m.sites {
		if s.DeletedAt != nil || !teams[s.TeamID] {
			continue
		}
		if f.Type != "" && s.Type != f.Type {
			continue
		}
		if f.State != "" && s.State != f.State {
			continue
		}
		if f.Cursor != "" && s.ID >= f.Cursor {
			continue
		}
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (m *memStore) Update(_ context.Context, s *Site) error {
	if _, ok := m.sites[s.ID]; !ok {
		return ErrNotFound
	}
	copy := *s
	m.sites[s.ID] = &copy
	return nil
}

func (m *memStore) SoftDelete(_ context.Context, siteID string, at time.Time) error {
	s, ok := m.sites[siteID]
	if !ok || s.DeletedAt != nil {
		return ErrNotFound
	}
	s.DeletedAt = &at
	s.State = StateDeleted
	return nil
}

func (m *memStore) Domains(_ context.Context, siteID string) ([]Domain, error) {
	return m.domains[siteID], nil
}

func (m *memStore) AddDomain(_ context.Context, siteID string, d Domain) error {
	if _, ok := m.sites[siteID]; !ok {
		return ErrNotFound
	}
	if d.ID == "" {
		d.ID = id.New()
	}
	if d.PathPrefix == "" {
		d.PathPrefix = "/"
	}
	if d.TLSMode == "" {
		d.TLSMode = "acme-http"
	}
	m.domains[siteID] = append(m.domains[siteID], d)
	return nil
}

func (m *memStore) RemoveDomain(_ context.Context, siteID, domainID string) error {
	if _, ok := m.sites[siteID]; !ok {
		return ErrNotFound
	}
	domains := m.domains[siteID]
	for i, d := range domains {
		if d.ID == domainID {
			m.domains[siteID] = append(domains[:i], domains[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

func (m *memStore) SetPrimaryDomain(_ context.Context, siteID, domainID string) error {
	if _, ok := m.sites[siteID]; !ok {
		return ErrNotFound
	}
	// Unset existing primary.
	for i := range m.domains[siteID] {
		if m.domains[siteID][i].IsPrimary {
			m.domains[siteID][i].IsPrimary = false
		}
	}
	// Set new primary.
	for i := range m.domains[siteID] {
		if m.domains[siteID][i].ID == domainID {
			m.domains[siteID][i].IsPrimary = true
			return nil
		}
	}
	return ErrNotFound
}

func (m *memStore) ListDeployments(_ context.Context, siteID string, limit int, cursor string) ([]deploy.Deployment, error) {
	return nil, nil
}

func (m *memStore) CreateVolume(_ context.Context, siteID string, v Volume) (*Volume, error) {
	if _, ok := m.sites[siteID]; !ok {
		return nil, ErrNotFound
	}
	for _, other := range m.volumes[siteID] {
		if other.Name == v.Name {
			return nil, ErrConflict
		}
	}
	if v.ID == "" {
		v.ID = id.New()
	}
	v.SiteID = siteID
	v.CreatedAt = time.Now().UTC()
	m.volumes[siteID] = append(m.volumes[siteID], v)
	copy := v
	return &copy, nil
}

func (m *memStore) ListVolumes(_ context.Context, siteID string) ([]Volume, error) {
	if _, ok := m.sites[siteID]; !ok {
		return nil, ErrNotFound
	}
	out := make([]Volume, 0, len(m.volumes[siteID]))
	for _, v := range m.volumes[siteID] {
		out = append(out, v)
	}
	return out, nil
}

func (m *memStore) RemoveVolume(_ context.Context, siteID, volumeID string) error {
	if _, ok := m.sites[siteID]; !ok {
		return ErrNotFound
	}
	vols := m.volumes[siteID]
	for i, v := range vols {
		if v.ID == volumeID {
			m.volumes[siteID] = append(vols[:i], vols[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

func (m *memStore) AttachVolume(_ context.Context, siteID, volumeID string) error {
	if _, ok := m.sites[siteID]; !ok {
		return ErrNotFound
	}
	for _, v := range m.volumes[siteID] {
		if v.ID == volumeID {
			return nil
		}
	}
	return ErrNotFound
}

func (m *memStore) DetachVolume(_ context.Context, siteID, volumeID string) error {
	if _, ok := m.sites[siteID]; !ok {
		return ErrNotFound
	}
	for _, v := range m.volumes[siteID] {
		if v.ID == volumeID {
			return nil
		}
	}
	return ErrNotFound
}

func (m *memStore) CreateGitSource(_ context.Context, gs *GitSource) error {
	m.gitSources = append(m.gitSources, gs)
	return nil
}

func (m *memStore) ListGitSources(_ context.Context, siteID string) ([]GitSource, error) {
	var out []GitSource
	for _, gs := range m.gitSources {
		if gs.SiteID == siteID {
			out = append(out, *gs)
		}
	}
	return out, nil
}

func (m *memStore) GitSourceSecret(_ context.Context, siteID, provider string) (string, error) {
	for _, gs := range m.gitSources {
		if gs.SiteID == siteID && gs.Provider == Provider(provider) {
			return gs.WebhookSecret, nil
		}
	}
	return "", nil
}

func (m *memStore) RecordWebhookDelivery(_ context.Context, siteID, provider, event, deliveryID string, statusCode int, errMsg string, durationMs int64) error {
	return nil
}

func ownerActor(teamID string) Actor {
	return Actor{UserID: "u1", Roles: map[string]string{teamID: "owner"}}
}

func newService() (*Service, *memStore) {
	m := newMemStore()
	return NewService(m), m
}

func containerSpec(t *testing.T, image string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(map[string]any{"image": image, "port": 8080})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCreateRequiresWriteRole(t *testing.T) {
	svc, _ := newService()
	in := CreateInput{
		TeamID: "t1", Slug: "app", Name: "App", Type: TypeContainer,
		Spec: containerSpec(t, "nginx:alpine"),
	}
	for _, role := range []string{"viewer", "billing", ""} {
		actor := Actor{UserID: "u1", Roles: map[string]string{"t1": role}}
		if _, err := svc.Create(context.Background(), actor, in); !errors.Is(err, ErrForbidden) {
			t.Errorf("role %q: want ErrForbidden, got %v", role, err)
		}
	}
	if _, err := svc.Create(context.Background(), ownerActor("t1"), in); err != nil {
		t.Fatalf("owner create: %v", err)
	}
}

func TestCreateValidation(t *testing.T) {
	svc, _ := newService()
	base := CreateInput{
		TeamID: "t1", Slug: "app", Name: "App", Type: TypeContainer,
		Spec: containerSpec(t, "nginx:alpine"),
	}
	cases := map[string]func(*CreateInput){
		"bad slug":         func(in *CreateInput) { in.Slug = "Bad Slug" },
		"empty name":       func(in *CreateInput) { in.Name = "  " },
		"unknown type":     func(in *CreateInput) { in.Type = "ftp" },
		"missing spec":     func(in *CreateInput) { in.Spec = nil },
		"spec unknown key": func(in *CreateInput) { in.Spec = json.RawMessage(`{"image":"x","port":1,"nope":true}`) },
		"bad env key":      func(in *CreateInput) { in.Env = map[string]string{"bad-key": "x"} },
		"negative limits":  func(in *CreateInput) { in.Limits.MemMB = -1 },
		"bad hostname":     func(in *CreateInput) { in.Domains = []string{"not a host"} },
		"duplicate domain": func(in *CreateInput) { in.Domains = []string{"a.example.com", "A.example.com"} },
	}
	for name, mutate := range cases {
		in := base
		mutate(&in)
		if _, err := svc.Create(context.Background(), ownerActor("t1"), in); err == nil ||
			(!errors.Is(err, ErrInvalidInput) && !errors.Is(err, ErrInvalidSpec)) {
			t.Errorf("%s: want a validation error, got %v", name, err)
		}
	}
}

func TestCreateNormalizesDomainsAndDefaults(t *testing.T) {
	svc, _ := newService()
	si, err := svc.Create(context.Background(), ownerActor("t1"), CreateInput{
		TeamID: "t1", Slug: "app", Name: "App", Type: TypeContainer,
		Spec:    containerSpec(t, "nginx:alpine"),
		Domains: []string{"App.Example.com.", "www.example.com"},
		Env:     map[string]string{"FOO": "bar"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if si.State != StateDraft || si.Desired != DesiredRunning || si.SpecRevision != 1 {
		t.Errorf("defaults = %+v", si)
	}
	ds, err := svc.Domains(context.Background(), ownerActor("t1"), si.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 2 || ds[0].Hostname != "app.example.com" || !ds[0].IsPrimary || ds[1].IsPrimary {
		t.Errorf("domains = %+v", ds)
	}
}

func TestUpdateBumpsSpecRevisionAndChecksRole(t *testing.T) {
	svc, _ := newService()
	si, err := svc.Create(context.Background(), ownerActor("t1"), CreateInput{
		TeamID: "t1", Slug: "app", Name: "App", Type: TypeContainer,
		Spec: containerSpec(t, "nginx:alpine"),
	})
	if err != nil {
		t.Fatal(err)
	}

	viewer := Actor{UserID: "u2", Roles: map[string]string{"t1": "viewer"}}
	if _, err := svc.Update(context.Background(), viewer, si.ID, UpdateInput{Name: strPtr("Nope")}); !errors.Is(err, ErrForbidden) {
		t.Errorf("viewer update: want ErrForbidden, got %v", err)
	}

	name := "Renamed"
	got, err := svc.Update(context.Background(), ownerActor("t1"), si.ID, UpdateInput{
		Name: &name,
		Spec: containerSpec(t, "nginx:1.27"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Renamed" || got.SpecRevision != 2 {
		t.Errorf("updated = %+v", got)
	}

	stopped := DesiredStopped
	got, err = svc.Update(context.Background(), ownerActor("t1"), si.ID, UpdateInput{DesiredState: &stopped})
	if err != nil {
		t.Fatal(err)
	}
	// A draft Site is not running yet, so only the desired state changes.
	if got.Desired != DesiredStopped || got.State != StateDraft || got.SpecRevision != 2 {
		t.Errorf("stop = %+v", got)
	}
}

func TestListHonorsRolesAndFilters(t *testing.T) {
	svc, _ := newService()
	for _, team := range []string{"t1", "t2"} {
		if _, err := svc.Create(context.Background(), ownerActor(team), CreateInput{
			TeamID: team, Slug: "app-" + team, Name: "App", Type: TypeContainer,
			Spec: containerSpec(t, "nginx:alpine"),
		}); err != nil {
			t.Fatal(err)
		}
	}
	actor := Actor{Roles: map[string]string{"t1": "owner", "t2": "billing"}}
	got, err := svc.List(context.Background(), actor, ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].TeamID != "t1" {
		t.Errorf("list = %+v, want only t1", got)
	}
	if _, err := svc.List(context.Background(), actor, ListFilter{Type: "ftp"}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("bad type filter: %v", err)
	}
}

func TestDeleteAndGetAfterDelete(t *testing.T) {
	svc, _ := newService()
	si, err := svc.Create(context.Background(), ownerActor("t1"), CreateInput{
		TeamID: "t1", Slug: "app", Name: "App", Type: TypeContainer,
		Spec: containerSpec(t, "nginx:alpine"),
	})
	if err != nil {
		t.Fatal(err)
	}
	developer := Actor{UserID: "u2", Roles: map[string]string{"t1": "developer"}}
	if err := svc.Delete(context.Background(), developer, si.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("developer delete: want ErrForbidden, got %v", err)
	}
	if err := svc.Delete(context.Background(), ownerActor("t1"), si.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Get(context.Background(), ownerActor("t1"), si.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get after delete: want ErrNotFound, got %v", err)
	}
}

func strPtr(s string) *string { return &s }

func TestValidHostname(t *testing.T) {
	for _, h := range []string{"example.com", "app.example.com", "localhost", "a-b.example.com"} {
		if !validHostname(h) {
			t.Errorf("%q should be valid", h)
		}
	}
	for _, h := range []string{"", "-bad.com", "bad-.com", "*.example.com", "bad host", strings.Repeat("a", 64) + ".com"} {
		if validHostname(h) {
			t.Errorf("%q should be invalid", h)
		}
	}
}
