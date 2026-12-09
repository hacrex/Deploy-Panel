// Command dp-agent runs on every node. It dials the control plane outbound
// (mTLS), enrolls with a one-time token, and maintains a bidirectional
// Connect stream for job dispatch and telemetry.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/OWNER/deploypanel/internal/agent"
	agentproto "github.com/OWNER/deploypanel/internal/agent/proto"

	rtruntime "github.com/OWNER/deploypanel/internal/runtime"
)

var version = "0.0.0-dev"

func main() {
	server := flag.String("server", "", "control plane address, for example panel.example.com:8443")
	token := flag.String("enroll-token", "", "one-time enrollment token")
	nodeName := flag.String("node-name", "", "human-readable node name")
	flag.Parse()

	if *server == "" {
		fmt.Fprintln(os.Stderr, "dp-agent: --server is required")
		os.Exit(2)
	}
	if *token == "" {
		fmt.Fprintln(os.Stderr, "dp-agent: --enroll-token is required")
		os.Exit(2)
	}
	if *nodeName == "" {
		*nodeName = hostname()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("dp-agent %s: enrolling at %s as %q", version, *server, *nodeName)

	driver, err := rtruntime.NewDockerDriver()
	if err != nil {
		log.Fatalf("docker driver: %v", err)
	}

	for {
		if err := runOnce(ctx, *server, *token, *nodeName, driver); err != nil {
			if err == context.Canceled || err == context.DeadlineExceeded {
				return
			}
			log.Printf("dp-agent: connection lost: %v; reconnecting in 5s", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		return
	}
}

func runOnce(ctx context.Context, server, token, nodeName string, driver *rtruntime.DockerDriver) error {
	// Generate a local client cert for mTLS.
	certPEM, keyPEM, err := generateSelfSignedCert(nodeName)
	if err != nil {
		return fmt.Errorf("generate cert: %w", err)
	}

	tlsConfig, err := tlsConfigFromPEM(certPEM, keyPEM)
	if err != nil {
		return fmt.Errorf("tls config: %w", err)
	}

	// Dial the control plane with mTLS.
	conn, err := grpc.NewClient(server, grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()

	client := agent.NewClient(conn)

	// Enroll: exchange one-time token for a node ID.
	info := agent.NodeInfo{
		Arch:      runtime.GOARCH,
		CPUMilli:  0,
		MemMB:     0,
		DiskMB:    0,
		AgentVer:  version,
		DockerVer: "",
	}
	nodeID, _, pubKey, err := client.Enroll(ctx, token, nodeName, keyPEM, info)
	if err != nil {
		return fmt.Errorf("enroll: %w", err)
	}
	log.Printf("dp-agent: enrolled as %s", nodeID)

	// Connect stream for bidirectional telemetry + job dispatch.
	stream, err := client.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect stream: %w", err)
	}
	defer stream.Close()

	// Start heartbeat loop.
	hbCtx, hbCancel := context.WithCancel(ctx)
	defer hbCancel()
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				msg := &agentproto.AgentMessage{
					Heartbeat: &agentproto.Heartbeat{
						UnixMs: time.Now().UnixMilli(),
						Info:   &agentproto.NodeInfo{Agentver: version},
					},
				}
				if err := stream.Send(msg); err != nil {
					log.Printf("dp-agent: heartbeat send failed: %v", err)
					return
				}
			}
		}
	}()

	// Receive loop: handle jobs, pings from control plane.
	for {
		msg, err := stream.Recv()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("recv: %w", err)
		}
		if msg.Ping != nil {
			resp := &agentproto.AgentMessage{
				Heartbeat: &agentproto.Heartbeat{UnixMs: time.Now().UnixMilli()},
			}
			if err := stream.Send(resp); err != nil {
				return fmt.Errorf("send heartbeat: %w", err)
			}
			continue
		}
		if msg.Job != nil {
			job := msg.Job
			log.Printf("dp-agent: received job %s type=%s site=%s revision=%d",
				job.JobId, job.Type, job.SiteId, job.Revision)

			// Verify signature.
			if !agent.VerifyJob(pubKey, job.JobId, job.Type, job.SiteId, job.Revision,
				job.PayloadJson, job.Signature, job.ExpiresUnixMs) {
				log.Printf("dp-agent: job %s signature verification failed", job.JobId)
				continue
			}

			// Ack the job.
			if err := stream.Send(&agentproto.AgentMessage{
				JobAck: &agentproto.JobAck{JobId: job.JobId},
			}); err != nil {
				return fmt.Errorf("send ack: %w", err)
			}

			// Execute the job against the Docker driver and report the real result.
			jobResult := &agentproto.JobResult{JobId: job.JobId}
			switch job.Type {
			case "site.apply":
				jobResult.Ok, jobResult.Error = runApplyJob(ctx, driver, job)
			case "site.remove":
				jobResult.Ok, jobResult.Error = runRemoveJob(ctx, driver, job)
			default:
				jobResult.Ok = false
				jobResult.Error = fmt.Sprintf("unknown job type %q", job.Type)
			}
			if err := stream.Send(&agentproto.AgentMessage{
				JobResult: jobResult,
			}); err != nil {
				return fmt.Errorf("send result: %w", err)
			}
		}
	}

}

// runApplyJob parses a site.apply job payload and applies it via the Docker driver.
func runApplyJob(ctx context.Context, driver *rtruntime.DockerDriver, job *agentproto.Job) (bool, string) {
	var payload struct {
		Image      string            `json:"image"`
		SourceKind string            `json:"source_kind"`
		SourceRef  string            `json:"source_ref"`
		Env        map[string]string `json:"env,omitempty"`
	}
	if err := json.Unmarshal(job.PayloadJson, &payload); err != nil {
		return false, fmt.Errorf("parse payload: %w", err).Error()
	}

	spec := rtruntime.SiteRuntimeSpec{
		SiteID:   job.SiteId,
		Revision: job.Revision,
		Image:    payload.Image,
		Env:      payload.Env,
	}
	if _, err := driver.Apply(ctx, spec); err != nil {
		return false, fmt.Errorf("apply: %w", err).Error()
	}
	return true, ""
}

// runRemoveJob removes the site's container via the Docker driver.
func runRemoveJob(ctx context.Context, driver *rtruntime.DockerDriver, job *agentproto.Job) (bool, string) {
	if err := driver.Remove(ctx, job.SiteId); err != nil {
		return false, fmt.Errorf("remove: %w", err).Error()
	}
	return true, ""
}

func tlsConfigFromPEM(certPEM, keyPEM string) (*tls.Config, error) {
	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates:       []tls.Certificate{cert},
		InsecureSkipVerify: true, // MVP: control plane cert pinned later
	}, nil
}

func generateSelfSignedCert(commonName string) (certPEM, keyPEM string, err error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    time.Now().UTC(),
		NotAfter:     time.Now().UTC().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		return "", "", err
	}
	certBlock := &pem.Block{Type: "CERTIFICATE", Bytes: der}
	keyBlock, err := marshalEd25519PrivateKey(priv)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(certBlock)), string(pem.EncodeToMemory(keyBlock)), nil
}

func marshalEd25519PrivateKey(priv ed25519.PrivateKey) (*pem.Block, error) {
	// PKCS8 encoding for ed25519 private key.
	keyBytes, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	return &pem.Block{Type: "PRIVATE KEY", Bytes: keyBytes}, nil
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return h
}
