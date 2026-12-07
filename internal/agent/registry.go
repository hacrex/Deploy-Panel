// Package agent implements the control-plane side of the agent protocol:
// enrollment, node registry, signed job issuance and the bidirectional
// Connect stream. See proto/deploypanel/agent/v1/agent.proto.
package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/OWNER/deploypanel/internal/id"
)

// Node represents an enrolled agent node.
type Node struct {
	ID          string
	Name        string
	Status      string // pending, online, offline, draining
	PublicIP    string
	Arch        string
	CPUMilli    int64
	MemMB       int64
	DiskMB      int64
	AgentVer    string
	DockerVer   string
	CertSerial  string
	LastSeenAt  time.Time
	Labels      map[string]string
	CreatedAt   time.Time
}

// Store is the persistence port for the agent registry.
type Store interface {
	NodeExists(ctx context.Context, name string) (bool, error)
	CreateNode(ctx context.Context, n *Node, certPEM string) error
	GetNode(ctx context.Context, id string) (*Node, error)
	UpdateNodeStatus(ctx context.Context, id, status string) error
	UpdateNodeLastSeen(ctx context.Context, id string, at time.Time) error
}

// DBStore implements Store over *sql.DB using the nodes table.
type DBStore struct{ db *sql.DB }

func NewDBStore(db *sql.DB) *DBStore { return &DBStore{db: db} }

func (s *DBStore) NodeExists(ctx context.Context, name string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE name=?`, name).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *DBStore) CreateNode(ctx context.Context, n *Node, certPEM string) error {
	if n.ID == "" {
		n.ID = id.New()
	}
	n.Status = "pending"
	n.CreatedAt = time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO nodes (id, name, status, public_ip, arch, cpu_milli, mem_mb, disk_mb,
			agent_version, docker_version, cert_serial, last_seen_at, labels, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID, n.Name, n.Status, n.PublicIP, n.Arch, n.CPUMilli, n.MemMB, n.DiskMB,
		n.AgentVer, n.DockerVer, certSerial(certPEM), n.LastSeenAt.UTC().Format(time.RFC3339),
		encodeLabels(n.Labels), n.CreatedAt.UTC().Format(time.RFC3339))
	return err
}

func (s *DBStore) GetNode(ctx context.Context, id string) (*Node, error) {
	var n Node
	var certSerial, labels, createdAt, lastSeen string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, status, public_ip, arch, cpu_milli, mem_mb, disk_mb,
			agent_version, docker_version, cert_serial, last_seen_at, labels, created_at
		 FROM nodes WHERE id=?`, id).Scan(
		&n.ID, &n.Name, &n.Status, &n.PublicIP, &n.Arch, &n.CPUMilli, &n.MemMB, &n.DiskMB,
		&n.AgentVer, &n.DockerVer, &certSerial, &lastSeen, &labels, &createdAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNodeNotFound
		}
		return nil, err
	}
	n.CertSerial = certSerial
	n.Labels = decodeLabels(labels)
	if t, perr := time.Parse(time.RFC3339, createdAt); perr == nil {
		n.CreatedAt = t
	}
	if t, perr := time.Parse(time.RFC3339, lastSeen); perr == nil {
		n.LastSeenAt = t
	}
	return &n, nil
}

func (s *DBStore) UpdateNodeStatus(ctx context.Context, id, status string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET status=? WHERE id=?`, status, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNodeNotFound
	}
	return nil
}

func (s *DBStore) UpdateNodeLastSeen(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE nodes SET last_seen_at=? WHERE id=?`,
		at.UTC().Format(time.RFC3339), id)
	return err
}

func encodeLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return "{}"
	}
	b, err := json.Marshal(labels)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func decodeLabels(s string) map[string]string {
	out := map[string]string{}
	if s == "" || s == "{}" {
		return out
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return out
	}
	return m
}

// Registry tracks enrolled agent nodes.
type Registry struct {
	store  Store
	mu     sync.RWMutex
	nodes  map[string]*Node // id -> node
	byName map[string]*Node // name -> node
}

func NewRegistry(store Store) *Registry {
	return &Registry{store: store, nodes: map[string]*Node{}, byName: map[string]*Node{}}
}

var (
	ErrNodeNotFound = errors.New("node not found")
	ErrNodeExists   = errors.New("node already exists")
	ErrInvalidToken = errors.New("invalid enrollment token")
)

// Enroll validates a one-time enrollment token and registers a new node.
// Returns the node ID and the issued client certificate PEM.
func (r *Registry) Enroll(ctx context.Context, token, nodeName, csrPEM string, info NodeInfo) (*Node, string, error) {
	if token == "" || nodeName == "" {
		return nil, "", ErrInvalidToken
	}
	exists, err := r.store.NodeExists(ctx, nodeName)
	if err != nil {
		return nil, "", err
	}
	if exists {
		return nil, "", ErrNodeExists
	}

	if !validEnrollmentToken(token) {
		return nil, "", ErrInvalidToken
	}

	n := &Node{
		Name:      nodeName,
		Arch:      info.Arch,
		CPUMilli:  info.CPUMilli,
		MemMB:     info.MemMB,
		DiskMB:    info.DiskMB,
		AgentVer:  info.AgentVer,
		DockerVer: info.DockerVer,
	}
	certPEM, err := issueCert(nodeName, csrPEM)
	if err != nil {
		return nil, "", fmt.Errorf("issue cert: %w", err)
	}
	n.CertSerial = certSerial(certPEM)

	if err := r.store.CreateNode(ctx, n, certPEM); err != nil {
		return nil, "", err
	}

	r.mu.Lock()
	r.nodes[n.ID] = n
	r.byName[nodeName] = n
	r.mu.Unlock()

	return n, certPEM, nil
}

// GetNode returns a node by ID from the in-memory cache, loading from store on miss.
func (r *Registry) GetNode(ctx context.Context, id string) (*Node, error) {
	r.mu.RLock()
	n, ok := r.nodes[id]
	r.mu.RUnlock()
	if ok {
		return n, nil
	}
	n, err := r.store.GetNode(ctx, id)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.nodes[n.ID] = n
	r.byName[n.Name] = n
	r.mu.Unlock()
	return n, nil
}

// Heartbeat updates last_seen_at and status for a node.
func (r *Registry) Heartbeat(ctx context.Context, id string, at time.Time) error {
	r.mu.RLock()
	n, ok := r.nodes[id]
	r.mu.RUnlock()
	if !ok {
		var err error
		n, err = r.store.GetNode(ctx, id)
		if err != nil {
			return err
		}
		r.mu.Lock()
		r.nodes[n.ID] = n
		r.byName[n.Name] = n
		r.mu.Unlock()
	}
	if err := r.store.UpdateNodeLastSeen(ctx, id, at); err != nil {
		return err
	}
	if err := r.store.UpdateNodeStatus(ctx, id, "online"); err != nil {
		return err
	}
	n.LastSeenAt = at
	n.Status = "online"
	return nil
}

// ListNodes returns all registered nodes.
func (r *Registry) ListNodes(ctx context.Context) ([]*Node, error) {
	r.mu.RLock()
	out := make([]*Node, 0, len(r.nodes))
	for _, n := range r.nodes {
		cp := *n
		out = append(out, &cp)
	}
	r.mu.RUnlock()
	return out, nil
}

// ---- Job signing ----------------------------------------------------------

// Signer issues and verifies job signatures.
type Signer struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

func NewSigner() *Signer {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(fmt.Sprintf("agent: cannot generate signing key: %v", err))
	}
	return &Signer{priv: priv, pub: pub}
}

// PublicKey returns the public key bytes (for agents to verify jobs).
func (s *Signer) PublicKey() []byte {
	return s.pub
}

// SignJob signs a job's canonical payload and returns the signature.
func (s *Signer) SignJob(jobID, jobType, siteID string, revision int64, payload []byte, expiresUnixMS int64) ([]byte, error) {
	msg := canonicalJobMsg(jobID, jobType, siteID, revision, payload, expiresUnixMS)
	sig, err := s.priv.Sign(nil, msg, nil)
	if err != nil {
		return nil, err
	}
	return sig, nil
}

// VerifyJob verifies a job signature.
func (s *Signer) VerifyJob(jobID, jobType, siteID string, revision int64, payload, signature []byte, expiresUnixMS int64) bool {
	msg := canonicalJobMsg(jobID, jobType, siteID, revision, payload, expiresUnixMS)
	return ed25519.Verify(s.pub, msg, signature)
}

func canonicalJobMsg(jobID, jobType, siteID string, revision int64, payload []byte, expiresUnixMS int64) []byte {
	var b []byte
	b = append(b, jobID...)
	b = append(b, 0)
	b = append(b, jobType...)
	b = append(b, 0)
	b = append(b, siteID...)
	b = append(b, 0)
	b = appendInt64(b, revision)
	b = append(b, 0)
	b = append(b, payload...)
	b = append(b, 0)
	b = appendInt64(b, expiresUnixMS)
	return b
}

// NodeInfo is the hardware/software info reported by an agent at enrollment.
type NodeInfo struct {
	Arch       string
	CPUMilli   int64
	MemMB      int64
	DiskMB     int64
	AgentVer   string
	DockerVer  string
}

// ---- helpers --------------------------------------------------------------

func validEnrollmentToken(token string) bool {
	// MVP: any non-empty token of sufficient length is accepted. Real
	// implementation validates against a hashed token stored in
	// enrollment_tokens with expiry/used_at checks.
	return len(token) >= 8
}

func issueCert(nodeName, csrPEM string) (string, error) {
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject: pkix.Name{CommonName: nodeName},
		NotBefore: time.Now().UTC(),
		NotAfter:  time.Now().UTC().Add(24 * time.Hour),
		KeyUsage:  x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}

func certSerial(certPEM string) string {
	sum := sha256.Sum256([]byte(certPEM))
	return hex.EncodeToString(sum[:])[:16]
}

func appendInt64(b []byte, v int64) []byte {
	for i := uint(0); i < 8; i++ {
		b = append(b, byte(v>>(8*(7-i))))
	}
	return b
}
