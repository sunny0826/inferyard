package remotenode

import (
	"context"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

func TestPeerSupersededCleanExitWithoutReconnectFight(t *testing.T) {
	h := startPairedHubHarness(t)
	echoProc := startStandaloneEchoProc(t)
	writePythonServiceReceipt(t, h.stateDir, "svc-echo", echoProc.pid, echoProc.startTicks, echoProc.port, "running")
	_ = startMockV1Peer(t, h, echoProc.port)

	const migID = "mig-superseded-1"
	writeStagedMigrationJSON(t, h.stateDir, migID)

	committedCh := make(chan string, 1)
	candidateAgent, err := NewAgent(AgentOptions{
		StateDir:       h.stateDir,
		MigrationID:    migID,
		ProbeTimeout:   10 * time.Second,
		InitialBackoff: 15 * time.Millisecond,
		OnCommitted:    func(id string) { committedCh <- id },
	})
	if err != nil {
		t.Fatalf("NewAgent candidate: %v", err)
	}

	candCtx, cancelCand := context.WithCancel(context.Background())
	candDone := make(chan error, 1)
	go func() { candDone <- candidateAgent.Run(candCtx) }()
	t.Cleanup(func() { cancelCand() })

	_ = waitCandidateReady(t, h.migHub, migID)
	if err := h.migHub.CommitMigration(migID); err != nil {
		t.Fatalf("CommitMigration: %v", err)
	}
	select {
	case <-committedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for candidate commit")
	}

	// Start OS-managed direct inferyardd connecting for the same nodeID.
	directAgent, err := NewAgent(AgentOptions{
		StateDir:       h.stateDir,
		CLIVersion:     "0.0.45-managed",
		InitialBackoff: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent direct: %v", err)
	}
	directCtx, cancelDirect := context.WithCancel(context.Background())
	directDone := make(chan error, 1)
	go func() { directDone <- directAgent.Run(directCtx) }()
	t.Cleanup(func() { cancelDirect() })

	// Candidate must receive peer.superseded and exit nil cleanly without reconnect-fighting.
	select {
	case runErr := <-candDone:
		if runErr != nil {
			t.Fatalf("expected superseded candidate Agent.Run to exit nil, got %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for superseded candidate agent to exit")
	}

	waitDirectVersion(t, h.hub, h.nodeID, "0.0.45-managed")
	time.Sleep(200 * time.Millisecond)
	peer, ok := h.hub.Peer(h.nodeID)
	if !ok || !peer.Connected() {
		t.Fatal("expected OS-managed direct peer to remain stably connected")
	}
	var pingRes map[string]any
	if err := peer.Call(context.Background(), remote.MethodNodePing, map[string]any{}, &pingRes); err != nil {
		t.Fatalf("direct peer node.ping failed: %v", err)
	}
	if pingRes["cli_version"] != "0.0.45-managed" {
		t.Fatalf("expected OS-managed peer to hold control connection, got ping=%+v", pingRes)
	}

	// Verify direct-to-direct supersession also exits nil cleanly without fighting.
	replacementAgent, err := NewAgent(AgentOptions{
		StateDir:       h.stateDir,
		CLIVersion:     "0.0.46-managed",
		InitialBackoff: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent replacement: %v", err)
	}
	replCtx, cancelRepl := context.WithCancel(context.Background())
	replDone := make(chan struct{})
	go func() {
		defer close(replDone)
		_ = replacementAgent.Run(replCtx)
	}()
	t.Cleanup(func() {
		cancelRepl()
		<-replDone
	})

	select {
	case runErr := <-directDone:
		if runErr != nil {
			t.Fatalf("expected superseded direct Agent.Run to exit nil, got %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for superseded direct agent to exit")
	}
	waitDirectVersion(t, h.hub, h.nodeID, "0.0.46-managed")
}

func TestReceiptStoreDynamicRefreshAndAllowsTunnelPort(t *testing.T) {
	stateDir := t.TempDir()
	proc := startStandaloneEchoProc(t)
	store := NewReceiptStore(ReceiptStoreOptions{StateDir: stateDir})

	if len(store.ListServices()) != 0 || len(store.Refresh()) != 0 || store.AllowsTunnelPort(proc.port, "svc-dyn") {
		t.Fatal("expected empty ReceiptStore before receipt is written")
	}

	writePythonServiceReceipt(t, stateDir, "svc-dyn", proc.pid, proc.startTicks, proc.port, "running")
	if !store.AllowsTunnelPort(proc.port, "svc-dyn") {
		t.Fatal("expected AllowsTunnelPort to dynamically recognize newly written receipt.json")
	}
	services := store.Refresh()
	if len(services) != 1 || services[0].ServiceID != "svc-dyn" || services[0].Status != "running" {
		t.Fatalf("expected Refresh() to return newly written svc-dyn running, got %+v", services)
	}
}

func waitDirectVersion(t *testing.T, hub remote.Hub, nodeID, wantVersion string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if peer, ok := hub.Peer(nodeID); ok && peer.Connected() && peer.Info().CLIVersion == wantVersion {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for direct peer version %q", wantVersion)
}
