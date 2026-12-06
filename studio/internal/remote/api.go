package remote

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const (
	ProtocolVersion = 1

	HandshakePairPrefix    = "INFERYARD_PAIR 1"
	HandshakeControlPrefix = "INFERYARD_CONTROL 1"
	HandshakeTunnelPrefix  = "INFERYARD_TUNNEL 1 "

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
)

type PairingOption string

const (
	PairingApprove PairingOption = "approve_pair"
	PairingReject  PairingOption = "reject_pair"
)

type HostKeyOption string

const (
	HostKeyTrustOnce    HostKeyOption = "trust_once"
	HostKeyTrustAndSave HostKeyOption = "trust_and_save"
	HostKeyReject       HostKeyOption = "reject"
)

var (
	ErrNotImplemented      = errors.New("remote hub not implemented")
	ErrPeerOffline         = errors.New("remote node peer offline")
	ErrNodeOffline         = errors.New("remote node offline")
	ErrUnauthorized        = errors.New("remote node unauthorized")
	ErrHostKeyChanged      = errors.New("ssh host key changed")
	ErrCLIOutdated         = errors.New("remote node CLI outdated")
	ErrPlatformUnknown     = errors.New("remote node platform unknown")
	ErrPairingExpired      = errors.New("pairing session expired or unknown")
	ErrPairingRejected     = errors.New("pairing request rejected")
	ErrInvalidOption       = errors.New("invalid explicit decision option")
	ErrInvalidSSHCommand   = errors.New("invalid or unsafe ssh command")
	ErrInvalidNodeEndpoint = errors.New("invalid remote node endpoint")
	ErrInvalidWorkspace    = errors.New("invalid remote workspace")
	ErrHostKeyRejected     = errors.New("ssh host key rejected")
	ErrTunnelNotFound      = errors.New("tunnel not found")
	ErrTunnelPortExhaust   = errors.New("no available local tunnel ports")
)

type HubConfig struct {
	DataDir          string
	ListenAddr       string
	HTTPJoinAddr     string
	UDPJoinAddr      string
	TunnelPortMin    int
	TunnelPortMax    int
	CLIVersion       string
	DownloadSource   string
	DownloadProxy    string
	CandidateHosts   []string
	KnownHostsPath   string
	DisableAutoStart bool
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

type ParsedSSHCommand struct {
	User         string `json:"user"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	IdentityFile string `json:"identity_file,omitempty"`
	ProxyJump    string `json:"proxy_jump,omitempty"`
	RawTarget    string `json:"raw_target"`
}

type SSHConnectRequest struct {
	Command        string `json:"command"`
	DisplayName    string `json:"display_name,omitempty"`
	Password       string `json:"-"`
	CLIVersion     string `json:"cli_version,omitempty"`
	DownloadSource string `json:"download_source,omitempty"`
	DownloadProxy  string `json:"download_proxy,omitempty"`
}

type HostKeyRequest struct {
	RequestID         string          `json:"request_id"`
	Host              string          `json:"host"`
	Port              int             `json:"port"`
	KeyType           string          `json:"key_type"`
	FingerprintSHA256 string          `json:"fingerprint_sha256"`
	KnownHostsPath    string          `json:"known_hosts_path,omitempty"`
	RequestedAt       time.Time       `json:"requested_at"`
	Options           []HostKeyOption `json:"options"`
}

type HostKeyDecision struct {
	RequestID string        `json:"request_id"`
	Option    HostKeyOption `json:"option"`
}

type SSHSession struct {
	NodeID           string    `json:"node_id"`
	Host             string    `json:"host"`
	Port             int       `json:"port"`
	User             string    `json:"user"`
	RemoteTunnelPort int       `json:"remote_tunnel_port"`
	ConnectedAt      time.Time `json:"connected_at"`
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
	HubEventHostKeyRequested HubEventType = "ssh.hostkey_requested"
	HubEventHostKeyResolved  HubEventType = "ssh.hostkey_resolved"
	HubEventPeerConnected    HubEventType = "peer.connected"
	HubEventPeerDisconnected HubEventType = "peer.disconnected"
	HubEventPeerEvent        HubEventType = "peer.event"
	HubEventTunnelOpened     HubEventType = "tunnel.opened"
	HubEventTunnelClosed     HubEventType = "tunnel.closed"
)

type HubEvent struct {
	Type      HubEventType    `json:"type"`
	NodeID    string          `json:"node_id,omitempty"`
	EventName string          `json:"event_name,omitempty"`
	Peer      *NodePeerInfo   `json:"peer,omitempty"`
	Pairing   *PairingRequest `json:"pairing,omitempty"`
	HostKey   *HostKeyRequest `json:"host_key,omitempty"`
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

	ParseSSHCommand(raw string) (ParsedSSHCommand, error)
	ConnectSSH(ctx context.Context, req SSHConnectRequest) (SSHSession, error)
	PendingHostKeyRequests() []HostKeyRequest
	DecideHostKey(decision HostKeyDecision) error
	DisconnectSSH(nodeID string) error

	SubscribeEvents() (<-chan HubEvent, func())
}
