package remotenode

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"inferyard/studio/internal/remote"
)

const (
	defaultJoinTimeout        = 120 * time.Second
	defaultJoinConnectTimeout = 5 * time.Second
	defaultJoinVerifyTimeout  = 15 * time.Second
	maxVerifyFrames           = 8
)

// PairingError reports a structured node pairing failure with a stable reason code.
type PairingError struct {
	Reason  string
	Message string
	Err     error
}

func (e *PairingError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Reason
}

func (e *PairingError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// JoinOptions configures one-time SPKI-pinned pairing and Control v2 verification.
type JoinOptions struct {
	Code             string
	Hubs             []string
	CASha256         string
	StateDir         string
	NoAutostart      bool
	SourceHint       string
	Timeout          time.Duration
	ConnectTimeout   time.Duration
	VerifyTimeout    time.Duration
	DiscoverPort     int
	DiscoverTimeout  time.Duration
	DiscoverTargets  []string
	CLIVersion       string
	InferyarddBin    string
	AutostartManager *AutostartManager
	SavePairingOpts  []SavePairingOption
}

// JoinResult is returned by Join after credentials are saved and verified.
type JoinResult struct {
	NodeID    string          `json:"node_id"`
	StateDir  string          `json:"state_dir"`
	HubAddrs  []string        `json:"hub_addrs"`
	Autostart AutostartResult `json:"autostart"`
}

type pairHelloPayload struct {
	Code            string         `json:"code"`
	Hostname        string         `json:"hostname"`
	OS              string         `json:"os"`
	Arch            string         `json:"arch"`
	Platform        string         `json:"platform"`
	CLIVersion      string         `json:"cli_version"`
	HardwareSummary string         `json:"hardware_summary"`
	DeviceSnapshot  map[string]any `json:"device_snapshot"`
	AutostartMode   string         `json:"autostart_mode"`
	SourceHint      string         `json:"source_hint"`
}

// Join pairs this machine with an InferYard Studio Hub over SPKI-pinned TLS 1.3,
// persists credentials, verifies Control v2 mTLS connectivity (rolling back on
// failure), and optionally installs per-user autostart.
func Join(ctx context.Context, opts JoinOptions) (JoinResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	code, err := NormalizePairCode(opts.Code)
	if err != nil {
		return JoinResult{}, &PairingError{Reason: "invalid_pair_code", Message: err.Error(), Err: err}
	}
	stateDir, err := ResolveStateDir(opts.StateDir)
	if err != nil {
		return JoinResult{}, &PairingError{Reason: "invalid_state_dir", Message: err.Error(), Err: err}
	}
	candidates, pinnedCA, sourceHint, err := resolveJoinCandidates(ctx, code, opts)
	if err != nil {
		return JoinResult{}, err
	}
	cliVer := effectiveJoinCLIVersion(opts.CLIVersion)
	hello := buildPairHello(code, cliVer, !opts.NoAutostart, sourceHint)
	resp, pairedHub, err := pairFirstHub(ctx, candidates, hello, pinnedCA, opts)
	if err != nil {
		return JoinResult{}, err
	}
	if err := checkPairingDecision(resp); err != nil {
		return JoinResult{}, err
	}
	cfg, err := savePairedCredentials(stateDir, resp, pinnedCA, hello.AutostartMode, opts.SavePairingOpts)
	if err != nil {
		return JoinResult{}, err
	}
	verifyTargets := dedupeStrings(append(append([]string{pairedHub}, candidates...), cfg.HubAddrs...))
	if err := verifyAnyPairedHub(ctx, stateDir, verifyTargets, cliVer, opts.VerifyTimeout); err != nil {
		_ = RemoveCredentials(stateDir)
		return JoinResult{}, err
	}
	result := JoinResult{
		NodeID:    cfg.NodeID,
		StateDir:  stateDir,
		HubAddrs:  cfg.HubAddrs,
		Autostart: AutostartResult{Mode: "none"},
	}
	if !opts.NoAutostart {
		autoRes, err := installJoinAutostart(ctx, stateDir, opts)
		if err != nil {
			return JoinResult{}, err
		}
		result.Autostart = autoRes
	}
	return result, nil
}

func resolveJoinCandidates(
	ctx context.Context, code string, opts JoinOptions,
) ([]string, string, string, error) {
	if len(opts.Hubs) == 0 {
		discovered, err := DiscoverHubLAN(ctx, code, DiscoverOptions{
			Port:    opts.DiscoverPort,
			Timeout: opts.DiscoverTimeout,
			Targets: opts.DiscoverTargets,
		})
		if err != nil {
			return nil, "", "", &PairingError{
				Reason:  "hub_discovery_timeout",
				Message: "no active InferYard Studio pairing session found on LAN",
				Err:     err,
			}
		}
		candidates, err := NormalizeHubAddrsInput(discovered.HubAddrs)
		if err != nil {
			return nil, "", "", &PairingError{Reason: "pairing_response_invalid", Message: err.Error(), Err: err}
		}
		pinnedCA := discovered.CASha256
		if explicit := strings.TrimSpace(opts.CASha256); explicit != "" {
			normalized, fpErr := NormalizeFingerprint(explicit)
			if fpErr != nil {
				return nil, "", "", &PairingError{Reason: "invalid_ca_sha256", Message: fpErr.Error(), Err: fpErr}
			}
			pinnedCA = normalized
		}
		hint := opts.SourceHint
		if hint == "" {
			hint = "LAN"
		}
		return candidates, pinnedCA, hint, nil
	}
	return resolveExplicitJoinHubs(ctx, code, opts)
}

func resolveExplicitJoinHubs(
	ctx context.Context, code string, opts JoinOptions,
) ([]string, string, string, error) {
	candidates, err := NormalizeHubAddrsInput(opts.Hubs)
	if err != nil {
		return nil, "", "", &PairingError{Reason: "invalid_hub", Message: err.Error(), Err: err}
	}
	pinnedCA := strings.TrimSpace(opts.CASha256)
	if pinnedCA == "" {
		negotiated, err := FetchPairInfo(ctx, candidates, code, defaultPairInfoTimeout)
		if err != nil {
			return nil, "", "", &PairingError{
				Reason:  "pairing_connection_failed",
				Message: "unable to negotiate pairing session with hub",
				Err:     err,
			}
		}
		candidates, err = NormalizeHubAddrsInput(negotiated.HubAddrs)
		if err != nil {
			return nil, "", "", &PairingError{Reason: "pairing_response_invalid", Message: err.Error(), Err: err}
		}
		pinnedCA = negotiated.CASha256
	} else {
		normalized, fpErr := NormalizeFingerprint(pinnedCA)
		if fpErr != nil {
			return nil, "", "", &PairingError{Reason: "invalid_ca_sha256", Message: fpErr.Error(), Err: fpErr}
		}
		pinnedCA = normalized
	}
	return candidates, pinnedCA, opts.SourceHint, nil
}

func effectiveJoinCLIVersion(raw string) string {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return trimmed
	}
	return defaultCLIVersion
}

func nativeHardwareSummaryJSON() string {
	raw, _ := json.Marshal(map[string]any{"logical_cpus": runtime.NumCPU()})
	return string(raw)
}

func buildPairHello(code, cliVersion string, autostart bool, sourceHint string) pairHelloPayload {
	hostname, _ := os.Hostname()
	autostartMode := "none"
	if autostart {
		autostartMode = runtime.GOOS
	}
	return pairHelloPayload{
		Code:            code,
		Hostname:        hostname,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		Platform:        runtime.GOOS + "/" + runtime.GOARCH,
		CLIVersion:      cliVersion,
		HardwareSummary: nativeHardwareSummaryJSON(),
		DeviceSnapshot: map[string]any{
			"logical_cpus": runtime.NumCPU(),
			"os":           runtime.GOOS,
			"arch":         runtime.GOARCH,
		},
		AutostartMode: autostartMode,
		SourceHint:    sourceHint,
	}
}

func pairFirstHub(
	ctx context.Context, candidates []string, hello pairHelloPayload, pinnedCA string, opts JoinOptions,
) (PairingResponse, string, error) {
	timeout := durationOr(opts.Timeout, defaultJoinTimeout)
	connectTimeout := durationOr(opts.ConnectTimeout, defaultJoinConnectTimeout)
	errs := make([]map[string]string, 0, len(candidates))
	for _, hubAddr := range candidates {
		if ctx.Err() != nil {
			return PairingResponse{}, "", &PairingError{
				Reason:  "pairing_connection_failed",
				Message: ctx.Err().Error(),
				Err:     ctx.Err(),
			}
		}
		resp, err := pairAtHub(ctx, hubAddr, hello, pinnedCA, timeout, connectTimeout)
		if err == nil {
			return resp, hubAddr, nil
		}
		reason := "pairing_connection_failed"
		var pe *PairingError
		if errors.As(err, &pe) && pe.Reason != "" {
			reason = pe.Reason
		}
		errs = append(errs, map[string]string{"hub": hubAddr, "reason": reason})
	}
	encoded, _ := json.Marshal(errs)
	return PairingResponse{}, "", &PairingError{
		Reason:  "pairing_connection_failed",
		Message: string(encoded),
	}
}

func pairAtHub(
	ctx context.Context,
	hubAddr string,
	hello pairHelloPayload,
	pinnedCA string,
	timeout, connectTimeout time.Duration,
) (PairingResponse, error) {
	host, _, err := ParseHubAddr(hubAddr)
	if err != nil {
		return PairingResponse{}, &PairingError{Reason: "pairing_connection_failed", Message: err.Error(), Err: err}
	}
	tlsCfg, err := BuildPairingTLSConfig(host, pinnedCA)
	if err != nil {
		return PairingResponse{}, &PairingError{Reason: "pairing_connection_failed", Message: err.Error(), Err: err}
	}
	dialTimeout := min(timeout, connectTimeout)
	dialCtx, cancelDial := context.WithTimeout(ctx, dialTimeout)
	defer cancelDial()
	dialer := &tls.Dialer{NetDialer: &net.Dialer{Timeout: dialTimeout}, Config: tlsCfg}
	rawConn, err := dialer.DialContext(dialCtx, "tcp", hubAddr)
	if err != nil {
		return PairingResponse{}, &PairingError{Reason: "pairing_connection_failed", Message: err.Error(), Err: err}
	}
	tlsConn := rawConn.(*tls.Conn)
	stopWatch := watchContextCloseConn(ctx, tlsConn)
	defer stopWatch()
	defer func() { _ = tlsConn.Close() }()

	if err := writePairHello(tlsConn, hello, dialTimeout); err != nil {
		return PairingResponse{}, &PairingError{Reason: "pairing_connection_failed", Message: err.Error(), Err: err}
	}
	return readPairingResponse(tlsConn, timeout)
}

func checkPairingDecision(resp PairingResponse) error {
	if resp.Decision == string(remote.PairingReject) || !resp.OK {
		msg := strings.TrimSpace(resp.Message)
		if msg == "" {
			msg = strings.TrimSpace(resp.Error)
		}
		if msg == "" {
			msg = "pairing rejected"
		}
		return &PairingError{Reason: "pair_rejected", Message: msg}
	}
	if resp.Decision != string(remote.PairingApprove) {
		return &PairingError{Reason: "pairing_response_invalid"}
	}
	return nil
}

func savePairedCredentials(
	stateDir string, resp PairingResponse, pinnedCA, autostartMode string, opts []SavePairingOption,
) (AgentConfig, error) {
	cfg, err := SavePairing(stateDir, resp, pinnedCA, autostartMode, opts...)
	if err == nil {
		return cfg, nil
	}
	reason := "pairing_save_failed"
	if errors.Is(err, os.ErrExist) {
		reason = "credentials_exist"
	}
	return AgentConfig{}, &PairingError{Reason: reason, Message: err.Error(), Err: err}
}

func verifyAnyPairedHub(
	ctx context.Context, stateDir string, targets []string, cliVersion string, timeout time.Duration,
) error {
	creds, err := LoadCredentials(stateDir)
	if err != nil {
		return &PairingError{Reason: "paired_hub_verification_failed", Message: err.Error(), Err: err}
	}
	verifyTimeout := durationOr(timeout, defaultJoinVerifyTimeout)
	var lastErr error
	for _, target := range targets {
		if err := verifyPairedHubControlV2(ctx, creds, target, cliVersion, verifyTimeout); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	msg := "paired hub verification failed"
	if lastErr != nil {
		msg = lastErr.Error()
	}
	return &PairingError{Reason: "paired_hub_verification_failed", Message: msg, Err: lastErr}
}

func verifyPairedHubControlV2(
	ctx context.Context, creds *Credentials, target, cliVersion string, timeout time.Duration,
) error {
	tCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := remote.DialControlV2(tCtx, target, creds.TLSConfig)
	if err != nil {
		return err
	}
	stopWatch := watchContextCloseConn(tCtx, conn)
	defer stopWatch()
	defer func() { _ = conn.Close() }()

	deadline, _ := tCtx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	if err := sendVerifyHelloAndPing(conn, creds.Config.NodeID, cliVersion); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(conn, 16*1024)
	for range maxVerifyFrames {
		frame, err := remote.ReadControlV2Frame(reader)
		if err != nil {
			return err
		}
		if frame.Type == remote.ControlV2FramePong {
			return nil
		}
	}
	return errors.New("missing control v2 pong")
}

func sendVerifyHelloAndPing(w io.Writer, nodeID, cliVersion string) error {
	hostname, _ := os.Hostname()
	hello := remote.ControlV2Hello{
		NodePeerInfo: remote.NodePeerInfo{
			NodeID:             nodeID,
			Hostname:           hostname,
			OS:                 runtime.GOOS,
			Arch:               runtime.GOARCH,
			Platform:           runtime.GOOS + "/" + runtime.GOARCH,
			CLIVersion:         cliVersion,
			HardwareSummary:    nativeHardwareSummaryJSON(),
			Transport:          "mtls",
			AutostartInstalled: false,
		},
		ProtocolVersion: remote.ProtocolVersionV2,
		VerifyOnly:      true,
	}
	data, err := json.Marshal(hello)
	if err != nil {
		return err
	}
	if err := remote.WriteControlV2Frame(w, remote.ControlV2Frame{
		Type: remote.ControlV2FrameHello,
		Data: data,
	}); err != nil {
		return err
	}
	return remote.WriteControlV2Frame(w, remote.ControlV2Frame{Type: remote.ControlV2FramePing})
}

func installJoinAutostart(ctx context.Context, stateDir string, opts JoinOptions) (AutostartResult, error) {
	binPath := strings.TrimSpace(opts.InferyarddBin)
	if binPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return AutostartResult{}, &PairingError{Reason: "autostart_install_failed", Message: err.Error(), Err: err}
		}
		binPath = filepath.Clean(exe)
	}
	mgr := opts.AutostartManager
	if mgr == nil {
		mgr = NewAutostartManager(stateDir)
	}
	cmd := []string{binPath, "node", "connect", "--state-dir", stateDir}
	res, err := mgr.Install(ctx, AutostartInstallOptions{Activate: true, Command: cmd})
	if err != nil {
		return AutostartResult{}, &PairingError{Reason: "autostart_install_failed", Message: err.Error(), Err: err}
	}
	if err := WriteAutostartMarker(stateDir, res); err != nil {
		return AutostartResult{}, &PairingError{Reason: "autostart_install_failed", Message: err.Error(), Err: err}
	}
	return res, nil
}
