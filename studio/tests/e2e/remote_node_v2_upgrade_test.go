package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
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
