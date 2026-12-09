package e2e

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
)

func TestStageCRealCrossProcessMigrationLoop(t *testing.T) {
	allowParallel(t)
	const targetVersion = "1.2.4"
	h := setupStageCHarness(t, targetVersion, false)

	if _, apiErr := h.svc.RenameNode(h.nodeID, "Real Stage C Node"); apiErr != nil {
		t.Fatalf("RenameNode: %+v", apiErr)
	}
	if _, devErr := h.svc.RefreshNodeDevice(context.Background(), h.nodeID); devErr != nil {
		t.Fatalf("RefreshNodeDevice before migration: %+v", devErr)
	}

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
	preClosed := false
	closePre := func() {
		if !preClosed {
			preClosed = true
			_ = preConn.Close()
		}
	}
	t.Cleanup(closePre)
	assertStageCEcho(t, preConn, []byte("pre-migration-python-v1-echo"))

	res, apiErr := h.svc.MigrateNodeRuntime(context.Background(), h.nodeID, core.NodeRuntimeMigrationRequest{
		TargetVersion:      targetVersion,
		EnableAutostart:    true,
		ExpectedServiceIDs: []string{"svc-llama"},
	})
	if apiErr != nil {
		t.Fatalf("MigrateNodeRuntime failed: %+v\nv1 agent:\n%s", apiErr, h.v1Agent.out.String())
	}

	// 1. Verify committed migration result, preserved display name, and live adopted service identity.
	if res.State != remote.MigrationStateCommitted || res.PreservedDisplayName != "Real Stage C Node" {
		t.Fatalf("unexpected migration result: %+v", res)
	}
	adoptedOK := false
	for _, svcInfo := range res.AdoptedServices {
		if svcInfo.ServiceID == "svc-llama" && svcInfo.PID == h.echo.pid && svcInfo.StartTicks == h.echo.startTicks {
			adoptedOK = true
		}
	}
	if !adoptedOK {
		t.Fatalf("expected adopted svc-llama pid=%d ticks=%d, got %+v", h.echo.pid, h.echo.startTicks, res.AdoptedServices)
	}

	// 2. Standalone TCP server process kept exact same PID & StartTicks.
	if !h.echo.isAlive() {
		t.Fatalf("standalone echo server pid=%d ticks=%d did not stay alive across migration", h.echo.pid, h.echo.startTicks)
	}

	// 3. Wait for Go inferyardd to commit migration.json and Python v1 to enter committed-drain mode,
	// then verify BOTH preConn (opened before migration) and brand-new postConn on tun.LocalPort pass echo bytes.
	waitUntil(t, 5*time.Second, 25*time.Millisecond, "migration.json committed", func() bool {
		return readMigrationJSON(t, h.stateDir)["state"] == "committed"
	})
	waitUntil(t, 5*time.Second, 25*time.Millisecond, "v1 agent entered committed migration drain", func() bool {
		return strings.Contains(h.v1Agent.out.String(), "runtime migration committed")
	})
	assertStageCEcho(t, preConn, []byte("post-commit-existing-preconn-stream"))
	postConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial postConn on tun.LocalPort=%d: %v", tun.LocalPort, err)
	}
	defer func() { _ = postConn.Close() }()
	assertStageCEcho(t, postConn, []byte("post-commit-new-v2-stream"))

	// Close preConn so Python transitional agent finishes draining its pre-migration stream and exits cleanly.
	closePre()

	// 4. Transitional v1 agent exited cleanly (exit code 0, stop_services=False).
	if exitErr := h.v1Agent.waitExited(t, 10*time.Second); exitErr != nil {
		t.Fatalf("expected transitional v1 agent clean exit, got %v\noutput:\n%s", exitErr, h.v1Agent.out.String())
	}
	if !h.echo.isAlive() {
		t.Fatal("standalone echo server died when Python transitional agent exited")
	}
	assertStageCEcho(t, postConn, []byte("post-python-exit-served-purely-by-go-v2"))

	// 5. <customStateDir>/migration.json shows state=="committed" and state_dir==<customStateDir>.
	migDoc := readMigrationJSON(t, h.stateDir)
	if migDoc["state"] != "committed" || migDoc["state_dir"] != h.stateDir || migDoc["migration_id"] != res.MigrationID {
		t.Fatalf("unexpected committed migration.json: %+v", migDoc)
	}
	migratedPID, migratedTicks := migrationCandidateIdentity(t, migDoc)
	if same, err := (proctree.Ops{}).SameProcess(proctree.Identity{PID: migratedPID, StartTicks: migratedTicks}); err != nil || !same {
		t.Fatalf("migrated inferyardd pid=%d ticks=%d not alive: same=%v err=%v", migratedPID, migratedTicks, same, err)
	}

	// 6. Local RenameNode display name persists in memory AND on disk in nodes.json.
	waitUntil(t, 5*time.Second, 25*time.Millisecond, "v2 node metadata synced", func() bool {
		snap, snapErr := h.svc.Node(h.nodeID)
		return snapErr == nil && snap.Online && snap.Record.CLIVersion == targetVersion
	})
	if probe, probeErr := h.svc.ProbeNode(context.Background(), h.nodeID); probeErr != nil || !probe.Online {
		t.Fatalf("ProbeNode on migrated v2 node failed: probe=%+v err=%+v", probe, probeErr)
	}
	if dev, devErr := h.svc.RefreshNodeDevice(context.Background(), h.nodeID); devErr != nil || len(dev.Snapshot) == 0 {
		t.Fatalf("RefreshNodeDevice on migrated Go v2 peer failed: dev=%+v err=%+v", dev, devErr)
	}
	if runtime.GOOS == "darwin" {
		assertRecordedAutostartCommands(t, h.autostartDir, "plutil", "/bin/sh -c trap '' TERM HUP; launchctl bootout")
	}
	snap, snapErr := h.svc.Node(h.nodeID)
	if snapErr != nil || snap.Record.DisplayName != "Real Stage C Node" {
		t.Fatalf("DisplayName not preserved in memory: snap=%+v err=%+v", snap, snapErr)
	}
	if stored := readStoredNodeDisplayName(t, h.settingsPath, h.nodeID); stored != "Real Stage C Node" {
		t.Fatalf("DisplayName not preserved in nodes.json: got %q", stored)
	}

	// 7. Stale v1 INFERYARD_CONTROL 1 reconnect with same mTLS cert is fenced out and leaves Go v2 peer intact.
	activeV2, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("expected active v2 peer before fencing check")
	}
	if _, isV2 := activeV2.(remote.ControlV2Peer); !isV2 {
		t.Fatalf("expected active ControlV2Peer, got %T", activeV2)
	}
	assertStaleV1Fenced(t, h.stateDir, h.hub.Addr(), h.nodeID)
	afterFencePeer, ok := h.hub.Peer(h.nodeID)
	if !ok || afterFencePeer != activeV2 {
		t.Fatalf("stale v1 reconnect displaced active v2 peer: ok=%v same=%v", ok, afterFencePeer == activeV2)
	}
	verifyV2AdoptedPingAndServices(t, afterFencePeer, "svc-llama", h.echo.pid, h.echo.startTicks)

	// 8. Inspect updated autostart manifest, stop migrated inferyardd, relaunch directly from manifest command.
	manifestArgv, manifestRaw := parseAutostartCommand(t, h.autostartDir)
	stagedBin := filepath.Join(h.stateDir, "runtime", targetVersion, inferyarddBinName())
	wantArgv := []string{stagedBin, "node", "connect", "--state-dir", h.stateDir}
	if !slices.Equal(manifestArgv, wantArgv) {
		t.Fatalf("autostart manifest argv = %v, want %v\nraw:\n%s", manifestArgv, wantArgv, manifestRaw)
	}
	homeDir, _ := os.UserHomeDir()
	defaultStateDir := filepath.Join(homeDir, ".inferyard", "node")
	if strings.Contains(manifestRaw, "~/.inferyard/node") || (homeDir != "" && strings.Contains(manifestRaw, defaultStateDir)) {
		t.Fatalf("autostart manifest leaked default state dir:\n%s", manifestRaw)
	}

	_ = postConn.Close()
	stopVerifiedProcess(t, migratedPID, migratedTicks)
	cleanupAgentPIDFile(h.stateDir)
	waitNodeOffline(t, h.svc, h.nodeID)

	relaunched := startStageCManifestProc(t, manifestArgv)
	waitNodeOnline(t, h.svc, h.nodeID, relaunched.out)
	relaunchedPeer, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("relaunched inferyardd did not register on Hub")
	}
	if v2Peer, isV2 := relaunchedPeer.(remote.ControlV2Peer); !isV2 || v2Peer.ProtocolVersion() != remote.ProtocolVersionV2 {
		t.Fatalf("expected ControlV2Peer after autostart relaunch, got %T", relaunchedPeer)
	}
	verifyV2AdoptedPingAndServices(t, relaunchedPeer, "svc-llama", h.echo.pid, h.echo.startTicks)

	// 9. RemoveNodeWithOptions (RevokeNode) disconnects Go inferyardd and tears down active tunnel.
	revokeConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial revokeConn before revoke: %v", err)
	}
	defer func() { _ = revokeConn.Close() }()
	assertStageCEcho(t, revokeConn, []byte("before-revoke-via-relaunched-v2"))

	if apiErr := h.svc.RemoveNodeWithOptions(h.nodeID, core.NodeRemoveOptions{}); apiErr != nil {
		t.Fatalf("RemoveNodeWithOptions: %+v", apiErr)
	}
	waitUntil(t, 5*time.Second, 25*time.Millisecond, "revoked v2 peer disconnected", func() bool {
		_, online := h.hub.Peer(h.nodeID)
		return !online
	})
	for _, info := range h.hub.Tunnels() {
		if info.NodeID == h.nodeID {
			t.Fatalf("expected active tunnel torn down after revoke, still found: %+v", info)
		}
	}
	_ = revokeConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, readErr := revokeConn.Read(make([]byte, 16)); readErr == nil || n > 0 {
		t.Fatalf("expected revokeConn closed after RevokeNode, got n=%d err=%v", n, readErr)
	}
	if dialConn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 500*time.Millisecond); dialErr == nil {
		_ = dialConn.Close()
		t.Fatalf("expected tunnel port %d closed after RevokeNode", tun.LocalPort)
	}
	if !h.echo.isAlive() {
		t.Fatal("standalone echo server must remain alive after node revocation")
	}
}

func TestStageCRealAutostartSwitchFailureRollsBack(t *testing.T) {
	allowParallel(t)
	const targetVersion = "1.2.4"
	h := setupStageCHarness(t, targetVersion, true)

	origManifest, err := os.ReadFile(autostartManifestPath(h.autostartDir))
	if err != nil {
		t.Fatalf("read initial isolated autostart manifest: %v", err)
	}
	origMarker, err := os.ReadFile(filepath.Join(h.stateDir, "autostart.json"))
	if err != nil {
		t.Fatalf("read initial autostart.json: %v", err)
	}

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
	assertStageCEcho(t, preConn, []byte("before-failed-switch-v1"))

	const migID = "mig-real-switch-fail"
	_, apiErr = h.svc.MigrateNodeRuntime(context.Background(), h.nodeID, core.NodeRuntimeMigrationRequest{
		MigrationID:        migID,
		TargetVersion:      targetVersion,
		EnableAutostart:    true,
		ExpectedServiceIDs: []string{"svc-llama"},
	})

	// 1. MigrateNodeRuntime returns autostart_switch_failed.
	if apiErr == nil || apiErr.Code != "autostart_switch_failed" {
		t.Fatalf("expected autostart_switch_failed, got %+v\nv1 agent:\n%s", apiErr, h.v1Agent.out.String())
	}

	// 2. Isolated autostart manifest (and marker) restored byte-for-byte to original Python content.
	restoredManifest, err := os.ReadFile(autostartManifestPath(h.autostartDir))
	if err != nil {
		t.Fatalf("read restored autostart manifest: %v", err)
	}
	if !bytes.Equal(restoredManifest, origManifest) {
		t.Fatalf("autostart manifest was not restored byte-for-byte:\ngot:\n%s\nwant:\n%s", string(restoredManifest), string(origManifest))
	}
	restoredMarker, err := os.ReadFile(filepath.Join(h.stateDir, "autostart.json"))
	if err != nil {
		t.Fatalf("read restored autostart.json: %v", err)
	}
	if !bytes.Equal(restoredMarker, origMarker) {
		t.Fatalf("autostart.json marker was not restored byte-for-byte:\ngot:\n%s\nwant:\n%s", string(restoredMarker), string(origMarker))
	}

	// 3 & 4. migration.json shows state=="rolled_back" and candidate inferyardd subprocess is terminated (no zombie).
	migDoc := readMigrationJSON(t, h.stateDir)
	if migDoc["state"] != "rolled_back" || migDoc["reason"] != "autostart_switch_failed" {
		t.Fatalf("unexpected rolled-back migration.json: %+v", migDoc)
	}
	candPID, candTicks := migrationCandidateIdentity(t, migDoc)
	waitUntil(t, 5*time.Second, 25*time.Millisecond, "candidate inferyardd terminated", func() bool {
		same, checkErr := (proctree.Ops{}).SameProcess(proctree.Identity{PID: candPID, StartTicks: candTicks})
		return checkErr != nil || !same
	})
	if runtime.GOOS != "windows" {
		waitUntil(t, 3*time.Second, 25*time.Millisecond, fmt.Sprintf("candidate pid=%d reaped (no zombie)", candPID), func() bool {
			out, psErr := exec.Command("ps", "-p", strconv.FormatInt(candPID, 10), "-o", "state=").Output()
			return psErr != nil || strings.TrimSpace(string(out)) == ""
		})
	}
	if st, ok := h.migHub.MigrationStatus(migID); !ok || (st.State != remote.MigrationStateAborted && st.State != remote.MigrationStateFailed) {
		t.Fatalf("expected Hub MigrationStatus aborted/failed, got ok=%v st=%+v", ok, st)
	}

	// 5. Standalone TCP server kept exact same PID & StartTicks.
	if !h.echo.isAlive() {
		t.Fatalf("standalone echo server pid=%d ticks=%d died during rollback", h.echo.pid, h.echo.startTicks)
	}

	// 6. Real Python v1 agent stays online & responsive (ProbeNode succeeds, existing nodeTunnel keeps echoing).
	if active, ok := h.hub.Peer(h.nodeID); !ok || !active.Connected() {
		t.Fatalf("Python v1 peer not online after rollback: ok=%v", ok)
	} else if _, isV2 := active.(remote.ControlV2Peer); isV2 {
		t.Fatal("v2 candidate unexpectedly promoted after autostart switch failure")
	}
	if probe, probeErr := h.svc.ProbeNode(context.Background(), h.nodeID); probeErr != nil || !probe.Online {
		t.Fatalf("ProbeNode failed after rollback: probe=%+v err=%+v", probe, probeErr)
	}
	assertStageCEcho(t, preConn, []byte("after-rollback-existing-v1-tunnel"))
	afterConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tun.LocalPort), 5*time.Second)
	if err != nil {
		t.Fatalf("dial fresh tunnel conn after rollback: %v", err)
	}
	defer func() { _ = afterConn.Close() }()
	assertStageCEcho(t, afterConn, []byte("after-rollback-new-v1-tunnel"))
}
