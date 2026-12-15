// Package agent provides the gRPC service for the agent protocol:
// Enroll (unary) and Connect (bidirectional stream). See agent.proto.
package agent

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentproto "github.com/hacrex/Deploy-Panel/internal/agent/proto"
	"github.com/hacrex/Deploy-Panel/internal/id"
	obs "github.com/hacrex/Deploy-Panel/internal/obs"
)

// AgentServiceServer is the server-side API for the AgentService.
type AgentServiceServer interface {
	Enroll(context.Context, *agentproto.EnrollRequest) (*agentproto.EnrollResponse, error)
	Connect(grpc.ServerStream) error
}

// UnimplementedAgentServiceServer can be embedded to avoid implementing all methods.
type UnimplementedAgentServiceServer struct{}

func (UnimplementedAgentServiceServer) Enroll(context.Context, *agentproto.EnrollRequest) (*agentproto.EnrollResponse, error) {
	return nil, status.Errorf(codes.Unimplemented, "method Enroll not implemented")
}
func (UnimplementedAgentServiceServer) Connect(grpc.ServerStream) error {
	return status.Errorf(codes.Unimplemented, "method Connect not implemented")
}

// service implements AgentServiceServer.
type service struct {
	registry *Registry
	obsSvc   obs.Store
	db       *sql.DB
	signer   *Signer
}

func NewService(registry *Registry, obsSvc obs.Store, db *sql.DB, signer *Signer) *service {
	return &service{registry: registry, obsSvc: obsSvc, db: db, signer: signer}
}

func (s *service) Enroll(ctx context.Context, req *agentproto.EnrollRequest) (*agentproto.EnrollResponse, error) {
	info := NodeInfo{
		Arch:      req.Info.Arch,
		CPUMilli:  req.Info.Cpumilli,
		MemMB:     req.Info.Memmb,
		DiskMB:    req.Info.Diskmb,
		AgentVer:  req.Info.Agentver,
		DockerVer: req.Info.Dockerver,
	}
	node, certPEM, err := s.registry.Enroll(ctx, req.Token, req.NodeName, string(req.CsrPem), info)
	if err != nil {
		switch {
		case err == ErrInvalidToken:
			return nil, status.Error(codes.InvalidArgument, err.Error())
		case err == ErrNodeExists:
			return nil, status.Error(codes.AlreadyExists, err.Error())
		default:
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	return &agentproto.EnrollResponse{
		NodeID:           node.ID,
		ClientCertPem:    []byte(certPEM),
		JobSigningPubkey: s.signer.PublicKey(),
	}, nil
}

func (s *service) Connect(stream grpc.ServerStream) error {
	ctx := stream.Context()
	for {
		in := &agentproto.AgentMessage{}
		if err := stream.RecvMsg(in); err != nil {
			return err // io.EOF = client closed
		}
		if err := s.handleAgentMessage(ctx, stream, in); err != nil {
			return err
		}
	}
}

func (s *service) handleAgentMessage(ctx context.Context, stream grpc.ServerStream, msg *agentproto.AgentMessage) error {
	switch {
	case msg.Heartbeat != nil:
		h := msg.Heartbeat
		if h.Info != nil {
			if err := s.registry.Heartbeat(ctx, h.Info.Agentver /* node id not in heartbeat */, time.UnixMilli(h.UnixMs)); err != nil {
				return status.Error(codes.Internal, err.Error())
			}
			// Send a Ping back.
			out := &agentproto.ControlMessage{Ping: &agentproto.Ping{UnixMs: time.Now().UnixMilli()}}
			if err := stream.SendMsg(out); err != nil {
				return err
			}
		}
	case msg.JobResult != nil:
		// Record job result (stub for MVP - dispatcher handles this).
		_ = msg.JobResult
	case msg.Logs != nil:
		if err := s.ingestLogBatch(ctx, msg.Logs); err != nil {
			return status.Error(codes.Internal, err.Error())
		}
	case msg.Stats != nil:
		if err := s.ingestStatsBatch(ctx, msg.Stats); err != nil {
			return status.Error(codes.Internal, err.Error())
		}
	case msg.Incident != nil:
		if err := s.ingestIncident(ctx, msg.Incident); err != nil {
			return status.Error(codes.Internal, err.Error())
		}
	case msg.Event != nil:
		// Event (site start/stop/die/oom/health_status/restart). No v0.1
		// storage table exists yet; ingested and acknowledged here.
		_ = msg.Event
	case msg.Observed != nil:
		// ObservedState (per-site spec revision/state). No v0.1 storage
		// table exists yet; ingested and acknowledged here.
		_ = msg.Observed
	}
	return nil
}

// ingestLogBatch persists a LogBatch's lines into the obs store.
func (s *service) ingestLogBatch(ctx context.Context, lb *agentproto.LogBatch) error {
	lines := make([]obs.LogLine, 0, len(lb.Lines))
	for _, ll := range lb.Lines {
		lines = append(lines, obs.LogLine{
			SiteID:    lb.SiteId,
			Container: lb.Container,
			At:        time.Unix(0, ll.UnixNs).UTC(),
			Stream:    ll.Stream,
			Line:      ll.Line,
		})
	}
	return s.obsSvc.InsertLogLines(ctx, lines)
}

// ingestStatsBatch persists a StatsBatch's samples into the obs store.
func (s *service) ingestStatsBatch(ctx context.Context, sb *agentproto.StatsBatch) error {
	for _, ss := range sb.Samples {
		if err := s.obsSvc.InsertStatsSample(ctx, obs.StatsSample{
			SiteID:    sb.SiteId,
			Container: sb.Container,
			At:        time.Unix(ss.UnixS, 0).UTC(),
			CPUMilli:  ss.CpuMilli,
			MemBytes:  ss.MemBytes,
			NetRx:     ss.NetRx,
			NetTx:     ss.NetTx,
			BlkR:      ss.BlkR,
			BlkW:      ss.BlkW,
		}); err != nil {
			return err
		}
	}
	return nil
}

// ingestIncident stores an Incident row into the incidents table. The Connect
// stream does not carry a node id, so the node is resolved via the site the
// incident's container runs on.
func (s *service) ingestIncident(ctx context.Context, inc *agentproto.Incident) error {
	var nodeID sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT node_id FROM sites WHERE id = ?`, inc.SiteId).Scan(&nodeID); err != nil {
		if err == sql.ErrNoRows {
			// Site not known to the control plane yet; cannot attribute.
			return nil
		}
		return err
	}
	if !nodeID.Valid || nodeID.String == "" {
		return nil
	}

	// Normalize the docker event action to an incident kind the incidents
	// table accepts (crash | oom | unhealthy | restart_loop). The agent
	// reports raw docker actions (die, oom, restart).
	kind := inc.Kind
	switch kind {
	case "die":
		kind = "crash"
	case "restart":
		kind = "restart_loop"
	}

	lastLogs, err := json.Marshal(inc.LastLogs)
	if err != nil {
		return err
	}
	lastStats, err := json.Marshal(inc.LastStats)
	if err != nil {
		return err
	}
	oomKilled := int64(0)
	if inc.OomKilled {
		oomKilled = 1
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO incidents (id, site_id, node_id, container, kind, exit_code, oom_killed, restart_count, last_logs, last_stats, at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id.New(), inc.SiteId, nodeID.String, inc.Container, kind, inc.ExitCode, oomKilled, inc.RestartCount,
		string(lastLogs), string(lastStats), time.UnixMilli(inc.UnixMs).UTC().Format(time.RFC3339))
	return err
}

// ---- service registration -------------------------------------------------

// ServiceDesc is the gRPC service descriptor for AgentService.
var ServiceDesc = grpc.ServiceDesc{
	ServiceName: "deploypanel.agent.v1.AgentService",
	HandlerType: (*AgentServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "Enroll",
			Handler: func(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
				in := new(agentproto.EnrollRequest)
				if err := dec(in); err != nil {
					return nil, err
				}
				if interceptor == nil {
					return srv.(AgentServiceServer).Enroll(ctx, in)
				}
				info := &grpc.UnaryServerInfo{
					Server:     srv,
					FullMethod: "/deploypanel.agent.v1.AgentService/Enroll",
				}
				return interceptor(ctx, in, info, func(ctx context.Context, req interface{}) (interface{}, error) {
					return srv.(AgentServiceServer).Enroll(ctx, req.(*agentproto.EnrollRequest))
				})
			},
		},
	},
	Streams: []grpc.StreamDesc{
		{
			StreamName:    "Connect",
			ServerStreams: true,
			ClientStreams: true,
			Handler: func(srv interface{}, stream grpc.ServerStream) error {
				return srv.(AgentServiceServer).Connect(stream)
			},
		},
	},
	Metadata: "proto/deploypanel/agent/v1/agent.proto",
}

// RegisterService registers the service with a gRPC server.
func RegisterService(srv *grpc.Server, impl AgentServiceServer) {
	srv.RegisterService(&ServiceDesc, impl)
}

// ---- Client ---------------------------------------------------------------

// Client is the client-side API for the AgentService.
type Client interface {
	Enroll(ctx context.Context, token, nodeName, csrPEM string, info NodeInfo) (nodeID, certPEM string, pubKey []byte, err error)
	Connect(ctx context.Context) (ClientStream, error)
}

// ClientStream is a bidirectional stream to the control plane.
type ClientStream interface {
	Send(msg *agentproto.AgentMessage) error
	Recv() (*agentproto.ControlMessage, error)
	Close() error
}

type client struct {
	conn   *grpc.ClientConn
	signer *Signer
}

func NewClient(conn *grpc.ClientConn) Client {
	return &client{conn: conn}
}

func (c *client) Enroll(ctx context.Context, token, nodeName, csrPEM string, info NodeInfo) (string, string, []byte, error) {
	req := &agentproto.EnrollRequest{
		Token:    token,
		NodeName: nodeName,
		CsrPem:   []byte(csrPEM),
		Info: &agentproto.NodeInfo{
			Arch:      info.Arch,
			Cpumilli:  info.CPUMilli,
			Memmb:     info.MemMB,
			Diskmb:    info.DiskMB,
			Agentver:  info.AgentVer,
			Dockerver: info.DockerVer,
		},
	}
	var resp agentproto.EnrollResponse
	if err := grpc.Invoke(ctx, "/deploypanel.agent.v1.AgentService/Enroll", req, &resp, c.conn); err != nil {
		return "", "", nil, err
	}
	return resp.NodeID, string(resp.ClientCertPem), resp.JobSigningPubkey, nil
}

func (c *client) Connect(ctx context.Context) (ClientStream, error) {
	stream, err := c.conn.NewStream(ctx, &ServiceDesc.Streams[0], "/deploypanel.agent.v1.AgentService/Connect")
	if err != nil {
		return nil, err
	}
	return &clientStream{stream: stream}, nil
}

type clientStream struct {
	stream grpc.ClientStream
}

func (cs *clientStream) Send(msg *agentproto.AgentMessage) error {
	return cs.stream.SendMsg(msg)
}

func (cs *clientStream) Recv() (*agentproto.ControlMessage, error) {
	msg := &agentproto.ControlMessage{}
	if err := cs.stream.RecvMsg(msg); err != nil {
		return nil, err
	}
	return msg, nil
}

func (cs *clientStream) Close() error {
	return cs.stream.CloseSend()
}

// ---- Job signing helpers --------------------------------------------------

// SignJob signs a job's canonical payload and returns the signature.
func SignJob(signer *Signer, jobID, jobType, siteID string, revision int64, payload []byte, expiresUnixMS int64) ([]byte, error) {
	return signer.SignJob(jobID, jobType, siteID, revision, payload, expiresUnixMS)
}

// VerifyJob verifies a job signature using the given public key.
func VerifyJob(pub ed25519.PublicKey, jobID, jobType, siteID string, revision int64, payload, signature []byte, expiresUnixMS int64) bool {
	msg := canonicalJobMsg(jobID, jobType, siteID, revision, payload, expiresUnixMS)
	return ed25519.Verify(pub, msg, signature)
}

// CanonicalJobMsg returns the canonical message bytes for a job.
func CanonicalJobMsg(jobID, jobType, siteID string, revision int64, payload []byte, expiresUnixMS int64) []byte {
	return canonicalJobMsg(jobID, jobType, siteID, revision, payload, expiresUnixMS)
}

var _ AgentServiceServer = (*service)(nil)
