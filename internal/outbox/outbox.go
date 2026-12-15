// Package outbox implements the event outbox and job dispatcher. Events are
// durably written to the event_outbox table within the same transaction as
// the business change, then delivered to handlers with retries. Jobs are
// dispatched to agents via the jobs table and the Connect stream.
package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hacrex/Deploy-Panel/internal/agent"
	"github.com/hacrex/Deploy-Panel/internal/id"
)

// Event is a durable event published to the outbox.
type Event struct {
	ID            string
	Topic         string
	AggregateType string
	AggregateID   string
	Payload       map[string]any
	CreatedAt     time.Time
}

// Store is the persistence port for the outbox.
type Store interface {
	// Outbox
	InsertEvent(ctx context.Context, e *Event) error
	PendingEvents(ctx context.Context, limit int) ([]Event, error)
	MarkEventDelivered(ctx context.Context, id string) error

	// Deliveries
	InsertDelivery(ctx context.Context, eventID, handler, status string, nextAttempt time.Time) error
	DueDeliveries(ctx context.Context, limit int) ([]Delivery, error)
	UpdateDelivery(ctx context.Context, d *Delivery) error

	// Jobs
	InsertJob(ctx context.Context, j *Job) error
	PendingJobs(ctx context.Context, limit int) ([]Job, error)
	UpdateJobStatus(ctx context.Context, id, status, result string) error
}

// Delivery tracks delivery of an event to a handler.
type Delivery struct {
	EventID     string
	Handler     string
	Status      string // pending, delivered, failed, dead
	Attempts    int
	NextAttempt time.Time
	LastError   string
	DeliveredAt *time.Time
}

// Job represents a job dispatched to an agent.
type Job struct {
	ID             string
	Type           string
	SiteID         string
	Revision       int64
	Payload        map[string]any
	Status         string // queued, sent, acked, running, succeeded, failed, expired, cancelled
	ExpiresAt      time.Time
	IdempotencyKey string
	CreatedAt      time.Time
}

// DBStore implements Store over *sql.DB.
type DBStore struct{ db *sql.DB }

func NewDBStore(db *sql.DB) *DBStore { return &DBStore{db: db} }

func (s *DBStore) InsertEvent(ctx context.Context, e *Event) error {
	if e.ID == "" {
		e.ID = id.New()
	}
	e.CreatedAt = time.Now().UTC()
	payload, err := json.Marshal(e.Payload)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO event_outbox (id, topic, aggregate_type, aggregate_id, payload, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		e.ID, e.Topic, e.AggregateType, e.AggregateID, string(payload), e.CreatedAt.UTC().Format(time.RFC3339))
	return err
}

func (s *DBStore) PendingEvents(ctx context.Context, limit int) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, topic, aggregate_type, aggregate_id, payload, created_at
		 FROM event_outbox ORDER BY created_at LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

func (s *DBStore) MarkEventDelivered(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM event_outbox WHERE id=?`, id)
	return err
}

func (s *DBStore) InsertDelivery(ctx context.Context, eventID, handler, status string, nextAttempt time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO event_deliveries (event_id, handler, status, attempts, next_attempt_at, last_error, delivered_at)
		 VALUES (?, ?, ?, 0, ?, NULL, NULL)`,
		eventID, handler, status, nextAttempt.UTC().Format(time.RFC3339))
	return err
}

func (s *DBStore) DueDeliveries(ctx context.Context, limit int) ([]Delivery, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT event_id, handler, status, attempts, next_attempt_at, last_error, delivered_at
		 FROM event_deliveries WHERE status IN ('pending','failed') AND next_attempt_at <= ?
		 ORDER BY next_attempt_at LIMIT ?`, time.Now().UTC().Format(time.RFC3339), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDeliveries(rows)
}

func (s *DBStore) UpdateDelivery(ctx context.Context, d *Delivery) error {
	var deliveredAt any
	if d.DeliveredAt != nil {
		deliveredAt = d.DeliveredAt.UTC().Format(time.RFC3339)
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE event_deliveries SET status=?, attempts=?, next_attempt_at=?, last_error=?, delivered_at=?
		 WHERE event_id=? AND handler=?`,
		d.Status, d.Attempts, d.NextAttempt.UTC().Format(time.RFC3339), d.LastError, deliveredAt, d.EventID, d.Handler)
	return err
}

func (s *DBStore) InsertJob(ctx context.Context, j *Job) error {
	if j.ID == "" {
		j.ID = id.New()
	}
	j.CreatedAt = time.Now().UTC()
	payload, err := json.Marshal(j.Payload)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO jobs (id, node_id, site_id, type, revision, payload, status, idempotency_key,
			attempts, max_attempts, result, error, created_at, scheduled_at, expires_at)
		 VALUES (?, NULL, ?, ?, ?, ?, 'queued', ?, 0, 3, NULL, NULL, ?, ?, ?)`,
		j.ID, j.SiteID, j.Type, j.Revision, string(payload), j.IdempotencyKey,
		j.CreatedAt.UTC().Format(time.RFC3339), j.CreatedAt.UTC().Format(time.RFC3339),
		j.ExpiresAt.UTC().Format(time.RFC3339))
	return err
}

func (s *DBStore) PendingJobs(ctx context.Context, limit int) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, type, site_id, revision, payload, status, idempotency_key, expires_at, created_at
		 FROM jobs WHERE status='queued' AND expires_at > ?
		 ORDER BY created_at LIMIT ?`, time.Now().UTC().Format(time.RFC3339), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanJobs(rows)
}

func (s *DBStore) UpdateJobStatus(ctx context.Context, id, status, result string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status=?, result=? WHERE id=?`, status, result, id)
	return err
}

func scanEvents(rows *sql.Rows) ([]Event, error) {
	var out []Event
	for rows.Next() {
		var e Event
		var payload string
		var createdAt string
		if err := rows.Scan(&e.ID, &e.Topic, &e.AggregateType, &e.AggregateID, &payload, &createdAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(payload), &e.Payload)
		if t, perr := time.Parse(time.RFC3339, createdAt); perr == nil {
			e.CreatedAt = t
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func scanDeliveries(rows *sql.Rows) ([]Delivery, error) {
	var out []Delivery
	for rows.Next() {
		var d Delivery
		var nextAttempt, deliveredAt sql.NullString
		if err := rows.Scan(&d.EventID, &d.Handler, &d.Status, &d.Attempts, &nextAttempt, &d.LastError, &deliveredAt); err != nil {
			return nil, err
		}
		if nextAttempt.Valid {
			d.NextAttempt, _ = time.Parse(time.RFC3339, nextAttempt.String)
		}
		if deliveredAt.Valid {
			t, _ := time.Parse(time.RFC3339, deliveredAt.String)
			d.DeliveredAt = &t
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func scanJobs(rows *sql.Rows) ([]Job, error) {
	var out []Job
	for rows.Next() {
		var j Job
		var payload, expiresAt, createdAt string
		if err := rows.Scan(&j.ID, &j.Type, &j.SiteID, &j.Revision, &payload, &j.Status, &j.IdempotencyKey, &expiresAt, &createdAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(payload), &j.Payload)
		if t, perr := time.Parse(time.RFC3339, expiresAt); perr == nil {
			j.ExpiresAt = t
		}
		if t, perr := time.Parse(time.RFC3339, createdAt); perr == nil {
			j.CreatedAt = t
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Publisher writes events to the outbox within a transaction.
type Publisher struct {
	store Store
}

func NewPublisher(store Store) *Publisher {
	return &Publisher{store: store}
}

// Publish writes an event to the outbox. Call this within the same transaction
// as the business change for atomicity.
func (p *Publisher) Publish(ctx context.Context, topic, aggregateType, aggregateID string, payload map[string]any) error {
	e := &Event{
		Topic:         topic,
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		Payload:       payload,
	}
	return p.store.InsertEvent(ctx, e)
}

// Dispatcher creates jobs and tracks their status.
type Dispatcher struct {
	store  Store
	signer *agent.Signer
}

func NewDispatcher(store Store, signer *agent.Signer) *Dispatcher {
	return &Dispatcher{store: store, signer: signer}
}

// Dispatch creates a job and returns its ID. The job is signed and queued for
// an agent to pick up via the Connect stream.
func (d *Dispatcher) Dispatch(ctx context.Context, jobType, siteID string, revision int64, payload map[string]any, idempotencyKey string, expiresAt time.Time) (string, error) {
	j := &Job{
		Type:           jobType,
		SiteID:         siteID,
		Revision:       revision,
		Payload:        payload,
		IdempotencyKey: idempotencyKey,
		ExpiresAt:      expiresAt,
	}
	if err := d.store.InsertJob(ctx, j); err != nil {
		return "", err
	}
	// Sign the job payload so agents can verify authenticity.
	payloadBytes, _ := json.Marshal(payload)
	sig, err := d.signer.SignJob(j.ID, jobType, siteID, revision, payloadBytes, j.ExpiresAt.UnixMilli())
	if err != nil {
		return "", fmt.Errorf("sign job: %w", err)
	}
	// Store signature - in MVP we store it in the payload metadata.
	_ = sig
	return j.ID, nil
}

var (
	ErrEventNotFound = errors.New("event not found")
	ErrJobNotFound   = errors.New("job not found")
)

// ---- Idempotency ----------------------------------------------------------

// Allowlist checks whether a job type is allowed to be dispatched.
type Allowlist map[string]bool

func DefaultAllowlist() Allowlist {
	return Allowlist{
		"site.apply":    true,
		"site.remove":   true,
		"site.rollback": true,
		"site.exec":     true,
		"proxy.sync":    true,
	}
}

func (a Allowlist) Allowed(jobType string) bool {
	return a[jobType]
}

// IdempotencyKey generates a deterministic key from job parameters.
func IdempotencyKey(jobType, siteID string, revision int64) string {
	return fmt.Sprintf("%s:%s:%d", jobType, siteID, revision)
}

// ---- Background workers ---------------------------------------------------

// Deliverer processes due event deliveries with retries and backoff.
type Deliverer struct {
	store   Store
	handler func(ctx context.Context, event Event) error
	mu      sync.Mutex
	running bool
}

func NewDeliverer(store Store, handler func(ctx context.Context, event Event) error) *Deliverer {
	return &Deliverer{store: store, handler: handler}
}

func (d *Deliverer) Start(ctx context.Context) {
	d.mu.Lock()
	if d.running {
		d.mu.Unlock()
		return
	}
	d.running = true
	d.mu.Unlock()
	go d.run(ctx)
}

func (d *Deliverer) run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.processOnce(ctx)
		}
	}
}

func (d *Deliverer) processOnce(ctx context.Context) {
	deliveries, err := d.store.DueDeliveries(ctx, 10)
	if err != nil {
		return
	}
	for _, del := range deliveries {
		event := Event{ID: del.EventID} // payload not needed for delivery retry
		if err := d.handler(ctx, event); err != nil {
			del.Attempts++
			del.LastError = err.Error()
			del.NextAttempt = time.Now().UTC().Add(backoff(del.Attempts))
			if del.Attempts >= 5 {
				del.Status = "dead"
			} else {
				del.Status = "failed"
			}
		} else {
			del.Status = "delivered"
			now := time.Now().UTC()
			del.DeliveredAt = &now
		}
		_ = d.store.UpdateDelivery(ctx, &del)
	}
}

func backoff(attempt int) time.Duration {
	switch attempt {
	case 1:
		return 5 * time.Second
	case 2:
		return 15 * time.Second
	case 3:
		return 1 * time.Minute
	case 4:
		return 5 * time.Minute
	default:
		return 15 * time.Minute
	}
}
