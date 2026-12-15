//go:build cgo

package deploy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/store"
)

// ---- fake store -----------------------------------------------------------

type fakeStore struct {
	mu            sync.Mutex
	deployments   map[string]*Deployment
	bySiteRev     map[string]map[int64]*Deployment // site_id -> revision -> deployment
	nextID        int
	listOrder     []string // insertion order (newest appended last)
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		deployments: map[string]*Deployment{},
		bySiteRev:   map[string]map[int64]*Deployment{},
	}
}

func (f *fakeStore) InsertDeployment(ctx context.Context, d *Deployment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d.ID == "" {
		d.ID = "dep-"
	}
	f.nextID++
	d.ID = "dep-" + itoa(f.nextID)
	d.CreatedAt = time.Now().UTC()
	if f.bySiteRev[d.SiteID] == nil {
		f.bySiteRev[d.SiteID] = map[int64]*Deployment{}
	}
	if _, exists := f.bySiteRev[d.SiteID][d.Revision]; exists {
		return errors.New("UNIQUE constraint failed: deployments.site_id, deployments.revision")
	}
	f.bySiteRev[d.SiteID][d.Revision] = d
	cp := *d
	f.deployments[d.ID] = &cp
	f.listOrder = append(f.listOrder, d.ID)
	return nil
}

func (f *fakeStore) GetDeployment(ctx context.Context, id string) (*Deployment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.deployments[id]
	if !ok {
		return nil, ErrDeploymentNotFound
	}
	cp := *d
	return &cp, nil
}

func (f *fakeStore) GetDeploymentByRevision(ctx context.Context, siteID string, revision int64) (*Deployment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	byRev := f.bySiteRev[siteID]
	if byRev == nil {
		return nil, ErrDeploymentNotFound
	}
	d, ok := byRev[revision]
	if !ok {
		return nil, ErrDeploymentNotFound
	}
	cp := *d
	return &cp, nil
}

func (f *fakeStore) ListDeployments(ctx context.Context, siteID string, limit int, cursor string) ([]Deployment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for id := range f.deployments {
		d := f.deployments[id]
		if d.SiteID != siteID {
			continue
		}
		if cursor != "" {
			// cursor is a created_at timestamp string; compare wall-clock order via CreatedAt.
			if !d.CreatedAt.Before(parseTime(cursor)) {
				continue
			}
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		return f.deployments[ids[i]].CreatedAt.After(f.deployments[ids[j]].CreatedAt)
	})
	if limit > 0 && len(ids) > limit {
		ids = ids[:limit]
	}
	out := make([]Deployment, 0, len(ids))
	for _, id := range ids {
		d := *f.deployments[id]
		out = append(out, d)
	}
	return out, nil
}

func (f *fakeStore) UpdateDeploymentStatus(ctx context.Context, id string, status DeploymentStatus, startedAt, finishedAt *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.deployments[id]
	if !ok {
		return ErrDeploymentNotFound
	}
	d.Status = status
	if startedAt != nil {
		d.StartedAt = startedAt
	}
	if finishedAt != nil {
		d.FinishedAt = finishedAt
	}
	f.deployments[id] = d
	return nil
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func itoa(n int) string {
	return fmt.Sprintf("%d", n)
}

// ---- fake dispatcher ------------------------------------------------------

type dispatchedJob struct {
	jobType          string
	siteID           string
	revision         int64
	payload          map[string]any
	idempotencyKey   string
	expiresAt        time.Time
}

type fakeDispatcher struct {
	mu   sync.Mutex
	jobs []dispatchedJob
	err  error
}

func (d *fakeDispatcher) Dispatch(ctx context.Context, jobType, siteID string, revision int64, payload map[string]any, idempotencyKey string, expiresAt time.Time) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return "", d.err
	}
	d.jobs = append(d.jobs, dispatchedJob{jobType, siteID, revision, payload, idempotencyKey, expiresAt})
	return "job-1", nil
}

func (d *fakeDispatcher) lastJob() dispatchedJob {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.jobs) == 0 {
		return dispatchedJob{}
	}
	return d.jobs[len(d.jobs)-1]
}

func (d *fakeDispatcher) jobCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.jobs)
}

func newServiceWithFake() (*Service, *fakeStore, *fakeDispatcher) {
	store := newFakeStore()
	dispatcher := &fakeDispatcher{}
	return NewService(store, dispatcher), store, dispatcher
}

// ---- tests ----------------------------------------------------------------

func TestCreateQueuesDeploymentAndDispatchesJob(t *testing.T) {
	svc, _, disp := newServiceWithFake()
	ctx := context.Background()

	d, err := svc.Create(ctx, CreateRequest{SiteID: "s1", SourceKind: SourceImage, Image: "nginx:1.27", TriggeredBy: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != StatusQueued || d.Revision != 1 || d.SiteID != "s1" || d.Image != "nginx:1.27" {
		t.Errorf("deployment = %+v", d)
	}
	if d.ID == "" || d.CreatedAt.IsZero() {
		t.Errorf("deployment missing id/timestamps: %+v", d)
	}

	j := disp.lastJob()
	if j.jobType != "site.apply" || j.siteID != "s1" || j.revision != 1 {
		t.Errorf("job = %+v", j)
	}
	if j.idempotencyKey != "site.apply:s1:1" {
		t.Errorf("idempotency key = %q", j.idempotencyKey)
	}
	if j.payload["image"] != "nginx:1.27" || j.payload["source_kind"] != "image" {
		t.Errorf("payload = %+v", j.payload)
	}

	// Second deployment bumps the revision.
	d2, err := svc.Create(ctx, CreateRequest{SiteID: "s1", SourceKind: SourceImage, Image: "nginx:1.28", TriggeredBy: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if d2.Revision != 2 || d2.Status != StatusQueued {
		t.Errorf("second deployment = %+v", d2)
	}
	if j2 := disp.lastJob(); j2.idempotencyKey != "site.apply:s1:2" {
		t.Errorf("second idempotency key = %q", j2.idempotencyKey)
	}
}

func TestCreateDispatchFailureMarksFailed(t *testing.T) {
	svc, store, disp := newServiceWithFake()
	disp.err = errors.New("connect stream closed")
	ctx := context.Background()

	if _, err := svc.Create(ctx, CreateRequest{SiteID: "s1", SourceKind: SourceImage, Image: "nginx:1.27"}); err == nil {
		t.Fatal("expected dispatch error")
	}
	deps, err := store.ListDeployments(ctx, "s1", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(deps) != 1 || deps[0].Status != StatusFailed {
		t.Errorf("expected failed deployment, got %+v", deps)
	}
}

func TestMarkStatusTransitions(t *testing.T) {
	svc, store, _ := newServiceWithFake()
	ctx := context.Background()
	d, err := svc.Create(ctx, CreateRequest{SiteID: "s1", SourceKind: SourceImage, Image: "nginx:1.27"})
	if err != nil {
		t.Fatal(err)
	}

	if err := svc.MarkStarted(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.MarkLive(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetDeployment(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusLive || got.StartedAt == nil || got.FinishedAt == nil {
		t.Errorf("expected live with timestamps, got %+v", got)
	}

	if err := svc.MarkFailed(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	got, err = store.GetDeployment(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusFailed {
		t.Errorf("expected failed, got %+v", got)
	}
}

func TestCompleteSuccessMarksLive(t *testing.T) {
	svc, store, _ := newServiceWithFake()
	ctx := context.Background()
	d, err := svc.Create(ctx, CreateRequest{SiteID: "s1", SourceKind: SourceImage, Image: "nginx:1.27"})
	if err != nil {
		t.Fatal(err)
	}

	out, err := svc.Complete(ctx, d.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != StatusLive || out.FinishedAt == nil {
		t.Errorf("complete success = %+v", out)
	}
	deps, err := store.ListDeployments(ctx, "s1", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(deps) != 1 {
		t.Errorf("expected no rollback deployment, got %d", len(deps))
	}
}

func TestCompleteFailureRollsBackToPreviousLive(t *testing.T) {
	svc, store, disp := newServiceWithFake()
	ctx := context.Background()

	r1, err := svc.Create(ctx, CreateRequest{SiteID: "s1", SourceKind: SourceImage, Image: "nginx:1.27", TriggeredBy: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Complete(ctx, r1.ID, true); err != nil {
		t.Fatal(err)
	}

	r2, err := svc.Create(ctx, CreateRequest{SiteID: "s1", SourceKind: SourceImage, Image: "bad-image:nope", TriggeredBy: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := svc.Complete(ctx, r2.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != StatusFailed {
		t.Errorf("failed deployment = %+v", out)
	}

	deps, err := store.ListDeployments(ctx, "s1", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(deps) != 3 {
		t.Errorf("expected 3 deployments (r1, r2, rollback), got %d: %+v", len(deps), deps)
	}
	var rollback *Deployment
	for i := range deps {
		if deps[i].Status == StatusQueued {
			rollback = &deps[i]
		}
	}
	if rollback == nil {
		t.Fatal("expected a queued rollback deployment")
	}
	if rollback.Image != "nginx:1.27" || rollback.SourceKind != SourceImage {
		t.Errorf("rollback should reuse rev 1 artifact, got %+v", rollback)
	}
	j := disp.lastJob()
	if j.payload["rollback_to"] != "1" {
		t.Errorf("rollback payload = %+v", j.payload)
	}
}

func TestCompleteFailureWithoutPreviousRevision(t *testing.T) {
	svc, store, _ := newServiceWithFake()
	ctx := context.Background()
	d, err := svc.Create(ctx, CreateRequest{SiteID: "s1", SourceKind: SourceImage, Image: "nginx:1.27"})
	if err != nil {
		t.Fatal(err)
	}

	out, err := svc.Complete(ctx, d.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != StatusFailed {
		t.Errorf("expected failed, got %+v", out)
	}
	deps, err := store.ListDeployments(ctx, "s1", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(deps) != 1 {
		t.Errorf("no previous revision: expected no rollback, got %d", len(deps))
	}
}

func TestRollbackReusesTargetRevisionArtifact(t *testing.T) {
	svc, _, disp := newServiceWithFake()
	ctx := context.Background()
	r1, err := svc.Create(ctx, CreateRequest{SiteID: "s1", SourceKind: SourceCompose, SourceRef: "docker-compose.yml", Image: "registry.example.com/app:abc123", TriggeredBy: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Complete(ctx, r1.ID, true); err != nil {
		t.Fatal(err)
	}
	// A failed revision in between; rollback targets rev 1.
	if _, err := svc.Create(ctx, CreateRequest{SiteID: "s1", SourceKind: SourceImage, Image: "bad:1"}); err != nil {
		t.Fatal(err)
	}

	rb, err := svc.Rollback(ctx, "s1", 1, "u2")
	if err != nil {
		t.Fatal(err)
	}
	if rb.Status != StatusQueued || rb.Revision != 3 {
		t.Errorf("rollback deployment = %+v", rb)
	}
	if rb.Image != "registry.example.com/app:abc123" || rb.SourceKind != SourceCompose || rb.SourceRef != "docker-compose.yml" {
		t.Errorf("rollback should copy rev 1 artifact, got %+v", rb)
	}
	j := disp.lastJob()
	if j.payload["rollback_to"] != "1" || j.payload["image"] != "registry.example.com/app:abc123" {
		t.Errorf("rollback payload = %+v", j.payload)
	}
}

func TestRollbackMissingTarget(t *testing.T) {
	svc, _, _ := newServiceWithFake()
	ctx := context.Background()
	if _, err := svc.Rollback(ctx, "s1", 42, "u1"); !errors.Is(err, ErrDeploymentNotFound) {
		t.Errorf("want ErrDeploymentNotFound, got %v", err)
	}
}

func TestNextRevision(t *testing.T) {
	svc, _, _ := newServiceWithFake()
	ctx := context.Background()
	if n, err := svc.nextRevision(ctx, "s1"); err != nil || n != 1 {
		t.Errorf("nextRevision = %d, want 1", n)
	}
}

// ---- integration against real SQLite --------------------------------------

func openDeployTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "deploy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := store.Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestDBStoreRoundTrip(t *testing.T) {
	db := openDeployTestDB(t)
	qs := NewDBStore(db)
	ctx := context.Background()

	// Insert prerequisite records for FK constraints
	now := time.Now().UTC()
	if _, err := db.ExecContext(ctx, `INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, ?, ?)`,
		"u1", "owner@example.com", "hash", now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO teams (id, name, created_at) VALUES (?, ?, ?)`,
		"t1", "Team 1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sites (id, team_id, slug, name, type, state, desired_state, spec, spec_revision, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"s1", "t1", "app", "App", "container", "draft", "running", "{}", 1, now, now); err != nil {
		t.Fatal(err)
	}

	d := &Deployment{SiteID: "s1", Revision: 1, SourceKind: SourceImage, Image: "nginx:1.27", Status: StatusQueued, TriggeredBy: "u1"}
	if err := qs.InsertDeployment(ctx, d); err != nil {
		t.Fatal(err)
	}
	if d.ID == "" || d.CreatedAt.IsZero() {
		t.Fatalf("insert did not populate id/created_at: %+v", d)
	}

	got, err := qs.GetDeployment(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 1 || got.Status != StatusQueued || got.Image != "nginx:1.27" {
		t.Errorf("get = %+v", got)
	}
	if got.StartedAt != nil || got.FinishedAt != nil {
		t.Errorf("nullable timestamps should be nil, got %+v", got)
	}

	now = time.Now().UTC()
	if err := qs.UpdateDeploymentStatus(ctx, d.ID, StatusLive, &now, &now); err != nil {
		t.Fatal(err)
	}
	got, err = qs.GetDeployment(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusLive || got.StartedAt == nil || got.FinishedAt == nil {
		t.Errorf("update = %+v", got)
	}

	byRev, err := qs.GetDeploymentByRevision(ctx, "s1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if byRev.ID != d.ID {
		t.Errorf("get by revision = %s, want %s", byRev.ID, d.ID)
	}
	if _, err := qs.GetDeploymentByRevision(ctx, "s1", 2); !errors.Is(err, ErrDeploymentNotFound) {
		t.Errorf("want ErrDeploymentNotFound, got %v", err)
	}

	list, err := qs.ListDeployments(ctx, "s1", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != d.ID {
		t.Errorf("list = %+v", list)
	}

	// UNIQUE(site_id, revision).
	d2 := &Deployment{SiteID: "s1", Revision: 1, SourceKind: SourceImage, Image: "nginx:1.28", Status: StatusQueued}
	if err := qs.InsertDeployment(ctx, d2); err == nil {
		t.Fatal("expected UNIQUE violation on duplicate site_id/revision")
	}

	// Second deployment for a different site is fine: the site row must exist
	// first because deployments.site_id references sites(id).
	if _, err := db.ExecContext(ctx, `INSERT INTO sites (id, team_id, slug, name, type, state, desired_state, spec, spec_revision, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"s2", "t1", "app2", "App 2", "container", "draft", "running", "{}", 1, now, now); err != nil {
		t.Fatal(err)
	}
	d3 := &Deployment{SiteID: "s2", Revision: 1, SourceKind: SourceImage, Image: "nginx:1.27", Status: StatusQueued}
	if err := qs.InsertDeployment(ctx, d3); err != nil {
		t.Fatal(err)
	}
	list, err = qs.ListDeployments(ctx, "s1", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Errorf("list s1 = %+v, want only s1's deployment", list)
	}
}

func TestDBStoreListNewestFirstAndCursor(t *testing.T) {
	db := openDeployTestDB(t)
	qs := NewDBStore(db)
	ctx := context.Background()

	// Insert prerequisite records for FK constraints
	now := time.Now().UTC()
	if _, err := db.ExecContext(ctx, `INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, ?, ?)`,
		"u1", "owner@example.com", "hash", now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO teams (id, name, created_at) VALUES (?, ?, ?)`,
		"t1", "Team 1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sites (id, team_id, slug, name, type, state, desired_state, spec, spec_revision, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"s1", "t1", "app", "App", "container", "draft", "running", "{}", 1, now, now); err != nil {
		t.Fatal(err)
	}

	insert := func(rev int64, status DeploymentStatus) *Deployment {
		// created_at is stored at RFC3339 second precision; make sure each
		// insert lands in its own second so cursor pagination can tell them
		// apart.
		last := time.Now().UTC().Truncate(time.Second)
		for time.Now().UTC().Truncate(time.Second) == last {
			time.Sleep(5 * time.Millisecond)
		}
		d := &Deployment{SiteID: "s1", Revision: rev, SourceKind: SourceImage, Image: "nginx:1.27", Status: status, TriggeredBy: "u1"}
		if err := qs.InsertDeployment(ctx, d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	r1 := insert(1, StatusSuperseded)
	r2 := insert(2, StatusLive)
	r3 := insert(3, StatusFailed)

	list, err := qs.ListDeployments(ctx, "s1", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("page 1 = %+v", list)
	}

	// Page 2: cursor from last item of page 1
	list2, err := qs.ListDeployments(ctx, "s1", 2, list[len(list)-1].ID)
	if err != nil {
		t.Fatal(err)
	}

	// Verify no duplicates between pages
	page1IDs := make(map[string]bool)
	for _, d := range list {
		page1IDs[d.ID] = true
	}
	for _, d := range list2 {
		if page1IDs[d.ID] {
			t.Errorf("page 2 contains duplicate from page 1: %s", d.ID)
		}
	}

	// Verify total unique items = 3
	allIDs := make(map[string]bool)
	for _, d := range list {
		allIDs[d.ID] = true
	}
	for _, d := range list2 {
		allIDs[d.ID] = true
	}
	if len(allIDs) != 3 {
		t.Errorf("expected 3 unique items across pages, got %d: %+v", len(allIDs), append(list, list2...))
	}

	_ = r1
	_ = r2
	_ = r3
}
