package e2e

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
	"inferyard/studio/internal/remotenode"
)

func TestRemoteNodeV2UpgradeEndToEnd(t *testing.T) {
	const (
		oldVersion    = "0.0.45"
		targetVersion = "1.2.4"
	)
	prevVersion := core.Version
	core.Version = targetVersion
	t.Cleanup(func() { core.Version = prevVersion })

	_, svc, hub, _, _ := setupLoopbackHub(t, targetVersion)
	root := evalPath(t.TempDir())
	stateDir := filepath.Join(root, "node-state")
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}

	builtBin := buildRealInferyardd(t, binDir, targetVersion)
	binBytes, err := os.ReadFile(builtBin)
	if err != nil {
		t.Fatalf("read compiled inferyardd: %v", err)
	}
	binSum := sha256.Sum256(binBytes)
	binHex := hex.EncodeToString(binSum[:])

	assetName := fmt.Sprintf("inferyardd-v%s-%s-%s", targetVersion, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}
	baseURL := fmt.Sprintf("https://github.com/sunny0826/inferyard/releases/download/v%s", targetVersion)
	sumsURL := baseURL + "/SHA256SUMS"
	binURL := baseURL + "/" + assetName
	sumsBody := []byte(fmt.Sprintf("%s  %s\n", binHex, assetName))

	echo := startRemoteNodeEchoServer(t)
	nodeID := pairRemoteNodeIntoStateDir(t, svc, hub, stateDir)
	writeRemoteNodeServiceReceipt(t, stateDir, "svc-llama", echo.pid, echo.startTicks, echo.port)

	oldAgent, err := remotenode.NewAgent(remotenode.AgentOptions{
		StateDir:       stateDir,
		CLIVersion:     oldVersion,
		InitialBackoff: 20 * time.Millisecond,
		UpgradeSkipUV:  true,
		UpgradeFetcher: func(_ context.Context, rawURL, _ string) ([]byte, error) {
			switch rawURL {
			case sumsURL:
				return sumsBody, nil
			case binURL:
				return binBytes, nil
			default:
				return nil, fmt.Errorf("unexpected upgrade fetch URL: %s", rawURL)
			}
		},
	})
	if err != nil {
		t.Fatalf("NewAgent(old): %v", err)
	}

	t.Cleanup(func() {
		if pid, ticks := oldAgent.LastUpgradedProcess(); pid > 0 {
			if ticks > 0 {
				terminateVerifiedPID(pid, ticks, 5*time.Second)
			} else if liveTicks, err := proctree.StartTicks(pid); err == nil && liveTicks > 0 {
				terminateVerifiedPID(pid, liveTicks, 5*time.Second)
			}
		}
		_ = hub.RevokeNode(nodeID)
	})

	oldCtx, cancelOld := context.WithCancel(context.Background())
	oldDone := make(chan error, 1)
	go func() {
		oldDone <- oldAgent.Run(oldCtx)
	}()
	t.Cleanup(func() {
		cancelOld()
		select {
		case <-oldDone:
		case <-time.After(5 * time.Second):
		}
	})

	waitUntil(t, 10*time.Second, 25*time.Millisecond, "old Control v2 node online", func() bool {
		snap, snapErr := svc.Node(nodeID)
		return snapErr == nil && snap.Online && snap.ProtocolVersion == remote.ProtocolVersionV2 && snap.Record.CLIVersion == oldVersion
	})

	tun, apiErr := svc.OpenNodeTunnel(context.Background(), remote.OpenTunnelRequest{
		NodeID:     nodeID,
		ServiceID:  "svc-llama",
		RemotePort: echo.port,
	})
	if apiErr != nil {
		t.Fatalf("OpenNodeTunnel: %+v", apiErr)
	}
	preConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial preConn: %v", err)
	}
	preClosed := false
	closePre := func() {
		if !preClosed {
			preClosed = true
			_ = preConn.Close()
		}
	}
	t.Cleanup(closePre)
	assertRemoteNodeEcho(t, preConn, []byte("pre-v2-upgrade-stream"))

	// Trigger Studio's official UpgradeNode entrypoint.
	record, apiErr := svc.UpgradeNode(context.Background(), nodeID)
	if apiErr != nil {
		t.Fatalf("UpgradeNode failed: %+v", apiErr)
	}
	if record.CLIVersion != targetVersion {
		t.Fatalf("UpgradeNode returned CLIVersion=%q, want %q", record.CLIVersion, targetVersion)
	}

	// Verify both pre-upgrade draining stream and brand-new post-upgrade stream work.
	assertRemoteNodeEcho(t, preConn, []byte("during-v2-upgrade-drain-stream"))
	postConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial postConn: %v", err)
	}
	defer func() { _ = postConn.Close() }()
	assertRemoteNodeEcho(t, postConn, []byte("post-v2-upgrade-new-stream"))

	// Closing preConn lets the superseded old agent finish draining tunnels and exit nil cleanly.
	closePre()
	select {
	case runErr := <-oldDone:
		if runErr != nil {
			t.Fatalf("expected superseded old agent to exit cleanly (nil), got %v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for superseded old agent to exit")
	}

	// Verify standalone echo service stayed alive and postConn still works purely via the new inferyardd.
	if !echo.isAlive() {
		t.Fatalf("standalone echo service pid=%d ticks=%d did not stay alive across upgrade", echo.pid, echo.startTicks)
	}
	assertRemoteNodeEcho(t, postConn, []byte("post-old-exit-new-inferyardd-stream"))

	// Verify new real compiled inferyardd subprocess is online on Hub as ControlV2Peer with targetVersion and adopted svc-llama.
	peer, ok := hub.Peer(nodeID)
	if !ok || !peer.Connected() {
		t.Fatal("expected upgraded peer to remain connected on Hub")
	}
	v2Peer, isV2 := peer.(remote.ControlV2Peer)
	if !isV2 || v2Peer.ProtocolVersion() != remote.ProtocolVersionV2 {
		t.Fatalf("expected active ControlV2Peer v2, got %T", peer)
	}
	if v2Peer.Info().CLIVersion != targetVersion {
		t.Fatalf("upgraded peer CLIVersion=%q, want %q", v2Peer.Info().CLIVersion, targetVersion)
	}
	verifyV2AdoptedPingAndServices(t, v2Peer, "svc-llama", echo.pid, echo.startTicks)

	newPID, newTicks := oldAgent.LastUpgradedProcess()
	if newPID <= 0 || newTicks <= 0 {
		t.Fatalf("expected recorded upgraded process identity, got pid=%d ticks=%d", newPID, newTicks)
	}
	if same, err := (proctree.Ops{}).SameProcess(proctree.Identity{PID: newPID, StartTicks: newTicks}); err != nil || !same {
		t.Fatalf("upgraded inferyardd pid=%d ticks=%d not alive: same=%v err=%v", newPID, newTicks, same, err)
	}

	stagedBin := filepath.Join(stateDir, "runtime", targetVersion, inferyarddBinName())
	if info, err := os.Lstat(stagedBin); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		t.Fatalf("expected regular staged binary at %s, info=%v err=%v", stagedBin, info, err)
	}
}

type simulatedV0046Peer struct {
	superseded atomic.Bool
	done       chan struct{}
	closeConn  func()
}

func startReleased0046V2Peer(t *testing.T, stateDir, hubAddr string) *simulatedV0046Peer {
	t.Helper()
	creds, err := remotenode.LoadCredentials(stateDir)
	if err != nil {
		t.Fatalf("LoadCredentials: %v", err)
	}
	dialCtx, cancelDial := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDial()
	conn, err := remote.DialControlV2(dialCtx, hubAddr, creds.TLSConfig)
	if err != nil {
		t.Fatalf("DialControlV2(v0.0.46): %v", err)
	}
	helloBytes, err := json.Marshal(remote.ControlV2Hello{
		NodePeerInfo: remote.NodePeerInfo{
			NodeID: creds.Config.NodeID, Hostname: "released-v0046-node",
			OS: runtime.GOOS, Arch: runtime.GOARCH, Platform: runtime.GOOS + "/" + runtime.GOARCH,
			CLIVersion: "0.0.46", Transport: "mtls",
		},
		ProtocolVersion: remote.ProtocolVersionV2,
	})
	if err != nil {
		_ = conn.Close()
		t.Fatalf("marshal v0.0.46 hello: %v", err)
	}
	if err := remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
		Type: remote.ControlV2FrameHello, Data: helloBytes,
	}); err != nil {
		_ = conn.Close()
		t.Fatalf("write v0.0.46 hello: %v", err)
	}

	sim := &simulatedV0046Peer{done: make(chan struct{}), closeConn: func() { _ = conn.Close() }}
	go func() {
		defer close(sim.done)
		defer func() { _ = conn.Close() }()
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
			case remote.ControlV2FrameEvent:
				if frame.Event == remote.EventPeerSuperseded {
					sim.superseded.Store(true)
					return
				}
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
				if frame.Method == remote.MethodNodePing {
					result, _ = json.Marshal(map[string]any{
						"ok": true, "node_id": creds.Config.NodeID, "cli_version": "0.0.46", "protocol_version": remote.ProtocolVersionV2,
					})
				}
				_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
					Type: remote.ControlV2FrameRPCResp, RequestID: frame.RequestID,
					TerminalState: remote.RPCStateCompleted, Result: result,
				})
			}
		}
	}()
	t.Cleanup(func() {
		sim.closeConn()
		select {
		case <-sim.done:
		case <-time.After(3 * time.Second):
		}
	})
	return sim
}

func TestRemoteNodeV2Released0046ManualTransition(t *testing.T) {
	const (
		oldVersion    = "0.0.46"
		targetVersion = "1.2.4"
	)
	prevVersion := core.Version
	core.Version = targetVersion
	t.Cleanup(func() { core.Version = prevVersion })

	_, svc, hub, _, _ := setupLoopbackHub(t, targetVersion)
	root := evalPath(t.TempDir())
	stateDir := filepath.Join(root, "node-state")
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	builtBin := buildRealInferyardd(t, binDir, targetVersion)

	echo := startRemoteNodeEchoServer(t)
	nodeID := pairRemoteNodeIntoStateDir(t, svc, hub, stateDir)
	writeRemoteNodeServiceReceipt(t, stateDir, "svc-llama", echo.pid, echo.startTicks, echo.port)
	t.Cleanup(func() { _ = hub.RevokeNode(nodeID) })

	oldPeer := startReleased0046V2Peer(t, stateDir, hub.Addr())
	waitUntil(t, 10*time.Second, 25*time.Millisecond, "released v0.0.46 Control v2 node online", func() bool {
		snap, snapErr := svc.Node(nodeID)
		return snapErr == nil && snap.Online && snap.ProtocolVersion == remote.ProtocolVersionV2 && snap.Record.CLIVersion == oldVersion
	})

	// 1. Studio UpgradeNode must turn v0.0.46's method_not_found into actionable cli_upgrade_unsupported.
	_, apiErr := svc.UpgradeNode(context.Background(), nodeID)
	wantManual := core.NodeManualInstallOnlyCommandForOS(targetVersion, runtime.GOOS)
	if apiErr == nil || apiErr.Code != "cli_upgrade_unsupported" || apiErr.Details["manual_command"] != wantManual || apiErr.Details["state_dir_unknown"] != true || apiErr.Details["reason"] != "legacy_agent" {
		t.Fatalf("UpgradeNode(v0.0.46) = %+v, want cli_upgrade_unsupported with manual_command=%q, state_dir_unknown=true, reason=legacy_agent", apiErr, wantManual)
	}

	// 2. Running the target inferyardd (`inferyardd node connect`) supersedes v0.0.46 cleanly.
	newProc := startManagedSubprocess(t, nil, builtBin, "node", "connect", "--state-dir", stateDir)
	select {
	case <-oldPeer.done:
		if !oldPeer.superseded.Load() {
			t.Fatal("expected v0.0.46 peer to exit due to peer.superseded")
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for v0.0.46 peer to be superseded;\nnew inferyardd output:\n%s", newProc.out.String())
	}

	waitUntil(t, 10*time.Second, 25*time.Millisecond, "target inferyardd online on same node", func() bool {
		snap, snapErr := svc.Node(nodeID)
		return snapErr == nil && snap.Online && snap.ProtocolVersion == remote.ProtocolVersionV2 && snap.Record.CLIVersion == targetVersion
	})

	if !echo.isAlive() {
		t.Fatalf("standalone echo service pid=%d ticks=%d did not survive manual transition", echo.pid, echo.startTicks)
	}
	peer, ok := hub.Peer(nodeID)
	if !ok || !peer.Connected() {
		t.Fatal("expected target inferyardd peer to be connected on Hub")
	}
	v2Peer, isV2 := peer.(remote.ControlV2Peer)
	if !isV2 || v2Peer.ProtocolVersion() != remote.ProtocolVersionV2 || v2Peer.Info().CLIVersion != targetVersion {
		t.Fatalf("unexpected upgraded peer: %T ver=%q", peer, peer.Info().CLIVersion)
	}
	verifyV2AdoptedPingAndServices(t, v2Peer, "svc-llama", echo.pid, echo.startTicks)

	tun, tunErr := svc.OpenNodeTunnel(context.Background(), remote.OpenTunnelRequest{
		NodeID: nodeID, ServiceID: "svc-llama", RemotePort: echo.port,
	})
	if tunErr != nil {
		t.Fatalf("OpenNodeTunnel after manual transition: %+v", tunErr)
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial post-transition tunnel: %v", err)
	}
	defer func() { _ = conn.Close() }()
	assertRemoteNodeEcho(t, conn, []byte("post-v0046-manual-transition"))
}

func TestRemoteNodeV2RevokeDisconnectsAgentAndKeepsServiceAlive(t *testing.T) {
	const targetVersion = "1.2.4"
	prevVersion := core.Version
	core.Version = targetVersion
	t.Cleanup(func() { core.Version = prevVersion })

	_, svc, hub, _, _ := setupLoopbackHub(t, targetVersion)
	root := evalPath(t.TempDir())
	stateDir := filepath.Join(root, "node-state")
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	builtBin := buildRealInferyardd(t, binDir, targetVersion)

	echo := startRemoteNodeEchoServer(t)
	nodeID := pairRemoteNodeIntoStateDir(t, svc, hub, stateDir)
	writeRemoteNodeServiceReceipt(t, stateDir, "svc-llama", echo.pid, echo.startTicks, echo.port)

	agentProc := startManagedSubprocess(t, nil, builtBin, "node", "connect", "--state-dir", stateDir)
	waitNodeOnline(t, svc, nodeID, agentProc.out)

	peer, ok := hub.Peer(nodeID)
	if !ok {
		t.Fatalf("compiled inferyardd did not register on Hub;\noutput:\n%s", agentProc.out.String())
	}
	if v2Peer, isV2 := peer.(remote.ControlV2Peer); !isV2 || v2Peer.ProtocolVersion() != remote.ProtocolVersionV2 {
		t.Fatalf("expected ControlV2Peer v2, got %T", peer)
	}
	verifyV2AdoptedPingAndServices(t, peer, "svc-llama", echo.pid, echo.startTicks)

	tun, apiErr := svc.OpenNodeTunnel(context.Background(), remote.OpenTunnelRequest{
		NodeID: nodeID, ServiceID: "svc-llama", RemotePort: echo.port,
	})
	if apiErr != nil {
		t.Fatalf("OpenNodeTunnel: %+v", apiErr)
	}
	revokeConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial revokeConn before revoke: %v", err)
	}
	defer func() { _ = revokeConn.Close() }()
	assertRemoteNodeEcho(t, revokeConn, []byte("before-revoke-via-real-v2"))

	if apiErr := svc.RemoveNodeWithOptions(nodeID, core.NodeRemoveOptions{}); apiErr != nil {
		t.Fatalf("RemoveNodeWithOptions: %+v", apiErr)
	}
	waitUntil(t, 5*time.Second, 25*time.Millisecond, "revoked v2 peer disconnected", func() bool {
		_, online := hub.Peer(nodeID)
		return !online
	})
	for _, info := range hub.Tunnels() {
		if info.NodeID == nodeID {
			t.Fatalf("expected active tunnel torn down after revoke, still found: %+v", info)
		}
	}
	_ = revokeConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, readErr := revokeConn.Read(make([]byte, 16))
	var netErr net.Error
	if readErr == nil || n > 0 || (errors.As(readErr, &netErr) && netErr.Timeout()) {
		t.Fatalf("expected revokeConn closed after RevokeNode (non-timeout), got n=%d err=%v", n, readErr)
	}
	if dialConn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 500*time.Millisecond); dialErr == nil {
		_ = dialConn.Close()
		t.Fatalf("expected tunnel port %d closed after RevokeNode", tun.LocalPort)
	}

	// Direct v2 reconnect with revoked credentials must be rejected without re-registering the peer.
	creds, err := remotenode.LoadCredentials(stateDir)
	if err != nil {
		t.Fatalf("LoadCredentials: %v", err)
	}
	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelDial()
	conn, dialErr := remote.DialControlV2(dialCtx, hub.Addr(), creds.TLSConfig)
	if dialErr == nil {
		defer func() { _ = conn.Close() }()
		helloData, _ := json.Marshal(remote.ControlV2Hello{
			NodePeerInfo:    remote.NodePeerInfo{NodeID: nodeID},
			ProtocolVersion: remote.ProtocolVersionV2,
		})
		_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{Type: remote.ControlV2FrameHello, Data: helloData})
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, readErr := remote.ReadControlV2Frame(conn)
		var reconnNetErr net.Error
		if readErr == nil || (errors.As(readErr, &reconnNetErr) && reconnNetErr.Timeout()) {
			t.Fatalf("expected revoked v2 reconnect closed (non-timeout), got err=%v", readErr)
		}
	}
	if _, online := hub.Peer(nodeID); online {
		t.Fatal("revoked node unexpectedly re-registered on Hub")
	}
	if !echo.isAlive() {
		t.Fatal("standalone echo server must remain alive after node revocation")
	}
}
