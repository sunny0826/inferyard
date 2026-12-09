package core

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNodeCLIOutdatedComparesSemver(t *testing.T) {
	for _, tc := range []struct {
		node, hub string
		want      bool
	}{
		{"0.0.26", "0.0.27", true}, {"0.0.27", "0.0.27", false}, {"0.0.28", "0.0.27", false},
		{"0.0.9", "0.0.10", true}, {"0.0.26", "dev", false}, {"", "0.0.27", false},
	} {
		if got := NodeCLIOutdated(tc.node, tc.hub); got != tc.want {
			t.Errorf("NodeCLIOutdated(%q, %q) = %v, want %v", tc.node, tc.hub, got, tc.want)
		}
	}
}

func withHubVersion(t *testing.T, ver string) {
	t.Helper()
	prev := Version
	Version = ver
	t.Cleanup(func() { Version = prev })
}

func fastNodeUpgradeTimers(t *testing.T) {
	t.Helper()
	reconnect, poll := nodeUpgradeReconnectTimeout, nodeUpgradePollInterval
	nodeUpgradeReconnectTimeout, nodeUpgradePollInterval = 300*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { nodeUpgradeReconnectTimeout, nodeUpgradePollInterval = reconnect, poll })
}

func replacePeer(hub *mockRemoteHub, old *mockNodePeer, mutate func(*mockNodePeer)) *mockNodePeer {
	next := newMockNodePeer(old.info.NodeID, old.info.Platform)
	next.info.CLIVersion = old.info.CLIVersion
	mutate(next)
	hub.mu.Lock()
	hub.peers[old.info.NodeID] = next
	hub.mu.Unlock()
	info := next.info
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: info.NodeID, Peer: &info}
	return next
}

func reconnectOnUpgrade(hub *mockRemoteHub, peer *mockNodePeer, helloVersion string) {
	peer.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodNodeCLIUpgrade {
			go func() {
				time.Sleep(20 * time.Millisecond)
				upgraded := peer.info
				upgraded.CLIVersion = helloVersion
				hub.events <- remote.HubEvent{Type: remote.HubEventPeerDisconnected, NodeID: peer.info.NodeID}
				hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: peer.info.NodeID, Peer: &upgraded}
			}()
		}
		return nil
	}
}

func TestUpgradeNodeSendsHubVersionAndWaitsForReconnect(t *testing.T) {
	withHubVersion(t, "1.2.4")
	fastNodeUpgradeTimers(t)
	svc, hub, peer, _ := newTestNodeEnv(t, "gpu", "linux/amd64", nil)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Online && s.Record.CLIVersion == "1.2.3" })
	svc.mu.Lock()
	svc.settings.DownloadProxy = ptr("http://proxy.test:7890")
	svc.mu.Unlock()
	setNodeResponse(peer, remote.MethodNodePing, map[string]any{"ok": true, "cli_version": "1.2.3"})
	peer.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodNodeCLIUpgrade {
			go func() {
				next := replacePeer(hub, peer, func(p *mockNodePeer) {
					p.info.Hostname = "gpu-reconnected"
					p.errors[remote.MethodNodePing] = context.DeadlineExceeded
				})
				waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Record.Hostname == "gpu-reconnected" })
				setNodeRPCError(next, remote.MethodNodePing, nil)
				setNodeResponse(next, remote.MethodNodePing, map[string]any{"ok": true, "cli_version": "v1.2.4"})
			}()
		}
		return nil
	}
	if record, e := svc.UpgradeNode(t.Context(), "gpu"); e != nil || record.CLIVersion != "1.2.4" {
		t.Fatalf("UpgradeNode must return ping-confirmed version: %+v, %v", record, e)
	}
	if snap, _ := svc.Node("gpu"); snap.Record.CLIVersion != "1.2.4" {
		t.Fatalf("node record version = %q", snap.Record.CLIVersion)
	}
	if params := nodeRPCParams[map[string]string](t, peer, remote.MethodNodeCLIUpgrade); params["version"] != "1.2.4" || params["proxy_origin"] != "http://proxy.test:7890" {
		t.Fatalf("upgrade params = %+v", params)
	}
}

func TestUpgradeNodeIgnoresVersionsConfirmedByAReplacedConnection(t *testing.T) {
	withHubVersion(t, "1.2.4")
	fastNodeUpgradeTimers(t)
	svc, hub, peer, _ := newTestNodeEnv(t, "gpu", "linux/amd64", nil)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Online })
	setNodeResponse(peer, remote.MethodNodeCLIUpgrade, map[string]string{"state": "restarting"})
	setNodeResponse(peer, remote.MethodNodePing, map[string]any{"ok": true, "cli_version": "1.2.3"})
	pinged := false
	peer.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodNodePing && !pinged {
			pinged = true
			go replacePeer(hub, peer, func(p *mockNodePeer) {
				p.info.CLIVersion = "1.2.4"
				p.errors[remote.MethodNodePing] = context.DeadlineExceeded
			})
		}
		return nil
	}
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "node_upgrade_timeout" {
		t.Fatalf("silent replacement connection must time out: %v", e)
	}
	if !pinged {
		t.Fatal("old connection was never pinged")
	}
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Record.CLIVersion == "1.2.4" })
}

func TestUpgradeNodeReportsRejectionsAndUnconfirmedVersions(t *testing.T) {
	withHubVersion(t, "1.2.4")
	fastNodeUpgradeTimers(t)
	svc, hub, peer, _ := newTestNodeEnv(t, "gpu", "linux/amd64", nil)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Online })

	setNodeRPCError(peer, remote.MethodNodeCLIUpgrade, &remote.RPCError{Code: "run_active", Message: "busy"})
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "run_active" {
		t.Fatalf("busy node error = %v", e)
	}
	setNodeRPCError(peer, remote.MethodNodeCLIUpgrade, nil)
	setNodeResponse(peer, remote.MethodNodeCLIUpgrade, map[string]string{"state": "restarting"})

	setNodeResponse(peer, remote.MethodNodePing, map[string]any{"ok": true, "cli_version": "1.2.3"})
	reconnectOnUpgrade(hub, peer, "1.2.4")
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "node_upgrade_version_mismatch" {
		t.Fatalf("hello-only version must not count as upgraded: %v", e)
	}
	if snap, _ := svc.Node("gpu"); snap.Record.CLIVersion != "1.2.3" {
		t.Fatalf("ping-confirmed old version must stay on record, got %q", snap.Record.CLIVersion)
	}

	setNodeRPCError(peer, remote.MethodNodePing, context.DeadlineExceeded)
	reconnectOnUpgrade(hub, peer, "1.2.3")
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "node_upgrade_timeout" {
		t.Fatalf("silent ping must be a timeout, got %v", e)
	}
	setNodeRPCError(peer, remote.MethodNodePing, nil)

	pings := 0
	peer.beforeCall = func(_ context.Context, method string) error {
		switch method {
		case remote.MethodNodeCLIUpgrade:
			hello := peer.info
			hello.CLIVersion = "1.2.4"
			hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: "gpu", Peer: &hello}
		case remote.MethodNodePing:
			if pings++; pings > 1 {
				return context.DeadlineExceeded
			}
		}
		return nil
	}
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "node_upgrade_timeout" {
		t.Fatalf("last silent ping must report a timeout: %v", e)
	}
	if snap, _ := svc.Node("gpu"); snap.Record.CLIVersion != "1.2.3" {
		t.Fatalf("timeout must keep last ping-confirmed version, got %q", snap.Record.CLIVersion)
	}

	peer.beforeCall = nil
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerDisconnected, NodeID: "gpu"}
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return !s.Online })
	calls := len(peer.methodCalls(remote.MethodNodeCLIUpgrade))
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "node_offline" || len(peer.methodCalls(remote.MethodNodeCLIUpgrade)) != calls {
		t.Fatalf("offline node must fail before sending: %v", e)
	}
	upgraded := peer.info
	upgraded.CLIVersion = "1.2.4"
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: "gpu", Peer: &upgraded}
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Online && s.Record.CLIVersion == "1.2.4" })
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "conflict" || e.Details["reason"] != "node_upgrade_not_needed" {
		t.Fatalf("up-to-date node error = %v", e)
	}
}

func pairRealTestNode(t *testing.T, svc *Service, hub remote.Hub, cliVersion string) (string, *tls.Config) {
	t.Helper()
	if cliVersion == "" {
		cliVersion = "1.2.3"
	}
	session, apiErr := svc.StartNodePairing(context.Background(), remote.PairingSessionOptions{})
	mustAPI(t, apiErr)

	conn, err := tls.Dial("tcp", hub.Addr(), &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	must(t, err)
	defer conn.Close()
	_, err = io.WriteString(conn, remote.HandshakePairPrefix+"\n")
	must(t, err)
	hello, _ := json.Marshal(map[string]any{
		"code": session.Code, "hostname": "gpu-node", "os": "linux", "arch": "amd64",
		"platform": "linux/amd64", "cli_version": cliVersion,
	})
	_, err = conn.Write(append(hello, '\n'))
	must(t, err)

	var reqID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if reqs := svc.PendingPairingRequests(); len(reqs) > 0 {
			reqID = reqs[0].RequestID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatal("timed out waiting for pending pairing request")
	}
	_, apiErr = svc.DecideNodePairing(remote.PairingDecision{
		RequestID: reqID, Option: remote.PairingApprove, DisplayName: "Initial GPU",
	})
	mustAPI(t, apiErr)

	line, err := bufio.NewReader(conn).ReadBytes('\n')
	must(t, err)
	var resp struct {
		OK            bool   `json:"ok"`
		NodeID        string `json:"node_id"`
		CACertPEM     string `json:"ca_cert_pem"`
		ClientCertPEM string `json:"client_cert_pem"`
		ClientKeyPEM  string `json:"client_key_pem"`
	}
	must(t, json.Unmarshal(line, &resp))
	if !resp.OK || resp.NodeID == "" {
		t.Fatalf("pairing failed: %s", string(line))
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(resp.CACertPEM)) {
		t.Fatal("failed to parse issued CA cert")
	}
	cert, err := tls.X509KeyPair([]byte(resp.ClientCertPEM), []byte(resp.ClientKeyPEM))
	must(t, err)
	return resp.NodeID, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		RootCAs:      pool,
		ServerName:   "localhost",
		Certificates: []tls.Certificate{cert},
	}
}

func TestUpgradeNodeUnsupportedRecoveryCommand(t *testing.T) {
	withHubVersion(t, "v1.2.4")
	svc, _, peer, _ := newTestNodeEnv(t, "gpu", "linux/amd64", nil)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Online })

	// Legacy node omitting state_dir details must never suggest bare `node connect`.
	setNodeRPCError(peer, remote.MethodNodeCLIUpgrade, &remote.RPCError{
		Code: "cli_upgrade_unsupported", Message: "agent is not running from a uv tool install",
	})
	_, apiErr := svc.UpgradeNode(context.Background(), "gpu")
	wantInstallOnly := NodeManualInstallOnlyCommand("1.2.4")
	if strings.Contains(wantInstallOnly, "uv tool install") || strings.Contains(wantInstallOnly, "node connect") ||
		strings.Contains(wantInstallOnly, "autostart install") ||
		!strings.Contains(wantInstallOnly, "SHA256SUMS") || !strings.Contains(wantInstallOnly, "inferyardd-v1.2.4-") ||
		strings.ContainsAny(wantInstallOnly, "\r\n") {
		t.Fatalf("install-only command must stage verified inferyardd without node connect or autostart install: %q", wantInstallOnly)
	}
	if apiErr == nil || apiErr.Code != "cli_upgrade_unsupported" || apiErr.Details["manual_command"] != wantInstallOnly || apiErr.Details["state_dir_unknown"] != true {
		t.Fatalf("UpgradeNode legacy cli_upgrade_unsupported = %+v, want install-only %q + state_dir_unknown", apiErr, wantInstallOnly)
	}
	for _, locale := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		msg := l10n.Tf(locale, "nodes.upgrade.err.unsupported_legacy", "command", wantInstallOnly)
		if !strings.Contains(msg, wantInstallOnly) || !strings.Contains(msg, "--state-dir") || strings.Contains(msg, "\n") {
			t.Fatalf("locale %s legacy unsupported message missing command/--state-dir hint: %q", locale, msg)
		}
	}

	// Current CLI with explicit default_state_dir=true -> autostart refresh or foreground connect without --state-dir.
	wantCmd := NodeManualUpgradeCommand("1.2.4", "")
	if !strings.Contains(wantCmd, `exec "$B" node autostart install --state-dir "$SD"`) ||
		!strings.Contains(wantCmd, `else exec "$B" node connect; fi`) ||
		strings.Contains(wantCmd, `node connect --state-dir`) ||
		strings.ContainsAny(wantCmd, "\r\n") {
		t.Fatalf("default state_dir manual command malformed: %q", wantCmd)
	}
	setNodeRPCError(peer, remote.MethodNodeCLIUpgrade, &remote.RPCError{
		Code:    "cli_upgrade_unsupported",
		Message: "agent is not running from a uv tool install",
		Details: map[string]any{"state_dir": "/home/u/.inferyard/node", "default_state_dir": true},
	})
	_, apiErr = svc.UpgradeNode(context.Background(), "gpu")
	if apiErr == nil || apiErr.Code != "cli_upgrade_unsupported" || apiErr.Details["manual_command"] != wantCmd || apiErr.Details["state_dir_unknown"] != nil {
		t.Fatalf("UpgradeNode default state_dir manual_command = %+v, want %q", apiErr, wantCmd)
	}
	for _, locale := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		msg := l10n.Tf(locale, "nodes.upgrade.err.unsupported", "command", wantCmd)
		if !strings.Contains(msg, wantCmd) || strings.Contains(msg, "\n") {
			t.Fatalf("locale %s unsupported message must include single-line recovery command %q, got %q", locale, wantCmd, msg)
		}
	}

	// Current CLI with custom state_dir -> full one-liner preserving --state-dir.
	setNodeRPCError(peer, remote.MethodNodeCLIUpgrade, &remote.RPCError{
		Code:    "cli_upgrade_unsupported",
		Message: "agent is not running from a uv tool install",
		Details: map[string]any{"state_dir": "/srv/custom-node", "default_state_dir": false},
	})
	_, apiErr = svc.UpgradeNode(context.Background(), "gpu")
	wantCustomCmd := NodeManualUpgradeCommand("1.2.4", "/srv/custom-node")
	if apiErr == nil || apiErr.Code != "cli_upgrade_unsupported" || apiErr.Details["manual_command"] != wantCustomCmd {
		t.Fatalf("UpgradeNode state_dir manual_command = %+v, want %q", apiErr, wantCustomCmd)
	}
	if quoted := NodeManualUpgradeCommand("v1.2.4", "/srv/my node"); !strings.Contains(quoted, "SD='/srv/my node'") ||
		!strings.Contains(quoted, `node autostart install --state-dir "$SD"`) ||
		!strings.Contains(quoted, `node connect --state-dir "$SD"`) {
		t.Fatalf("quoted state_dir command = %q", quoted)
	}
	if quoted := NodeManualUpgradeCommand("1.2.4", "/tmp/o'b"); !strings.Contains(quoted, `SD='/tmp/o'"'"'b'`) ||
		!strings.Contains(quoted, `node autostart install --state-dir "$SD"`) ||
		!strings.Contains(quoted, `node connect --state-dir "$SD"`) {
		t.Fatalf("single-quote escaped command = %q", quoted)
	}
	if winCmd := NodeManualUpgradeCommandForOS("1.2.4", `C:\srv\node`, "windows"); !strings.Contains(winCmd, "inferyardd-v1.2.4-windows-amd64.exe") ||
		!strings.Contains(winCmd, "node autostart install --state-dir $SD") ||
		!strings.Contains(winCmd, "node connect --state-dir $SD") {
		t.Fatalf("Windows manual upgrade command = %q", winCmd)
	}
}

func TestUpgradeNodeControlV2MethodNotFoundReturnsActionableManualCommand(t *testing.T) {
	withHubVersion(t, "1.2.4")
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	hub, err := remote.NewHub(remote.HubConfig{
		DataDir: configDir, ListenAddr: "127.0.0.1:0", HTTPJoinAddr: "127.0.0.1:0", UDPJoinAddr: "127.0.0.1:0",
		CandidateHosts: []string{"127.0.0.1", "localhost"}, CLIVersion: "1.2.4",
	})
	must(t, err)
	svc, err := New(context.Background(), Options{SettingsPath: filepath.Join(configDir, "settings.json"), RemoteHub: hub})
	must(t, err)
	t.Cleanup(func() { _ = svc.Shutdown(context.Background()) })

	nodeID, tlsCfg := pairRealTestNode(t, svc, hub, "0.0.46")
	dialCtx, cancelDial := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDial()
	conn, err := remote.DialControlV2(dialCtx, hub.Addr(), tlsCfg)
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	helloBytes, err := json.Marshal(remote.ControlV2Hello{
		NodePeerInfo: remote.NodePeerInfo{
			NodeID: nodeID, Hostname: "gpu-v0046", OS: "linux", Arch: "amd64",
			Platform: "linux/amd64", CLIVersion: "0.0.46",
		},
		ProtocolVersion: remote.ProtocolVersionV2,
	})
	must(t, err)
	must(t, remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
		Type: remote.ControlV2FrameHello, Data: helloBytes,
	}))

	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(conn)
		for {
			frame, readErr := remote.ReadControlV2Frame(reader)
			if readErr != nil {
				return
			}
			switch frame.Type {
			case remote.ControlV2FramePing:
				_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
					Type: remote.ControlV2FramePong, RequestID: frame.RequestID, Data: frame.Data,
				})
			case remote.ControlV2FrameRPCReq:
				if frame.Method == remote.MethodNodeCLIUpgrade {
					_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
						Type: remote.ControlV2FrameRPCResp, RequestID: frame.RequestID,
						TerminalState: remote.RPCStateFailed,
						Error:         &remote.RPCError{Code: "method_not_found", Message: "unsupported RPC method: node.cli_upgrade"},
					})
					continue
				}
				result := json.RawMessage(`{}`)
				switch frame.Method {
				case remote.MethodNodePing:
					result = json.RawMessage(`{"ok":true,"cli_version":"0.0.46"}`)
				case remote.MethodNodeDeviceCheck:
					result = json.RawMessage(`{"snapshot":{"cpu_model":"Test CPU"}}`)
				case remote.MethodNodeAssetsScan:
					result = json.RawMessage(nodeAssetFixture)
				case remote.MethodNodeModelRootsGet:
					result = json.RawMessage(`{"primary_root":"/models","extra_roots":[]}`)
				}
				_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
					Type: remote.ControlV2FrameRPCResp, RequestID: frame.RequestID,
					TerminalState: remote.RPCStateCompleted, Result: result,
				})
			}
		}
	}()
	t.Cleanup(func() { _ = conn.Close(); <-done })

	waitForRemoteNodeState(t, svc, nodeID, func(s NodeSnapshot) bool {
		return s.Online && s.ProtocolVersion == remote.ProtocolVersionV2 && s.Record.CLIVersion == "0.0.46"
	})

	_, apiErr := svc.UpgradeNode(context.Background(), nodeID)
	wantCmd := NodeManualInstallOnlyCommandForOS("1.2.4", "linux")
	if apiErr == nil || apiErr.Code != "cli_upgrade_unsupported" || apiErr.Details["manual_command"] != wantCmd || apiErr.Details["state_dir_unknown"] != true {
		t.Fatalf("UpgradeNode on v0.0.46 Control v2 method_not_found = %+v, want cli_upgrade_unsupported with manual_command=%q and state_dir_unknown=true", apiErr, wantCmd)
	}
}
