package remote

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const (
	ProtocolVersion   = 1
	ProtocolVersionV2 = 2

	HandshakePairPrefix      = "INFERYARD_PAIR 1"
	HandshakeControlPrefix   = "INFERYARD_CONTROL 1"
	HandshakeControlV2Prefix = "INFERYARD_CONTROL 2"
	HandshakeTunnelPrefix    = "INFERYARD_TUNNEL 1 "

	DiscoveryMagic         = "INFERYARD_DISCOVER_V1"
	DiscoveryMulticastAddr = "239.255.48.86"

	DefaultHubPort      = 48860
	DefaultTunnelMin    = 18001
	DefaultTunnelMax    = 18099
	DefaultPairTTL      = 5 * time.Minute
	MaxControlLineBytes = 16 * 1024 * 1024
)

const (
	MethodNodePing           = "node.ping"
	MethodNodeDeviceCheck    = "node.device_check"
	MethodNodeAssetsScan     = "node.assets_scan"
	MethodNodeModelRootsGet  = "node.model_roots_get"
	MethodNodeModelRootsSet  = "node.model_roots_set"
	MethodNodeWorkspaceSet   = "node.workspace_set"
	MethodNodeDownloadStart  = "node.download_start"
	MethodNodeDownloadList   = "node.download_list"
	MethodNodeDownloadCancel = "node.download_cancel"
	MethodNodeAssetDelete    = "node.asset_delete"
	MethodNodeCLIUpgrade     = "node.cli_upgrade"
	MethodNodeMigrateRuntime = "node.migrate_runtime"

	MethodServiceList  = "service.list"
	MethodServiceStart = "service.start"
	MethodServiceStop  = "service.stop"
	MethodServiceLogs  = "service.logs"

	MethodJobList        = "job.list"
	MethodJobStart       = "job.start"
	MethodJobCancel      = "job.cancel"
	MethodJobProgress    = "job.progress"
	MethodJobSpeedResult = "job.speed_result"

	MethodReportList   = "report.list"
	MethodReportExport = "report.export"

	MethodWorkspaceClean = "workspace.clean"
)

const (
	EventHello           = "hello"
	EventPing            = "ping"
	EventPong            = "pong"
	EventOpenTunnel      = "open_tunnel"
	EventServiceUpdated  = "service.updated"
	EventServiceExited   = "service.exited"
	EventJobUpdated      = "job.updated"
	EventJobProgress     = "job.progress"
	EventDeviceUpdated   = "device.updated"
	EventDownloadUpdated = "download.updated"
	EventPeerSuperseded  = "peer.superseded"
)

type PairingOption string

const (
	PairingApprove PairingOption = "approve_pair"
	PairingReject  PairingOption = "reject_pair"
)

var (
	ErrPeerOffline         = errors.New("remote node peer offline")
	ErrNodeOffline         = errors.New("remote node offline")
	ErrUnauthorized        = errors.New("remote node unauthorized")
	ErrCLIOutdated         = errors.New("remote node CLI outdated")
	ErrPlatformUnknown     = errors.New("remote node platform unknown")
	ErrPairingExpired      = errors.New("pairing session expired or unknown")
	ErrPairingRejected     = errors.New("pairing request rejected")
	ErrInvalidOption       = errors.New("invalid explicit decision option")
	ErrInvalidNodeEndpoint   = errors.New("invalid remote node endpoint")
	ErrInvalidWorkspace      = errors.New("invalid remote workspace")
	ErrTunnelNotFound        = errors.New("tunnel not found")
	ErrTunnelPortExhaust     = errors.New("no available local tunnel ports")
	ErrMigrationNotFound     = errors.New("migration not found")
	ErrMigrationDuplicate    = errors.New("migration ID already exists")
	ErrMigrationPeerMismatch = errors.New("active peer changed before migration commit")
	ErrMigrationNotActive    = errors.New("migration is no longer active")
	ErrRPCNotFound           = errors.New("RPC request not found")
	ErrDuplicateRequestID    = errors.New("duplicate RPC request ID")
)

type HubConfig struct {
	DataDir        string
	ListenAddr     string
	HTTPJoinAddr   string
	UDPJoinAddr    string
	TunnelPortMin  int
	TunnelPortMax  int
	CLIVersion     string
	DownloadSource string
	DownloadProxy  string
	CandidateHosts []string
}

type PairingSessionOptions struct {
	TTL            time.Duration
	CLIVersion     string
	DownloadSource string
	DownloadProxy  string
}

type PairingCandidate struct {
	Host           string `json:"host"`
	Network        string `json:"network,omitempty"`
	CLICommand     string `json:"cli_command"`
	UnixCommand    string `json:"unix_command"`
	WindowsCommand string `json:"windows_command"`
}

type PairingSession struct {
	Code           string             `json:"code"`
	FormattedCode  string             `json:"formatted_code"`
	CASha256       string             `json:"ca_sha256"`
	CandidateAddrs []string           `json:"candidate_addrs"`
	CLICommand     string             `json:"cli_command"`
	Candidates     []PairingCandidate `json:"candidates,omitempty"`
	UnixCommand    string             `json:"unix_command"`
	WindowsCommand string             `json:"windows_command"`
	JoinScriptUnix string             `json:"join_script_unix"`
	JoinScriptWin  string             `json:"join_script_win"`
	CreatedAt      time.Time          `json:"created_at"`
	ExpiresAt      time.Time          `json:"expires_at"`
}

type PairingRequest struct {
	RequestID       string          `json:"request_id"`
	Code            string          `json:"code"`
	FormattedCode   string          `json:"formatted_code"`
	Hostname        string          `json:"hostname"`
	OS              string          `json:"os"`
	Arch            string          `json:"arch"`
	Platform        string          `json:"platform"`
	CLIVersion      string          `json:"cli_version"`
	HardwareSummary string          `json:"hardware_summary"`
	SourceIP        string          `json:"source_ip"`
	SourceHint      string          `json:"source_hint,omitempty"`
	AutostartMode   string          `json:"autostart_mode,omitempty"`
	DeviceSnapshot  json.RawMessage `json:"device_snapshot,omitempty"`
	RequestedAt     time.Time       `json:"requested_at"`
	Options         []PairingOption `json:"options"`
}

type PairingDecision struct {
	RequestID   string        `json:"request_id"`
	Option      PairingOption `json:"option"`
	DisplayName string        `json:"display_name,omitempty"`
}

type PairedNodeCredentials struct {
	NodeID          string          `json:"node_id"`
	DisplayName     string          `json:"display_name"`
	Hostname        string          `json:"hostname"`
	OS              string          `json:"os"`
	Arch            string          `json:"arch"`
	Platform        string          `json:"platform"`
	CLIVersion      string          `json:"cli_version"`
	HardwareSummary string          `json:"hardware_summary"`
	CertSerial      string          `json:"cert_serial"`
	CertFingerprint string          `json:"cert_fingerprint"`
	PairedAt        time.Time       `json:"paired_at"`
	DeviceSnapshot  json.RawMessage `json:"device_snapshot,omitempty"`
}

type NodePeerInfo struct {
	NodeID             string          `json:"node_id"`
	Hostname           string          `json:"hostname"`
	OS                 string          `json:"os"`
	Arch               string          `json:"arch"`
	Platform           string          `json:"platform"`
	CLIVersion         string          `json:"cli_version"`
	HardwareSummary    string          `json:"hardware_summary"`
	RemoteAddr         string          `json:"remote_addr"`
	Transport          string          `json:"transport"`
	AutostartInstalled bool            `json:"autostart_installed"`
	ConnectedAt        time.Time       `json:"connected_at"`
	LastHeartbeatAt    time.Time       `json:"last_heartbeat_at"`
	DeviceSnapshot     json.RawMessage `json:"device_snapshot,omitempty"`
}

type OpenTunnelRequest struct {
	NodeID     string `json:"node_id"`
	NodeName   string `json:"node_name,omitempty"`
	ServiceID  string `json:"service_id"`
	ModelName  string `json:"model_name,omitempty"`
	EngineName string `json:"engine_name,omitempty"`
	RemotePort int    `json:"remote_port"`
	LocalPort  int    `json:"local_port,omitempty"`
}

type TunnelInfo struct {
	TunnelID    string    `json:"tunnel_id"`
	NodeID      string    `json:"node_id"`
	NodeName    string    `json:"node_name,omitempty"`
	ServiceID   string    `json:"service_id"`
	ModelName   string    `json:"model_name,omitempty"`
	EngineName  string    `json:"engine_name,omitempty"`
	LocalPort   int       `json:"local_port"`
	LocalURL    string    `json:"local_url"`
	RemotePort  int       `json:"remote_port"`
	ActiveConns int64     `json:"active_conns"`
	CreatedAt   time.Time `json:"created_at"`
}

type RPCError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Code + ": " + e.Message
	}
	return e.Code
}

type HubEventType string

const (
	HubEventPairingRequested HubEventType = "pairing.requested"
	HubEventPairingResolved  HubEventType = "pairing.resolved"
	HubEventPeerConnected    HubEventType = "peer.connected"
	HubEventPeerDisconnected HubEventType = "peer.disconnected"
	HubEventPeerEvent        HubEventType = "peer.event"
	HubEventTunnelOpened     HubEventType = "tunnel.opened"
	HubEventTunnelClosed     HubEventType = "tunnel.closed"
	HubEventResyncRequired   HubEventType = "events.resync_required"
)

type HubEvent struct {
	Type      HubEventType    `json:"type"`
	NodeID    string          `json:"node_id,omitempty"`
	EventName string          `json:"event_name,omitempty"`
	Peer      *NodePeerInfo   `json:"peer,omitempty"`
	Pairing   *PairingRequest `json:"pairing,omitempty"`
	Tunnel    *TunnelInfo     `json:"tunnel,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Timestamp time.Time       `json:"timestamp"`
}

type NodePeer interface {
	NodeID() string
	Info() NodePeerInfo
	Connected() bool
	Call(ctx context.Context, method string, params any, result any) error
	Close() error
}

type Hub interface {
	Start(ctx context.Context) error
	Close() error
	Addr() string
	HTTPJoinAddr() string
	CASha256() string

	StartPairingSession(ctx context.Context, opts PairingSessionOptions) (PairingSession, error)
	ActivePairingSession() (PairingSession, bool)
	CancelPairingSession(code string) error
	PendingPairingRequests() []PairingRequest
	DecidePairing(decision PairingDecision) (PairedNodeCredentials, error)

	Peers() []NodePeer
	Peer(nodeID string) (NodePeer, bool)
	RevokeNode(nodeID string) error

	OpenTunnel(ctx context.Context, req OpenTunnelRequest) (TunnelInfo, error)
	CloseTunnel(tunnelID string) error
	Tunnels() []TunnelInfo

	SubscribeEvents() (<-chan HubEvent, func())
}

type RPCTerminalState string

const (
	RPCStateRunning   RPCTerminalState = "running"
	RPCStateCompleted RPCTerminalState = "completed"
	RPCStateFailed    RPCTerminalState = "failed"
	RPCStateCancelled RPCTerminalState = "cancelled"
)

type MigrationState string

const (
	MigrationStatePending   MigrationState = "pending"
	MigrationStateCommitted MigrationState = "committed"
	MigrationStateAborted   MigrationState = "aborted"
	MigrationStateTimedOut  MigrationState = "timed_out"
	MigrationStateRejected  MigrationState = "rejected"
	MigrationStateFailed    MigrationState = "failed"
)

type AdoptedServiceInfo struct {
	ServiceID  string `json:"service_id"`
	PID        int64  `json:"pid"`
	StartTicks int64  `json:"start_ticks,omitempty"`
	Port       int    `json:"port,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
}

type MigrationResult struct {
	MigrationID     string               `json:"migration_id"`
	NodeID          string               `json:"node_id"`
	State           MigrationState       `json:"state"`
	AdoptedServices []AdoptedServiceInfo `json:"adopted_services,omitempty"`
	Reason          string               `json:"reason,omitempty"`
	UpdatedAt       time.Time            `json:"updated_at"`
}

type CandidateInfo struct {
	MigrationID     string               `json:"migration_id"`
	NodeID          string               `json:"node_id"`
	Peer            NodePeerInfo         `json:"peer"`
	AdoptedServices []AdoptedServiceInfo `json:"adopted_services,omitempty"`
	Connected       bool                 `json:"connected"`
	Probed          bool                 `json:"probed"`
	CreatedAt       time.Time            `json:"created_at"`
}

type ControlV2Stats struct {
	ReceivedProgress  uint64 `json:"received_progress"`
	DeliveredProgress uint64 `json:"delivered_progress"`
	CoalescedProgress uint64 `json:"coalesced_progress"`
	DroppedProgress   uint64 `json:"dropped_progress"`
	HighTxSent        uint64 `json:"high_tx_sent"`
	LowTxCoalesced    uint64 `json:"low_tx_coalesced"`
}

type ControlV2FrameType string

const (
	ControlV2FrameHello        ControlV2FrameType = "hello"
	ControlV2FrameRPCReq       ControlV2FrameType = "rpc_req"
	ControlV2FrameRPCResp      ControlV2FrameType = "rpc_resp"
	ControlV2FrameRPCCancel    ControlV2FrameType = "rpc_cancel"
	ControlV2FrameEvent        ControlV2FrameType = "event"
	ControlV2FrameOpenTunnel   ControlV2FrameType = "open_tunnel"
	ControlV2FramePing         ControlV2FrameType = "ping"
	ControlV2FramePong         ControlV2FrameType = "pong"
	ControlV2FrameMigrationAck ControlV2FrameType = "migration_ack"
)

// ControlV2Frame is the structured envelope carried inside each 4-byte
// big-endian length-prefixed binary frame on an INFERYARD_CONTROL 2 stream.
type ControlV2Frame struct {
	Type          ControlV2FrameType `json:"type"`
	RequestID     string             `json:"request_id,omitempty"`
	Method        string             `json:"method,omitempty"`
	Params        json.RawMessage    `json:"params,omitempty"`
	Result        json.RawMessage    `json:"result,omitempty"`
	Error         *RPCError          `json:"error,omitempty"`
	TerminalState RPCTerminalState   `json:"terminal_state,omitempty"`
	Event         string             `json:"event,omitempty"`
	Data          json.RawMessage    `json:"data,omitempty"`
	CoalesceKey   string             `json:"coalesce_key,omitempty"`
	Priority      string             `json:"priority,omitempty"`
	Seq           uint64             `json:"seq,omitempty"`
	StreamID      string             `json:"stream_id,omitempty"`
	TargetPort    int                `json:"target_port,omitempty"`
	ServiceID     string             `json:"service_id,omitempty"`
	MigrationID   string             `json:"migration_id,omitempty"`
	State         MigrationState     `json:"state,omitempty"`
	OK            bool               `json:"ok,omitempty"`
	Reason        string             `json:"reason,omitempty"`
}

// ControlV2Hello is the payload carried in Data of a ControlV2FrameHello frame.
type ControlV2Hello struct {
	NodePeerInfo
	ProtocolVersion    int                  `json:"protocol_version,omitempty"`
	VerifyOnly         bool                 `json:"verify_only,omitempty"`
	MigrationID        string               `json:"migration_id,omitempty"`
	AdoptedServices    []AdoptedServiceInfo `json:"adopted_services,omitempty"`
	CandidateTimeoutMs int64                `json:"candidate_timeout_ms,omitempty"`
}

// ControlV2MigrationAck is the typed view of a ControlV2FrameMigrationAck frame.
type ControlV2MigrationAck struct {
	MigrationID string         `json:"migration_id"`
	State       MigrationState `json:"state"`
	OK          bool           `json:"ok"`
	Reason      string         `json:"reason,omitempty"`
}

func (a ControlV2MigrationAck) Frame() ControlV2Frame {
	return ControlV2Frame{
		Type:        ControlV2FrameMigrationAck,
		MigrationID: a.MigrationID,
		State:       a.State,
		OK:          a.OK,
		Reason:      a.Reason,
	}
}

func (f ControlV2Frame) MigrationAck() ControlV2MigrationAck {
	return ControlV2MigrationAck{
		MigrationID: f.MigrationID,
		State:       f.State,
		OK:          f.OK,
		Reason:      f.Reason,
	}
}

type ControlV2Peer interface {
	NodePeer
	ProtocolVersion() int
	CallWithID(ctx context.Context, requestID, method string, params any, result any) error
	Cancel(ctx context.Context, requestID string) (RPCTerminalState, error)
	RequestState(requestID string) (RPCTerminalState, bool)
	Ping(ctx context.Context) (time.Duration, error)
	Stats() ControlV2Stats
}

type MigrationHub interface {
	CandidateReady(ctx context.Context, migrationID string) (CandidateInfo, error)
	CommitMigration(migrationID string) error
	AbortMigration(migrationID string) error
	MigrationStatus(migrationID string) (MigrationResult, bool)
	RollbackNodeProtocol(nodeID string) error
}
