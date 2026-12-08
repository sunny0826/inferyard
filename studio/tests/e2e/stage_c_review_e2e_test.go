package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
)

func assertRecordedAutostartCommands(t *testing.T, autostartDir string, wantPrefixes ...string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(autostartDir, "commands.json"))
	if err != nil {
		t.Fatalf("read recorded autostart commands: %v", err)
	}
	var cmds [][]string
	if err := json.Unmarshal(raw, &cmds); err != nil {
		t.Fatalf("parse recorded autostart commands: %v", err)
	}
	joined := make([]string, 0, len(cmds))
	for _, cmd := range cmds {
		joined = append(joined, strings.Join(cmd, " "))
	}
	for _, want := range wantPrefixes {
		found := false
		for _, line := range joined {
			if strings.HasPrefix(line, want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected recorded autostart command starting with %q, got %v", want, joined)
		}
	}
}

func readStudioVersion(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "studio", "VERSION"))
	if err != nil {
		t.Fatalf("read studio/VERSION: %v", err)
	}
	return strings.TrimPrefix(strings.TrimSpace(string(raw)), "v")
}

func readAgentPID(t *testing.T, stateDir string) (int64, int64) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDir, "agent.pid"))
	if err != nil {
		t.Fatalf("read agent.pid: %v", err)
	}
	pid, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || pid <= 1 {
		t.Fatalf("invalid agent.pid content %q: %v", string(raw), err)
	}
	ticks, err := proctree.StartTicks(pid)
	if err != nil || ticks <= 0 {
		t.Fatalf("agent.pid=%d not alive: ticks=%d err=%v", pid, ticks, err)
	}
	return pid, ticks
}

func TestStageCRealUpgradeEntryDeviceRefreshAndManagedHandoff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX background_script managed handoff E2E")
	}
	targetVersion := readStudioVersion(t)
	prevVersion := core.Version
	core.Version = targetVersion
	t.Cleanup(func() { core.Version = prevVersion })

	h := setupStageCHarnessWithMode(t, targetVersion, false, "background_script")

	// Before Hop 2: CLI already matches Hub version, peer is v1, so NeedsRuntimeMigration must be true.
	waitUntil(t, 5*time.Second, 25*time.Millisecond, "v1 node ready for Hop 2", func() bool {
		snap, err := h.svc.Node(h.nodeID)
		return err == nil && snap.Online && snap.ProtocolVersion == remote.ProtocolVersion && snap.NeedsRuntimeMigration
	})

	tun, apiErr := h.svc.OpenNodeTunnel(context.Background(), remote.OpenTunnelRequest{
		NodeID: h.nodeID, ServiceID: "svc-llama", RemotePort: h.echo.port,
	})
	if apiErr != nil {
		t.Fatalf("OpenNodeTunnel: %+v", apiErr)
	}
	preConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial preConn: %v", err)
	}
	defer func() { _ = preConn.Close() }()
	assertStageCEcho(t, preConn, []byte("upgrade-entry-pre-hop2"))

	// Trigger Hop 2 strictly through Studio's official UpgradeNode entry.
	upgraded, upgradeErr := h.svc.UpgradeNode(context.Background(), h.nodeID)
	if upgradeErr != nil {
		t.Fatalf("UpgradeNode Hop 2 failed: %+v\npython agent:\n%s", upgradeErr, h.pyAgent.out.String())
	}
	if upgraded.NodeID != h.nodeID {
		t.Fatalf("unexpected upgraded record: %+v", upgraded)
	}
	candPeer, ok := h.hub.Peer(h.nodeID)
	if !ok || candPeer == nil {
		t.Fatal("expected committed candidate peer on Hub after UpgradeNode")
	}

	// Verify active stream stays alive until caller closes it, while new stream routes through Go v2.
	assertStageCEcho(t, preConn, []byte("upgrade-entry-still-alive-after-commit"))
	postConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial postConn: %v", err)
	}
	defer func() { _ = postConn.Close() }()
	assertStageCEcho(t, postConn, []byte("upgrade-entry-new-v2-stream"))

	// Close preConn so Python drains naturally and executes finalize_handoff -> start-agent.sh.
	_ = preConn.Close()
	if exitErr := h.pyAgent.waitExited(t, 10*time.Second); exitErr != nil {
		t.Fatalf("Python transitional agent exited with error: %v\noutput:\n%s", exitErr, h.pyAgent.out.String())
	}

	// Managed background_script handoff must have written agent.pid for the supervised Go inferyardd,
	// superseded the candidate peer cleanly, and kept the standalone echo server PID unchanged.
	waitUntil(t, 8*time.Second, 50*time.Millisecond, "managed start-agent.sh wrote live agent.pid", func() bool {
		raw, err := os.ReadFile(filepath.Join(h.stateDir, "agent.pid"))
		if err != nil {
			return false
		}
		pid, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil || pid <= 1 {
			return false
		}
		ticks, err := proctree.StartTicks(pid)
		return err == nil && ticks > 0
	})
	supervisedPID, supervisedTicks := readAgentPID(t, h.stateDir)
	migDoc := readMigrationJSON(t, h.stateDir)
	candPID, candTicks := migrationCandidateIdentity(t, migDoc)
	if supervisedPID == candPID {
		t.Fatalf("expected managed start-agent.sh to launch a fresh supervised inferyardd, got same candidate pid=%d", candPID)
	}
	waitUntil(t, 8*time.Second, 50*time.Millisecond, "supervised Go v2 peer superseded candidate on Hub", func() bool {
		curPeer, ok := h.hub.Peer(h.nodeID)
		if !ok || curPeer == nil || curPeer == candPeer || !curPeer.Connected() {
			return false
		}
		snap, err := h.svc.Node(h.nodeID)
		return err == nil && snap.Online && snap.ProtocolVersion == remote.ProtocolVersionV2 && !snap.NeedsRuntimeMigration
	})

	// Regression check (Round 2 #1): postConn opened through the candidate MUST continue streaming
	// after the managed Go inferyardd supersedes the candidate, while new streams route to managed v2.
	assertStageCEcho(t, postConn, []byte("same-v2-stream-after-managed-handoff"))
	managedConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial managedConn after handoff: %v", err)
	}
	defer func() { _ = managedConn.Close() }()
	assertStageCEcho(t, managedConn, []byte("new-stream-via-managed-v2"))

	// Once the pre-handoff candidate stream closes naturally, the superseded candidate exits cleanly.
	_ = postConn.Close()
	waitUntil(t, 8*time.Second, 50*time.Millisecond, "candidate inferyardd superseded and exited", func() bool {
		same, err := (proctree.Ops{}).SameProcess(proctree.Identity{PID: candPID, StartTicks: candTicks})
		return err != nil || !same
	})

	// Existing Studio node operations (RefreshNodeDevice) must succeed on the supervised Go v2 peer,
	// and calling UpgradeNode again must now report node_upgrade_not_needed.
	if dev, devErr := h.svc.RefreshNodeDevice(context.Background(), h.nodeID); devErr != nil || len(dev.Snapshot) == 0 {
		t.Fatalf("RefreshNodeDevice on supervised Go v2 peer failed: dev=%+v err=%+v", dev, devErr)
	}
	if _, againErr := h.svc.UpgradeNode(context.Background(), h.nodeID); againErr == nil || againErr.Code != "conflict" {
		t.Fatalf("expected conflict/node_upgrade_not_needed on already-v2 node, got %+v", againErr)
	}
	if !h.echo.isAlive() {
		t.Fatal("standalone echo server died after managed handoff")
	}

	// Re-running start-agent.sh while running is idempotent (keeps same supervised PID);
	// stopping supervised PID and re-running start-agent.sh cleanly boots Go inferyardd back online.
	scriptPath := filepath.Join(h.autostartDir, "start-agent.sh")
	if out, err := exec.Command(scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("idempotent start-agent.sh run failed: %v\n%s", err, string(out))
	}
	stillPID, stillTicks := readAgentPID(t, h.stateDir)
	if stillPID != supervisedPID || stillTicks != supervisedTicks {
		t.Fatalf("idempotent start-agent.sh replaced running inferyardd: got %d/%d want %d/%d", stillPID, stillTicks, supervisedPID, supervisedTicks)
	}

	stopVerifiedProcess(t, supervisedPID, supervisedTicks)
	waitNodeOffline(t, h.svc, h.nodeID)
	if out, err := exec.Command(scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("restart via start-agent.sh failed: %v\n%s", err, string(out))
	}
	waitUntil(t, 8*time.Second, 50*time.Millisecond, "restarted supervised Go v2 peer online", func() bool {
		snap, err := h.svc.Node(h.nodeID)
		return err == nil && snap.Online && snap.ProtocolVersion == remote.ProtocolVersionV2
	})
	if active, ok := h.hub.Peer(h.nodeID); !ok {
		t.Fatal("restarted supervised inferyardd not on Hub")
	} else {
		verifyV2AdoptedPingAndServices(t, active, "svc-llama", h.echo.pid, h.echo.startTicks)
	}
}
