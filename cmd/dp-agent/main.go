// Command dp-agent runs on every node. It dials the control plane outbound
// (mTLS), enrolls with a one-time token, and maintains a bidirectional
// Connect stream for job dispatch and telemetry.
package main

import (
	"bufio"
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
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/hacrex/Deploy-Panel/internal/agent"
	agentproto "github.com/hacrex/Deploy-Panel/internal/agent/proto"

	rtruntime "github.com/hacrex/Deploy-Panel/internal/runtime"
)

var version = "0.0.0-dev"

func main() {
	server := flag.String("server", "", "control plane address, for example panel.example.com:8443")
	token := flag.String("enroll-token", "", "one-time enrollment token (or set DP_ENROLL_TOKEN env var)")
	nodeName := flag.String("node-name", "", "human-readable node name")
	flag.Parse()

	if *server == "" {
		fmt.Fprintln(os.Stderr, "dp-agent: --server is required")
		os.Exit(2)
	}
	if *token == "" {
		*token = os.Getenv("DP_ENROLL_TOKEN")
	}
	if *token == "" {
		fmt.Fprintln(os.Stderr, "dp-agent: --enroll-token or DP_ENROLL_TOKEN is required")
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

	// ---- Telemetry goroutines -------------------------------------------
	// Logs, stats and incidents stream back over the same Connect stream,
	// keyed by site. Site containers are docker containers named
	// dpd-site-<siteID>; they are discovered initially and re-discovered
	// periodically so newly applied sites are picked up without a restart.
	teleCtx, teleCancel := context.WithCancel(ctx)
	defer teleCancel()

	type teleContainer struct {
		siteID string
		name   string // docker container name, e.g. dpd-site-<siteID>
	}
	type telemetry struct {
		mu    sync.Mutex
		sites map[string]teleContainer // siteID -> container
		logs  map[string][]*agentproto.LogLine
		stats map[string][]*agentproto.StatsSample
	}
	tel := &telemetry{
		sites: make(map[string]teleContainer),
		logs:  make(map[string][]*agentproto.LogLine),
		stats: make(map[string][]*agentproto.StatsSample),
	}

	// discoverSiteContainers registers all running dpd-site-* containers.
	discoverSiteContainers := func() {
		out, err := exec.CommandContext(teleCtx, "docker", "ps",
			"--filter", "name=dpd-site-",
			"--format", "{{.ID}} {{.Names}}").Output()
		if err != nil {
			log.Printf("dp-agent: container discovery: %v", err)
			return
		}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			parts := strings.Fields(line)
			if len(parts) < 2 {
				continue
			}
			_, cname := parts[0], parts[1]
			if !strings.HasPrefix(cname, "dpd-site-") {
				continue
			}
			siteID := strings.TrimPrefix(cname, "dpd-site-")
			tel.mu.Lock()
			tel.sites[siteID] = teleContainer{siteID: siteID, name: cname}
			tel.mu.Unlock()
		}
	}
	discoverSiteContainers()

	containerName := func(siteID string) string {
		tel.mu.Lock()
		defer tel.mu.Unlock()
		if c, ok := tel.sites[siteID]; ok {
			return c.name
		}
		return ""
	}

	snapshot := func() []teleContainer {
		tel.mu.Lock()
		defer tel.mu.Unlock()
		out := make([]teleContainer, 0, len(tel.sites))
		for _, c := range tel.sites {
			out = append(out, c)
		}
		return out
	}

	takeSnapshotLogs := func(siteID string) []*agentproto.LogLine {
		tel.mu.Lock()
		defer tel.mu.Unlock()
		lines := tel.logs[siteID]
		out := make([]*agentproto.LogLine, len(lines))
		copy(out, lines)
		return out
	}
	takeSnapshotStats := func(siteID string) []*agentproto.StatsSample {
		tel.mu.Lock()
		defer tel.mu.Unlock()
		samples := tel.stats[siteID]
		out := make([]*agentproto.StatsSample, len(samples))
		copy(out, samples)
		return out
	}

	// inspectContainerState reads exit code, OOM-killed and restart count for
	// a container via docker inspect (best-effort; zero values on failure).
	inspectContainerState := func(ctx context.Context, name string) (int32, bool, int32) {
		out, err := exec.CommandContext(ctx, "docker", "inspect",
			"--format", "{{.State.ExitCode}}|{{.State.OomKilled}}|{{.State.RestartCount}}", name).Output()
		if err != nil {
			return 0, false, 0
		}
		parts := strings.Split(strings.TrimSpace(string(out)), "|")
		exitCode := int32(0)
		if len(parts) > 0 {
			fmt.Sscanf(parts[0], "%d", &exitCode)
		}
		oomKilled := len(parts) > 1 && strings.EqualFold(strings.TrimSpace(parts[1]), "true")
		restartCount := int32(0)
		if len(parts) > 2 {
			fmt.Sscanf(parts[2], "%d", &restartCount)
		}
		return exitCode, oomKilled, restartCount
	}

	// (1) Logs: tail existing lines then follow new lines via docker logs
	// --follow, and send LogBatch messages every ~2s.
	go func() {
		type logLine struct {
			siteID string
			stream string
			line   string
		}
		logChan := make(chan logLine, 1024)

		startLogTail := func(c teleContainer) {
			rc, err := driver.Logs(teleCtx, c.siteID, rtruntime.LogOptions{Follow: true, Tail: 50})
			if err != nil {
				log.Printf("dp-agent: logs tail %s: %v", c.name, err)
				return
			}
			go func() {
				defer rc.Close()
				sc := bufio.NewScanner(rc)
				sc.Buffer(make([]byte, 1024*1024), 1024*1024)
				for sc.Scan() {
					line := sc.Text()
					select {
					case logChan <- logLine{c.siteID, "stdout", line}:
					case <-teleCtx.Done():
						return
					}
				}
			}()
		}

		tailed := make(map[string]bool)
		startTailing := func() {
			for _, c := range snapshot() {
				if !tailed[c.siteID] {
					tailed[c.siteID] = true
					startLogTail(c)
				}
			}
		}
		startTailing()

		discoveryTick := time.NewTicker(10 * time.Second)
		defer discoveryTick.Stop()
		flushTick := time.NewTicker(2 * time.Second)
		defer flushTick.Stop()

		pending := make(map[string][]*agentproto.LogLine) // siteID -> lines awaiting flush
		flush := func() error {
			for siteID, lines := range pending {
				if len(lines) == 0 {
					continue
				}
				if err := stream.Send(&agentproto.AgentMessage{
					Logs: &agentproto.LogBatch{
						SiteId:    siteID,
						Container: containerName(siteID),
						Lines:     lines,
					},
				}); err != nil {
					return err
				}
			}
			pending = make(map[string][]*agentproto.LogLine)
			return nil
		}

		for {
			select {
			case <-teleCtx.Done():
				_ = flush()
				return
			case <-discoveryTick.C:
				discoverSiteContainers()
				startTailing()
			case <-flushTick.C:
				if err := flush(); err != nil {
					log.Printf("dp-agent: log batch send failed: %v", err)
					return
				}
			case ll := <-logChan:
				line := &agentproto.LogLine{
					UnixNs: time.Now().UnixNano(),
					Stream: ll.stream,
					Line:   ll.line,
				}
				tel.mu.Lock()
				tel.logs[ll.siteID] = append(tel.logs[ll.siteID], line)
				if n := len(tel.logs[ll.siteID]); n > 200 {
					tel.logs[ll.siteID] = tel.logs[ll.siteID][n-200:]
				}
				tel.mu.Unlock()
				pending[ll.siteID] = append(pending[ll.siteID], line)
			}
		}
	}()

	// (2) Stats: sample each site container via docker stats every ~5s.
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-teleCtx.Done():
				return
			case <-ticker.C:
				for _, c := range snapshot() {
					samples, err := driver.Stats(teleCtx, c.siteID)
					if err != nil {
						log.Printf("dp-agent: stats %s: %v", c.name, err)
						continue
					}
					var protoSamples []*agentproto.StatsSample
					for s := range samples {
						ps := &agentproto.StatsSample{
							UnixS:    s.At.Unix(),
							CpuMilli: s.CPUMilli,
							MemBytes: s.MemBytes,
							NetRx:    s.NetRx,
							NetTx:    s.NetTx,
							BlkR:     s.BlkR,
							BlkW:     s.BlkW,
						}
						protoSamples = append(protoSamples, ps)
						tel.mu.Lock()
						tel.stats[c.siteID] = append(tel.stats[c.siteID], ps)
						if n := len(tel.stats[c.siteID]); n > 100 {
							tel.stats[c.siteID] = tel.stats[c.siteID][n-100:]
						}
						tel.mu.Unlock()
					}
					if len(protoSamples) == 0 {
						continue
					}
					if err := stream.Send(&agentproto.AgentMessage{
						Stats: &agentproto.StatsBatch{
							SiteId:    c.siteID,
							Container: c.name,
							Samples:   protoSamples,
						},
					}); err != nil {
						log.Printf("dp-agent: stats batch send failed: %v", err)
						return
					}
				}
			}
		}
	}()

	// (3) Events: detect container die/oom/restart via docker events and emit
	// Incident messages carrying the last log lines and stats for the site.
	// Note: driver.Events collapses "stop" and "die" into a single "stop"
	// kind, so docker events is read directly to keep the action distinct.
	go func() {
		cmd := exec.CommandContext(teleCtx, "docker", "events", "--format", "json")
		reader, err := cmd.StdoutPipe()
		if err != nil {
			log.Printf("dp-agent: events pipe: %v", err)
			return
		}
		if err := cmd.Start(); err != nil {
			reader.Close()
			log.Printf("dp-agent: events start: %v", err)
			return
		}
		defer reader.Close()
		dec := json.NewDecoder(reader)
		for {
			select {
			case <-teleCtx.Done():
				return
			default:
			}
			var evt struct {
				Type     string `json:"Type"`
				Action   string `json:"Action"`
				TimeNano int64  `json:"timeNano"`
				Actor    struct {
					ID         string            `json:"ID"`
					Attributes map[string]string `json:"Attributes"`
				} `json:"Actor"`
			}
			if err := dec.Decode(&evt); err != nil {
				return
			}
			if evt.Type != "container" {
				continue
			}
			cname, ok := evt.Actor.Attributes["name"]
			if !ok || !strings.HasPrefix(cname, "dpd-site-") {
				continue
			}
			siteID := strings.TrimPrefix(cname, "dpd-site-")

			tel.mu.Lock()
			switch evt.Action {
			case "start":
				tel.sites[siteID] = teleContainer{siteID: siteID, name: cname}
			case "stop", "die":
				delete(tel.sites, siteID)
			}
			tel.mu.Unlock()

			if evt.Action != "die" && evt.Action != "oom" && evt.Action != "restart" {
				continue
			}

			exitCode, oomKilled, restartCount := inspectContainerState(teleCtx, cname)
			if err := stream.Send(&agentproto.AgentMessage{
				Incident: &agentproto.Incident{
					SiteId:       siteID,
					Container:    cname,
					Kind:         evt.Action,
					ExitCode:     exitCode,
					OomKilled:    oomKilled,
					RestartCount: restartCount,
					LastLogs:     takeSnapshotLogs(siteID),
					LastStats:    takeSnapshotStats(siteID),
					UnixMs:       time.Now().UnixMilli(),
				},
			}); err != nil {
				log.Printf("dp-agent: incident send failed: %v", err)
				return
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
			case "site.rollback":
				jobResult.Ok, jobResult.Error = runRollbackJob(ctx, driver, job)
			case "volume.mount":
				jobResult.Ok, jobResult.Error = runVolumeMountJob(ctx, driver, job)
			case "volume.unmount":
				jobResult.Ok, jobResult.Error = runVolumeUnmountJob(ctx, driver, job)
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
		Image     string            `json:"image"`
		SourceKind string            `json:"source_kind"`
		SourceRef  string            `json:"source_ref"`
		Env        map[string]string `json:"env,omitempty"`
		Volumes    []struct {
			Name      string `json:"name"`
			MountPath string `json:"mount_path"`
		} `json:"volumes,omitempty"`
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
	for _, v := range payload.Volumes {
		spec.Volumes = append(spec.Volumes, rtruntime.VolumeMount{Name: v.Name, MountPath: v.MountPath})
	}
	if _, err := driver.Apply(ctx, spec); err != nil {
		return false, fmt.Errorf("apply: %w", err).Error()
	}
	return true, ""
}

// runRollbackJob stops the site's current container and starts the previous
// revision's image via the Docker driver.
func runRollbackJob(ctx context.Context, driver *rtruntime.DockerDriver, job *agentproto.Job) (bool, string) {
	var payload struct {
		Image string `json:"image"`
	}
	if err := json.Unmarshal(job.PayloadJson, &payload); err != nil {
		return false, fmt.Errorf("parse payload: %w", err).Error()
	}
	if payload.Image == "" {
		return false, "rollback payload missing image"
	}
	if err := driver.Rollback(ctx, job.SiteId, payload.Image); err != nil {
		return false, fmt.Errorf("rollback: %w", err).Error()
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

// runVolumeMountJob ensures the Docker volume for a site volume exists on the
// node. The volume is mounted into the site's container at the next
// site.apply; this job only creates the backing volume.
func runVolumeMountJob(ctx context.Context, driver *rtruntime.DockerDriver, job *agentproto.Job) (bool, string) {
	var payload struct {
		SiteID    string `json:"site_id"`
		Volume    string `json:"volume"`
		MountPath string `json:"mount_path,omitempty"`
	}
	if err := json.Unmarshal(job.PayloadJson, &payload); err != nil {
		return false, fmt.Errorf("parse payload: %w", err).Error()
	}
	if payload.SiteID == "" || payload.Volume == "" {
		return false, "volume mount payload missing site_id or volume"
	}
	if err := driver.VolumeCreate(ctx, rtruntime.VolumeName(payload.SiteID, payload.Volume)); err != nil {
		return false, fmt.Errorf("volume mount: %w", err).Error()
	}
	return true, ""
}

// runVolumeUnmountJob removes the Docker volume for a site volume. It fails
// while a container still mounts the volume, so detach must precede removal.
func runVolumeUnmountJob(ctx context.Context, driver *rtruntime.DockerDriver, job *agentproto.Job) (bool, string) {
	var payload struct {
		SiteID string `json:"site_id"`
		Volume string `json:"volume"`
	}
	if err := json.Unmarshal(job.PayloadJson, &payload); err != nil {
		return false, fmt.Errorf("parse payload: %w", err).Error()
	}
	if payload.SiteID == "" || payload.Volume == "" {
		return false, "volume unmount payload missing site_id or volume"
	}
	if err := driver.VolumeRemove(ctx, rtruntime.VolumeName(payload.SiteID, payload.Volume)); err != nil {
		return false, fmt.Errorf("volume unmount: %w", err).Error()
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
