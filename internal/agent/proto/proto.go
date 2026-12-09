// Package proto contains manual protobuf message definitions matching
// proto/deploypanel/agent/v1/agent.proto. protoc is not available on this
// machine, so messages are defined as Go structs with protobuf struct tags
// and the proto.Message interface implemented by hand. proto.Marshal /
// proto.Unmarshal read the tags for wire encoding.
package proto

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/runtime/protoimpl"
)

// ---- Enroll ---------------------------------------------------------------

type EnrollRequest struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	Token    string    `protobuf:"bytes,1,opt,name=token,proto3" json:"token,omitempty"`
	NodeName string    `protobuf:"bytes,2,opt,name=node_name,json=nodeName,proto3" json:"node_name,omitempty"`
	CsrPem   []byte    `protobuf:"bytes,3,opt,name=csr_pem,json=csrPem,proto3" json:"csr_pem,omitempty"`
	Info     *NodeInfo `protobuf:"bytes,4,opt,name=info,proto3" json:"info,omitempty"`
}

func (m *EnrollRequest) Reset()         { *m = EnrollRequest{} }
func (m *EnrollRequest) String() string { return "EnrollRequest" }
func (m *EnrollRequest) ProtoMessage()  {}

type EnrollResponse struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	NodeID           string `protobuf:"bytes,1,opt,name=node_id,json=nodeId,proto3" json:"node_id,omitempty"`
	ClientCertPem    []byte `protobuf:"bytes,2,opt,name=client_cert_pem,json=clientCertPem,proto3" json:"client_cert_pem,omitempty"`
	CaPem            []byte `protobuf:"bytes,3,opt,name=ca_pem,json=caPem,proto3" json:"ca_pem,omitempty"`
	JobSigningPubkey []byte `protobuf:"bytes,4,opt,name=job_signing_pubkey,json=jobSigningPubkey,proto3" json:"job_signing_pubkey,omitempty"`
}

func (m *EnrollResponse) Reset()         { *m = EnrollResponse{} }
func (m *EnrollResponse) String() string { return "EnrollResponse" }
func (m *EnrollResponse) ProtoMessage()  {}

type NodeInfo struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	Arch      string `protobuf:"bytes,1,opt,name=arch,proto3" json:"arch,omitempty"`
	Cpumilli  int64  `protobuf:"varint,2,opt,name=cpu_milli,json=cpuMilli,proto3" json:"cpu_milli,omitempty"`
	Memmb     int64  `protobuf:"varint,3,opt,name=mem_mb,json=memMb,proto3" json:"mem_mb,omitempty"`
	Diskmb    int64  `protobuf:"varint,4,opt,name=disk_mb,json=diskMb,proto3" json:"disk_mb,omitempty"`
	Agentver  string `protobuf:"bytes,5,opt,name=agent_version,json=agentVersion,proto3" json:"agent_version,omitempty"`
	Dockerver string `protobuf:"bytes,6,opt,name=docker_version,json=dockerVersion,proto3" json:"docker_version,omitempty"`
}

func (m *NodeInfo) Reset()         { *m = NodeInfo{} }
func (m *NodeInfo) String() string { return "NodeInfo" }
func (m *NodeInfo) ProtoMessage()  {}

// ---- AgentMessage (agent -> control plane) -------------------------------

// Body fields are optional; exactly one should be set at a time.
type AgentMessage struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	Heartbeat *Heartbeat     `protobuf:"bytes,1,opt,name=heartbeat,proto3" json:"heartbeat,omitempty"`
	JobAck    *JobAck        `protobuf:"bytes,2,opt,name=job_ack,json=jobAck,proto3" json:"job_ack,omitempty"`
	JobResult *JobResult     `protobuf:"bytes,3,opt,name=job_result,json=jobResult,proto3" json:"job_result,omitempty"`
	Event     *Event         `protobuf:"bytes,4,opt,name=event,proto3" json:"event,omitempty"`
	Logs      *LogBatch      `protobuf:"bytes,5,opt,name=logs,proto3" json:"logs,omitempty"`
	Stats     *StatsBatch    `protobuf:"bytes,6,opt,name=stats,proto3" json:"stats,omitempty"`
	Incident  *Incident      `protobuf:"bytes,7,opt,name=incident,proto3" json:"incident,omitempty"`
	Observed  *ObservedState `protobuf:"bytes,8,opt,name=observed,proto3" json:"observed,omitempty"`
}

func (m *AgentMessage) Reset()         { *m = AgentMessage{} }
func (m *AgentMessage) String() string { return "AgentMessage" }
func (m *AgentMessage) ProtoMessage()  {}

// ---- ControlMessage (control plane -> agent) -----------------------------

type ControlMessage struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	Job  *Job  `protobuf:"bytes,1,opt,name=job,proto3" json:"job,omitempty"`
	Ping *Ping `protobuf:"bytes,2,opt,name=ping,proto3" json:"ping,omitempty"`
}

func (m *ControlMessage) Reset()         { *m = ControlMessage{} }
func (m *ControlMessage) String() string { return "ControlMessage" }
func (m *ControlMessage) ProtoMessage()  {}

// ---- Leaf messages -------------------------------------------------------

type Heartbeat struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	UnixMs int64     `protobuf:"varint,1,opt,name=unix_ms,json=unixMs,proto3" json:"unix_ms,omitempty"`
	Info   *NodeInfo `protobuf:"bytes,2,opt,name=info,proto3" json:"info,omitempty"`
}

func (m *Heartbeat) Reset()         { *m = Heartbeat{} }
func (m *Heartbeat) String() string { return "Heartbeat" }
func (m *Heartbeat) ProtoMessage()  {}

type JobAck struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	JobId string `protobuf:"bytes,1,opt,name=job_id,json=jobId,proto3" json:"job_id,omitempty"`
}

func (m *JobAck) Reset()         { *m = JobAck{} }
func (m *JobAck) String() string { return "JobAck" }
func (m *JobAck) ProtoMessage()  {}

type JobResult struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	JobId      string `protobuf:"bytes,1,opt,name=job_id,json=jobId,proto3" json:"job_id,omitempty"`
	Ok         bool   `protobuf:"varint,2,opt,name=ok,proto3" json:"ok,omitempty"`
	Error      string `protobuf:"bytes,3,opt,name=error,proto3" json:"error,omitempty"`
	DetailJson []byte `protobuf:"bytes,4,opt,name=detail_json,json=detailJson,proto3" json:"detail_json,omitempty"`
}

func (m *JobResult) Reset()         { *m = JobResult{} }
func (m *JobResult) String() string { return "JobResult" }
func (m *JobResult) ProtoMessage()  {}

type Event struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	SiteId    string            `protobuf:"bytes,1,opt,name=site_id,json=siteId,proto3" json:"site_id,omitempty"`
	Container string            `protobuf:"bytes,2,opt,name=container,proto3" json:"container,omitempty"`
	Kind      string            `protobuf:"bytes,3,opt,name=kind,proto3" json:"kind,omitempty"`
	UnixMs    int64             `protobuf:"varint,4,opt,name=unix_ms,json=unixMs,proto3" json:"unix_ms,omitempty"`
	Attrs     map[string]string `protobuf:"bytes,5,rep,name=attrs,proto3" json:"attrs,omitempty" protobuf_key:"bytes,1,opt,name=key,proto3" protobuf_val:"bytes,2,opt,name=value,proto3"`
}

func (m *Event) Reset()         { *m = Event{} }
func (m *Event) String() string { return "Event" }
func (m *Event) ProtoMessage()  {}

type LogLine struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	UnixNs int64  `protobuf:"varint,1,opt,name=unix_ns,json=unixNs,proto3" json:"unix_ns,omitempty"`
	Stream string `protobuf:"bytes,2,opt,name=stream,proto3" json:"stream,omitempty"`
	Line   string `protobuf:"bytes,3,opt,name=line,proto3" json:"line,omitempty"`
}

func (m *LogLine) Reset()         { *m = LogLine{} }
func (m *LogLine) String() string { return "LogLine" }
func (m *LogLine) ProtoMessage()  {}

type LogBatch struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	SiteId    string     `protobuf:"bytes,1,opt,name=site_id,json=siteId,proto3" json:"site_id,omitempty"`
	Container string     `protobuf:"bytes,2,opt,name=container,proto3" json:"container,omitempty"`
	Lines     []*LogLine `protobuf:"bytes,3,rep,name=lines,proto3" json:"lines,omitempty"`
}

func (m *LogBatch) Reset()         { *m = LogBatch{} }
func (m *LogBatch) String() string { return "LogBatch" }
func (m *LogBatch) ProtoMessage()  {}

type StatsSample struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	UnixS    int64 `protobuf:"varint,1,opt,name=unix_s,json=unixS,proto3" json:"unix_s,omitempty"`
	CpuMilli int64 `protobuf:"varint,2,opt,name=cpu_milli,json=cpuMilli,proto3" json:"cpu_milli,omitempty"`
	MemBytes int64 `protobuf:"varint,3,opt,name=mem_bytes,json=memBytes,proto3" json:"mem_bytes,omitempty"`
	NetRx    int64 `protobuf:"varint,4,opt,name=net_rx,json=netRx,proto3" json:"net_rx,omitempty"`
	NetTx    int64 `protobuf:"varint,5,opt,name=net_tx,json=netTx,proto3" json:"net_tx,omitempty"`
	BlkR     int64 `protobuf:"varint,6,opt,name=blk_r,json=blkR,proto3" json:"blk_r,omitempty"`
	BlkW     int64 `protobuf:"varint,7,opt,name=blk_w,json=blkW,proto3" json:"blk_w,omitempty"`
}

func (m *StatsSample) Reset()         { *m = StatsSample{} }
func (m *StatsSample) String() string { return "StatsSample" }
func (m *StatsSample) ProtoMessage()  {}

type StatsBatch struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	SiteId    string         `protobuf:"bytes,1,opt,name=site_id,json=siteId,proto3" json:"site_id,omitempty"`
	Container string         `protobuf:"bytes,2,opt,name=container,proto3" json:"container,omitempty"`
	Samples   []*StatsSample `protobuf:"bytes,3,rep,name=samples,proto3" json:"samples,omitempty"`
}

func (m *StatsBatch) Reset()         { *m = StatsBatch{} }
func (m *StatsBatch) String() string { return "StatsBatch" }
func (m *StatsBatch) ProtoMessage()  {}

type Incident struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	SiteId       string         `protobuf:"bytes,1,opt,name=site_id,json=siteId,proto3" json:"site_id,omitempty"`
	Container    string         `protobuf:"bytes,2,opt,name=container,proto3" json:"container,omitempty"`
	Kind         string         `protobuf:"bytes,3,opt,name=kind,proto3" json:"kind,omitempty"`
	ExitCode     int32          `protobuf:"varint,4,opt,name=exit_code,json=exitCode,proto3" json:"exit_code,omitempty"`
	OomKilled    bool           `protobuf:"varint,5,opt,name=oom_killed,json=oomKilled,proto3" json:"oom_killed,omitempty"`
	RestartCount int32          `protobuf:"varint,6,opt,name=restart_count,json=restartCount,proto3" json:"restart_count,omitempty"`
	LastLogs     []*LogLine     `protobuf:"bytes,7,rep,name=last_logs,json=lastLogs,proto3" json:"last_logs,omitempty"`
	LastStats    []*StatsSample `protobuf:"bytes,8,rep,name=last_stats,json=lastStats,proto3" json:"last_stats,omitempty"`
	UnixMs       int64          `protobuf:"varint,9,opt,name=unix_ms,json=unixMs,proto3" json:"unix_ms,omitempty"`
}

func (m *Incident) Reset()         { *m = Incident{} }
func (m *Incident) String() string { return "Incident" }
func (m *Incident) ProtoMessage()  {}

type ObservedState struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	Sites []*ObservedState_SiteState `protobuf:"bytes,1,rep,name=sites,proto3" json:"sites,omitempty"`
}

func (m *ObservedState) Reset()         { *m = ObservedState{} }
func (m *ObservedState) String() string { return "ObservedState" }
func (m *ObservedState) ProtoMessage()  {}

type ObservedState_SiteState struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	SiteId       string `protobuf:"bytes,1,opt,name=site_id,json=siteId,proto3" json:"site_id,omitempty"`
	SpecRevision int64  `protobuf:"varint,2,opt,name=spec_revision,json=specRevision,proto3" json:"spec_revision,omitempty"`
	State        string `protobuf:"bytes,3,opt,name=state,proto3" json:"state,omitempty"`
	Detail       string `protobuf:"bytes,4,opt,name=detail,proto3" json:"detail,omitempty"`
}

func (m *ObservedState_SiteState) Reset()         { *m = ObservedState_SiteState{} }
func (m *ObservedState_SiteState) String() string { return "ObservedState_SiteState" }
func (m *ObservedState_SiteState) ProtoMessage()  {}

type Job struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	JobId         string `protobuf:"bytes,1,opt,name=job_id,json=jobId,proto3" json:"job_id,omitempty"`
	Type          string `protobuf:"bytes,2,opt,name=type,proto3" json:"type,omitempty"`
	SiteId        string `protobuf:"bytes,3,opt,name=site_id,json=siteId,proto3" json:"site_id,omitempty"`
	Revision      int64  `protobuf:"varint,4,opt,name=revision,proto3" json:"revision,omitempty"`
	PayloadJson   []byte `protobuf:"bytes,5,opt,name=payload_json,json=payloadJson,proto3" json:"payload_json,omitempty"`
	ExpiresUnixMs int64  `protobuf:"varint,6,opt,name=expires_unix_ms,json=expiresUnixMs,proto3" json:"expires_unix_ms,omitempty"`
	Signature     []byte `protobuf:"bytes,7,opt,name=signature,proto3" json:"signature,omitempty"`
}

func (m *Job) Reset()         { *m = Job{} }
func (m *Job) String() string { return "Job" }
func (m *Job) ProtoMessage()  {}

type Ping struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	UnixMs int64 `protobuf:"varint,1,opt,name=unix_ms,json=unixMs,proto3" json:"unix_ms,omitempty"`
}

func (m *Ping) Reset()         { *m = Ping{} }
func (m *Ping) String() string { return "Ping" }
func (m *Ping) ProtoMessage()  {}

var _ = proto.Marshal
