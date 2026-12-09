package e2e

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

	echo := startStageCEchoServer(t)
	nodeID := pairStageCNodeIntoStateDir(t, svc, hub, stateDir)
	writeStageCServiceReceipt(t, stateDir, "svc-llama", echo.pid, echo.startTicks, echo.port)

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
	assertStageCEcho(t, preConn, []byte("pre-v2-upgrade-stream"))

	// Trigger Studio's official UpgradeNode entrypoint.
	record, apiErr := svc.UpgradeNode(context.Background(), nodeID)
	if apiErr != nil {
		t.Fatalf("UpgradeNode failed: %+v", apiErr)
	}
	if record.CLIVersion != targetVersion {
		t.Fatalf("UpgradeNode returned CLIVersion=%q, want %q", record.CLIVersion, targetVersion)
	}

	// Verify both pre-upgrade draining stream and brand-new post-upgrade stream work.
	assertStageCEcho(t, preConn, []byte("during-v2-upgrade-drain-stream"))
	postConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial postConn: %v", err)
	}
	defer func() { _ = postConn.Close() }()
	assertStageCEcho(t, postConn, []byte("post-v2-upgrade-new-stream"))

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
	assertStageCEcho(t, postConn, []byte("post-old-exit-new-inferyardd-stream"))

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

func startReleased0046V2Peer(t *testing.T, stateDir, hubAddr string, echo *stageCEchoProc) *simulatedV0046Peer {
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
		AdoptedServices: []remote.AdoptedServiceInfo{{
			ServiceID: "svc-llama", PID: echo.pid, StartTicks: echo.startTicks, Port: echo.port,
		}},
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

	echo := startStageCEchoServer(t)
	nodeID := pairStageCNodeIntoStateDir(t, svc, hub, stateDir)
	writeStageCServiceReceipt(t, stateDir, "svc-llama", echo.pid, echo.startTicks, echo.port)
	t.Cleanup(func() { _ = hub.RevokeNode(nodeID) })

	oldPeer := startReleased0046V2Peer(t, stateDir, hub.Addr(), echo)
	waitUntil(t, 10*time.Second, 25*time.Millisecond, "released v0.0.46 Control v2 node online", func() bool {
		snap, snapErr := svc.Node(nodeID)
		return snapErr == nil && snap.Online && snap.ProtocolVersion == remote.ProtocolVersionV2 && snap.Record.CLIVersion == oldVersion
	})

	// 1. Studio UpgradeNode must turn v0.0.46's method_not_found into actionable cli_upgrade_unsupported.
	_, apiErr := svc.UpgradeNode(context.Background(), nodeID)
	wantManual := fmt.Sprintf("uv tool install --python 3.15 --upgrade inferyard==%s", targetVersion)
	if apiErr == nil || apiErr.Code != "cli_upgrade_unsupported" || apiErr.Details["manual_command"] != wantManual || apiErr.Details["state_dir_unknown"] != true {
		t.Fatalf("UpgradeNode(v0.0.46) = %+v, want cli_upgrade_unsupported with manual_command=%q and state_dir_unknown=true", apiErr, wantManual)
	}

	// 2. Running the target inferyardd (as `inferyard agent run` does) supersedes v0.0.46 cleanly.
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
	assertStageCEcho(t, conn, []byte("post-v0046-manual-transition"))
}
