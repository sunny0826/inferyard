package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMigrateNodeRuntimeHappyPathPreservesRenameAndTunnel(t *testing.T) {
	withHubVersion(t, "1.2.4")
	var env *migTestEnv
	v2Ready := make(chan *migTestV2Candidate, 1)
	statusWhenSwitchCh := make(chan remote.MigrationState, 1)
	env = newRealMigrationEnv(t, migV1Hooks{
		onStage: func(_ map[string]any, migID string) ([]string, *remote.RPCError) {
			go func() {
				v2Ready <- startMigV2Candidate(t, env.hub.Addr(), env.tlsCfg, remote.ControlV2Hello{
					NodePeerInfo: remote.NodePeerInfo{
						NodeID: env.nodeID, Hostname: "gpu-v2-reborn", OS: "linux", Arch: "amd64",
						Platform: "linux/amd64", CLIVersion: "1.2.4",
					},
					ProtocolVersion: remote.ProtocolVersionV2,
					MigrationID:     migID,
					AdoptedServices: []remote.AdoptedServiceInfo{{ServiceID: "svc-echo", PID: 4242, Port: env.echoPort}},
				}, env.echoAddr)
			}()
			return []string{"svc-echo"}, nil
		},
		onSwitch: func(_ map[string]any, migID string) (string, *remote.RPCError) {
			if st, ok := env.migHub.MigrationStatus(migID); ok {
				statusWhenSwitchCh <- st.State
			}
			return "systemd", nil
		},
	})

	_, apiErr := env.svc.RenameNode(env.nodeID, "Lab RTX 4090")
	mustAPI(t, apiErr)
	tun, apiErr := env.svc.OpenNodeTunnel(context.Background(), remote.OpenTunnelRequest{
		NodeID: env.nodeID, ServiceID: "svc-echo", RemotePort: env.echoPort,
	})
	mustAPI(t, apiErr)
	preConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 3*time.Second)
	must(t, err)
	t.Cleanup(func() { _ = preConn.Close() })
	assertMigEcho(t, preConn, []byte("pre-migration-stream"))

	res, apiErr := env.svc.MigrateNodeRuntime(context.Background(), env.nodeID, NodeRuntimeMigrationRequest{
		Proxy:              "http://proxy.test:7890",
		EnableAutostart:    true,
		ExpectedServiceIDs: []string{"svc-echo"},
	})
	mustAPI(t, apiErr)
	v2 := <-v2Ready
	statusWhenSwitch := <-statusWhenSwitchCh

	if !strings.HasPrefix(res.MigrationID, "mig-") || res.State != remote.MigrationStateCommitted ||
		res.TargetVersion != "1.2.4" || res.AutostartMode != "systemd" || res.PreservedDisplayName != "Lab RTX 4090" {
		t.Fatalf("unexpected migration result: %+v", res)
	}
	if len(res.AdoptedServices) != 1 || res.AdoptedServices[0].ServiceID != "svc-echo" || res.AdoptedServices[0].PID != 4242 {
		t.Fatalf("unexpected adopted services: %+v", res.AdoptedServices)
	}

	env.v1.mu.Lock()
	actions, stageParams := slices.Clone(env.v1.actions), env.v1.stageParams
	env.v1.mu.Unlock()
	if !slices.Equal(actions, []string{"stage_and_probe", "switch_autostart"}) || statusWhenSwitch != remote.MigrationStatePending {
		t.Fatalf("switch_autostart must precede commit: actions=%v state=%q", actions, statusWhenSwitch)
	}
	for _, forbidden := range []string{"download_url", "url", "sha256", "checksum"} {
		if _, exists := stageParams[forbidden]; exists {
			t.Fatalf("stage_and_probe must never send %q: %+v", forbidden, stageParams)
		}
	}
	if stageParams["proxy"] != "http://proxy.test:7890" || stageParams["probe_timeout"] != float64(30) {
		t.Fatalf("unexpected stage_and_probe params: %+v", stageParams)
	}

	activePeer, ok := env.hub.Peer(env.nodeID)
	v2Peer, isV2 := activePeer.(remote.ControlV2Peer)
	if !ok || !isV2 || v2Peer.ProtocolVersion() != remote.ProtocolVersionV2 {
		t.Fatalf("expected active v2 peer after commit, got ok=%v peer=%T", ok, activePeer)
	}
	if st, ok := env.migHub.MigrationStatus(res.MigrationID); !ok || st.State != remote.MigrationStateCommitted {
		t.Fatalf("expected committed hub status, got ok=%v st=%+v", ok, st)
	}
	must(t, env.migHub.CommitMigration(res.MigrationID))

	assertMigEcho(t, preConn, []byte("existing-tunnel-survives-commit"))
	postConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 3*time.Second)
	must(t, err)
	defer postConn.Close()
	assertMigEcho(t, postConn, []byte("post-commit-routed-via-v2"))
	if v2 == nil || v2.tunnelCount.Load() < 1 {
		t.Fatalf("expected post-commit tunnel routed to v2")
	}

	waitForRemoteNodeState(t, env.svc, env.nodeID, func(s NodeSnapshot) bool { return s.Online && s.Record.Hostname == "gpu-v2-reborn" })
	snap, apiErr := env.svc.Node(env.nodeID)
	mustAPI(t, apiErr)
	if snap.Record.DisplayName != "Lab RTX 4090" {
		t.Fatalf("DisplayName clobbered in memory: got %q", snap.Record.DisplayName)
	}
	env.svc.nodes.flushPendingPersist()
	records, _, err := loadNodeStore(filepath.Join(filepath.Dir(env.svc.settingsPath), "nodes.json"))
	must(t, err)
	if records[env.nodeID].DisplayName != "Lab RTX 4090" {
		t.Fatalf("DisplayName clobbered in nodes.json: got %q", records[env.nodeID].DisplayName)
	}
}

func TestMigrateNodeRuntimeAbortsCandidateWhenAutostartSwitchFails(t *testing.T) {
	withHubVersion(t, "1.2.4")
	var (
		env *migTestEnv
		v2  *migTestV2Candidate
	)
	v2Ready := make(chan *migTestV2Candidate, 1)
	env = newRealMigrationEnv(t, migV1Hooks{
		onStage: func(_ map[string]any, migID string) ([]string, *remote.RPCError) {
			go func() {
				c := startMigV2Candidate(t, env.hub.Addr(), env.tlsCfg, remote.ControlV2Hello{
					NodePeerInfo:    remote.NodePeerInfo{NodeID: env.nodeID, Hostname: "gpu-v2", Platform: "linux/amd64"},
					ProtocolVersion: remote.ProtocolVersionV2,
					MigrationID:     migID,
					AdoptedServices: []remote.AdoptedServiceInfo{{ServiceID: "svc-a", PID: 9001}},
				}, env.echoAddr)
				v2Ready <- c
			}()
			return []string{"svc-a"}, nil
		},
		onSwitch: func(_ map[string]any, _ string) (string, *remote.RPCError) {
			return "", &remote.RPCError{Code: "autostart_switch_failed", Message: "systemctl reload failed"}
		},
	})
	_, apiErr := env.svc.RenameNode(env.nodeID, "Pinned Alias")
	mustAPI(t, apiErr)

	_, apiErr = env.svc.MigrateNodeRuntime(context.Background(), env.nodeID, NodeRuntimeMigrationRequest{
		MigrationID: "mig-switch-fail", EnableAutostart: true,
	})
	if apiErr == nil || apiErr.Code != "autostart_switch_failed" {
		t.Fatalf("expected autostart_switch_failed, got %+v", apiErr)
	}
	v2 = <-v2Ready
	select {
	case <-v2.done:
	case <-time.After(2 * time.Second):
		t.Fatal("candidate was not closed after switch_autostart failure")
	}
	if st, ok := env.migHub.MigrationStatus("mig-switch-fail"); !ok || st.State != remote.MigrationStateAborted {
		t.Fatalf("expected aborted migration status, got ok=%v st=%+v", ok, st)
	}
	if active, ok := env.hub.Peer(env.nodeID); !ok || !active.Connected() {
		t.Fatalf("v1 peer did not remain online after abort: ok=%v", ok)
	} else if _, isV2 := active.(remote.ControlV2Peer); isV2 {
		t.Fatal("v2 peer unexpectedly promoted after switch_autostart failure")
	}
	probe, probeErr := env.svc.ProbeNode(context.Background(), env.nodeID)
	if probeErr != nil || !probe.Online {
		t.Fatalf("v1 peer unresponsive after switch_autostart failure: probe=%+v err=%v", probe, probeErr)
	}
	if snap, _ := env.svc.Node(env.nodeID); snap.Record.DisplayName != "Pinned Alias" {
		t.Fatalf("RenameNode alias changed on failure: %q", snap.Record.DisplayName)
	}
}

func TestMigrateNodeRuntimeRollbackOnServiceMismatchAndProbeTimeout(t *testing.T) {
	withHubVersion(t, "1.2.4")
	var env *migTestEnv
	spawnCandidate := true
	candReady := make(chan *migTestV2Candidate, 1)
	env = newRealMigrationEnv(t, migV1Hooks{
		onStage: func(_ map[string]any, migID string) ([]string, *remote.RPCError) {
			if spawnCandidate {
				go func() {
					candReady <- startMigV2Candidate(t, env.hub.Addr(), env.tlsCfg, remote.ControlV2Hello{
						NodePeerInfo:    remote.NodePeerInfo{NodeID: env.nodeID, Hostname: "gpu-v2"},
						ProtocolVersion: remote.ProtocolVersionV2,
						MigrationID:     migID,
						AdoptedServices: []remote.AdoptedServiceInfo{{ServiceID: "svc-running", PID: 0}},
					}, "")
				}()
			}
			return []string{"svc-running"}, nil
		},
	})

	_, apiErr := env.svc.MigrateNodeRuntime(context.Background(), env.nodeID, NodeRuntimeMigrationRequest{
		MigrationID: "mig-svc-mismatch",
	})
	if apiErr == nil || apiErr.Code != "node_migration_service_mismatch" {
		t.Fatalf("expected node_migration_service_mismatch, got %+v", apiErr)
	}
	cand := <-candReady
	select {
	case <-cand.done:
	case <-time.After(2 * time.Second):
		t.Fatal("candidate not closed on service adoption mismatch")
	}
	if st, ok := env.migHub.MigrationStatus("mig-svc-mismatch"); !ok || st.State != remote.MigrationStateAborted {
		t.Fatalf("expected aborted status on service mismatch, got ok=%v st=%+v", ok, st)
	}

	spawnCandidate = false
	_, apiErr = env.svc.MigrateNodeRuntime(context.Background(), env.nodeID, NodeRuntimeMigrationRequest{
		MigrationID: "mig-timeout", ProbeTimeout: 50 * time.Millisecond,
	})
	if apiErr == nil || apiErr.Code != "node_migration_probe_timeout" {
		t.Fatalf("expected node_migration_probe_timeout, got %+v", apiErr)
	}

	env.v1.mu.Lock()
	rollbacks := slices.Clone(env.v1.rollbacks)
	stageTimeout := env.v1.stageParams["probe_timeout"]
	env.v1.mu.Unlock()
	if stageTimeout != float64(1) {
		t.Fatalf("sub-second ProbeTimeout should clamp to 1s, got %v", stageTimeout)
	}
	if len(rollbacks) != 2 || rollbacks[0]["migration_id"] != "mig-svc-mismatch" || rollbacks[1]["migration_id"] != "mig-timeout" {
		t.Fatalf("expected rollback RPCs for mismatch and timeout, got %+v", rollbacks)
	}
	if probe, err := env.svc.ProbeNode(context.Background(), env.nodeID); err != nil || !probe.Online {
		t.Fatalf("v1 peer should remain online after rollbacks: probe=%+v err=%v", probe, err)
	}
}

func TestMigrateNodeRuntimeValidationAndUpgradeUnsupportedRecoveryCommand(t *testing.T) {
	withHubVersion(t, "v1.2.4")
	svc, hub, peer, _ := newTestNodeEnv(t, "gpu", "linux/amd64", nil)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Online })

	if _, err := svc.MigrateNodeRuntime(context.Background(), LocalNodeID, NodeRuntimeMigrationRequest{}); err == nil || err.Code != "invalid_request" {
		t.Fatalf("local node must return invalid_request, got %+v", err)
	}
	if _, err := svc.MigrateNodeRuntime(context.Background(), "missing-node", NodeRuntimeMigrationRequest{}); err == nil || err.Code != "not_found" {
		t.Fatalf("missing node must return not_found, got %+v", err)
	}
	if _, err := svc.MigrateNodeRuntime(context.Background(), "gpu", NodeRuntimeMigrationRequest{}); err == nil || err.Code != "node_migration_unsupported" {
		t.Fatalf("mock hub without MigrationHub must fail cleanly, got %+v", err)
	}
	peer.setConnected(false)
	if _, err := svc.MigrateNodeRuntime(context.Background(), "gpu", NodeRuntimeMigrationRequest{}); err == nil || err.Code != "node_offline" {
		t.Fatalf("offline node must return node_offline, got %+v", err)
	}
	peer.setConnected(true)
	if clampMigrationProbeTimeout(0) != 30*time.Second || clampMigrationProbeTimeout(100*time.Millisecond) != time.Second || clampMigrationProbeTimeout(900*time.Second) != 600*time.Second {
		t.Fatal("clampMigrationProbeTimeout bounds failed")
	}

	// Legacy pre-Stage-C node (e.g. v0.0.44): omits state_dir details -> never suggests bare `node connect`.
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
	_ = hub
}

func TestMigrateNodeRuntimePreservesConcurrentRenameDuringStage(t *testing.T) {
	withHubVersion(t, "1.2.4")
	var env *migTestEnv
	var v2Ready <-chan *migTestV2Candidate
	renameErrCh := make(chan *ApiError, 1)
	env = newRealMigrationEnv(t, migV1Hooks{
		onStage: func(_ map[string]any, migID string) ([]string, *remote.RPCError) {
			_, rErr := env.svc.RenameNode(env.nodeID, "new alias")
			renameErrCh <- rErr
			v2Ready = env.spawnV2Async(t, migID, "gpu-v2-concurrent")
			return nil, nil
		},
	})

	_, apiErr := env.svc.RenameNode(env.nodeID, "old alias")
	mustAPI(t, apiErr)
	res, apiErr := env.svc.MigrateNodeRuntime(context.Background(), env.nodeID, NodeRuntimeMigrationRequest{EnableAutostart: true})
	mustAPI(t, apiErr)
	<-v2Ready
	mustAPI(t, <-renameErrCh)

	if res.PreservedDisplayName != "new alias" {
		t.Fatalf("expected concurrent rename preserved in result, got %q", res.PreservedDisplayName)
	}
	waitForRemoteNodeState(t, env.svc, env.nodeID, func(s NodeSnapshot) bool { return s.Online && s.Record.Hostname == "gpu-v2-concurrent" })
	snap, apiErr := env.svc.Node(env.nodeID)
	mustAPI(t, apiErr)
	if snap.Record.DisplayName != "new alias" {
		t.Fatalf("in-memory DisplayName clobbered: got %q", snap.Record.DisplayName)
	}
	env.svc.nodes.flushPendingPersist()
	records, _, err := loadNodeStore(filepath.Join(filepath.Dir(env.svc.settingsPath), "nodes.json"))
	must(t, err)
	if records[env.nodeID].DisplayName != "new alias" {
		t.Fatalf("nodes.json DisplayName clobbered: got %q", records[env.nodeID].DisplayName)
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
