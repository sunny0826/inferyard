package remotenode

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

func writeStagedMigrationJSON(t *testing.T, stateDir, migID string) {
	t.Helper()
	doc := map[string]any{
		"migration_id":   migID,
		"state":          "candidate_started",
		"target_version": "0.0.45",
		"staged_binary":  "/tmp/runtime/0.0.45/inferyardd",
		"state_dir":      stateDir,
		"autostart_snapshot": map[string]any{
			"mode":      "launchd",
			"installed": true,
		},
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("marshal migration.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, MigrationFileName), append(raw, '\n'), 0o600); err != nil {
		t.Fatalf("write migration.json: %v", err)
	}
}

func readMigrationDoc(t *testing.T, stateDir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDir, MigrationFileName))
	if err != nil {
		t.Fatalf("read migration.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode migration.json: %v", err)
	}
	return doc
}

func waitCandidateReady(t *testing.T, migHub remote.MigrationHub, migID string) remote.CandidateInfo {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		info, err := migHub.CandidateReady(ctx, migID)
		cancel()
		if err == nil {
			return info
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for CandidateReady(%q)", migID)
	return remote.CandidateInfo{}
}

func TestCandidateMigrationCommitAndTunnelContinuity(t *testing.T) {
	h := startPairedHubHarness(t)
	echoProc := startStandaloneEchoProc(t)
	writePythonServiceReceipt(t, h.stateDir, "svc-echo", echoProc.pid, echoProc.startTicks, echoProc.port, "running")

	v1 := startMockV1Peer(t, h, echoProc.port)
	tunInfo, err := h.hub.OpenTunnel(context.Background(), remote.OpenTunnelRequest{
		NodeID:     h.nodeID,
		ServiceID:  "svc-echo",
		RemotePort: echoProc.port,
	})
	if err != nil {
		t.Fatalf("OpenTunnel on v1: %v", err)
	}
	t.Cleanup(func() { _ = h.hub.CloseTunnel(tunInfo.TunnelID) })
	waitHubEvent(t, h.events, remote.HubEventTunnelOpened)

	preConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tunInfo.LocalPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial pre-commit tunnel: %v", err)
	}
	defer func() { _ = preConn.Close() }()
	assertEchoRoundTrip(t, preConn, []byte("pre-commit-v1-traffic"))

	const migID = "mig-c2-commit-1"
	writeStagedMigrationJSON(t, h.stateDir, migID)

	committedCh := make(chan string, 1)
	agent, err := NewAgent(AgentOptions{
		StateDir:       h.stateDir,
		MigrationID:    migID,
		ProbeTimeout:   10 * time.Second,
		CLIVersion:     "0.0.45",
		InitialBackoff: 20 * time.Millisecond,
		OnCommitted:    func(id string) { committedCh <- id },
	})
	if err != nil {
		t.Fatalf("NewAgent candidate: %v", err)
	}

	agentCtx, cancelAgent := context.WithCancel(context.Background())
	var agentErr error
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		agentErr = agent.Run(agentCtx)
	}()
	t.Cleanup(func() {
		cancelAgent()
		<-agentDone
	})

	candInfo := waitCandidateReady(t, h.migHub, migID)
	if !candInfo.Connected || !candInfo.Probed || len(candInfo.AdoptedServices) != 1 {
		t.Fatalf("unexpected CandidateReady info: %+v", candInfo)
	}
	if candInfo.AdoptedServices[0].ServiceID != "svc-echo" || candInfo.AdoptedServices[0].PID != echoProc.pid || candInfo.AdoptedServices[0].StartTicks != echoProc.startTicks {
		t.Fatalf("unexpected adopted service info: %+v", candInfo.AdoptedServices[0])
	}

	if err := h.migHub.CommitMigration(migID); err != nil {
		t.Fatalf("CommitMigration: %v", err)
	}
	select {
	case gotID := <-committedCh:
		if gotID != migID {
			t.Fatalf("OnCommitted got %q want %q", gotID, migID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for candidate commit transition")
	}

	// Verify migration.json atomically updated to committed while preserving staged fields.
	doc := readMigrationDoc(t, h.stateDir)
	if doc["state"] != "committed" || doc["target_version"] != "0.0.45" || doc["staged_binary"] != "/tmp/runtime/0.0.45/inferyardd" {
		t.Fatalf("unexpected committed migration.json: %+v", doc)
	}
	if _, ok := doc["committed_at"].(string); !ok || int(doc["candidate_pid"].(float64)) != os.Getpid() {
		t.Fatalf("missing committed_at or wrong candidate_pid: %+v", doc)
	}

	// Verify v1 disconnected, standalone process still alive, and active nodeTunnel keeps working over v2!
	select {
	case <-v1.done:
	case <-time.After(3 * time.Second):
		t.Fatal("expected old v1 peer to disconnect after commit")
	}
	if !echoProc.isAlive() {
		t.Fatal("standalone echo listener must remain alive across migration commit")
	}
	assertEchoRoundTrip(t, preConn, []byte("post-commit-existing-stream"))

	postConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tunInfo.LocalPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial post-commit tunnel: %v", err)
	}
	defer func() { _ = postConn.Close() }()
	assertEchoRoundTrip(t, postConn, []byte("post-commit-v2-stream"))

	peer, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("expected promoted v2 peer active on Hub")
	}
	var pingRes map[string]any
	if err := peer.Call(context.Background(), remote.MethodNodePing, map[string]any{}, &pingRes); err != nil {
		t.Fatalf("post-commit node.ping failed: %v", err)
	}
	if pingRes["ok"] != true {
		t.Fatalf("unexpected post-commit ping result: %+v", pingRes)
	}

	// Verify subsequent disconnect reconnects in direct mode (MigrationID cleared).
	_ = peer.Close()
	waitHubEvent(t, h.events, remote.HubEventPeerDisconnected)
	waitHubEvent(t, h.events, remote.HubEventPeerConnected)
	reconnected, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("expected committed agent to reconnect directly after disconnect")
	}
	var reconnPing map[string]any
	if err := reconnected.Call(context.Background(), remote.MethodNodePing, map[string]any{}, &reconnPing); err != nil || reconnPing["ok"] != true {
		t.Fatalf("reconnected node.ping failed: res=%+v err=%v", reconnPing, err)
	}

	cancelAgent()
	<-agentDone
	if agentErr != nil {
		t.Fatalf("committed agent graceful exit error: %v", agentErr)
	}
	if !echoProc.isAlive() {
		t.Fatal("standalone echo listener must survive agent shutdown")
	}
}

func TestCandidateMigrationAbortExitsNonZeroWithoutMutatingState(t *testing.T) {
	h := startPairedHubHarness(t)
	echoProc := startStandaloneEchoProc(t)
	writePythonServiceReceipt(t, h.stateDir, "svc-echo", echoProc.pid, echoProc.startTicks, echoProc.port, "running")
	_ = startMockV1Peer(t, h, echoProc.port)

	const migID = "mig-c2-abort-1"
	writeStagedMigrationJSON(t, h.stateDir, migID)

	agent, err := NewAgent(AgentOptions{
		StateDir:     h.stateDir,
		MigrationID:  migID,
		ProbeTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	agentDone := make(chan error, 1)
	go func() { agentDone <- agent.Run(context.Background()) }()

	_ = waitCandidateReady(t, h.migHub, migID)
	if err := h.migHub.AbortMigration(migID); err != nil {
		t.Fatalf("AbortMigration: %v", err)
	}
	select {
	case runErr := <-agentDone:
		if runErr == nil {
			t.Fatal("expected aborted candidate agent.Run to return non-nil error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for aborted candidate to exit")
	}

	doc := readMigrationDoc(t, h.stateDir)
	if doc["state"] != "candidate_started" {
		t.Fatalf("expected migration.json untouched after abort, got state=%v", doc["state"])
	}
	if !echoProc.isAlive() {
		t.Fatal("standalone echo listener must remain alive after candidate abort")
	}
}

func TestCandidateMigrationTimeoutExitsNonZeroWithoutMutatingState(t *testing.T) {
	h := startPairedHubHarness(t)
	echoProc := startStandaloneEchoProc(t)
	writePythonServiceReceipt(t, h.stateDir, "svc-echo", echoProc.pid, echoProc.startTicks, echoProc.port, "running")
	_ = startMockV1Peer(t, h, echoProc.port)

	const migID = "mig-c2-timeout-1"
	writeStagedMigrationJSON(t, h.stateDir, migID)

	agent, err := NewAgent(AgentOptions{
		StateDir:     h.stateDir,
		MigrationID:  migID,
		ProbeTimeout: 250 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	runErr := agent.Run(context.Background())
	if runErr == nil {
		t.Fatal("expected timed out candidate agent.Run to return non-nil error")
	}
	doc := readMigrationDoc(t, h.stateDir)
	if doc["state"] != "candidate_started" {
		t.Fatalf("expected migration.json untouched after timeout, got state=%v", doc["state"])
	}
	if !echoProc.isAlive() {
		t.Fatal("standalone echo listener must remain alive after candidate timeout")
	}
}
