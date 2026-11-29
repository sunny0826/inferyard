package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestManualDeviceRefreshCanFinishDuringConnectionSync(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hub := newMockRemoteHub()
	svc, _ := newNodeTestService(t, hub)
	peer := newMockNodePeer("node-a", "linux/amd64")
	entered, release := make(chan struct{}), make(chan struct{})
	var checks atomic.Int32
	peer.beforeCall = func(ctx context.Context, method string) error {
		if method != remote.MethodNodeDeviceCheck || checks.Add(1) != 1 {
			return nil
		}
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	hub.mu.Lock()
	hub.peers[peer.NodeID()] = peer
	hub.mu.Unlock()
	if _, err := svc.nodes.registerCredentials(remote.PairedNodeCredentials{NodeID: peer.NodeID()}); err != nil {
		t.Fatal(err)
	}
	done := make(chan *ApiError, 1)
	go func() {
		_, err := svc.nodes.refreshNodeDevice(ctx, peer.NodeID(), false)
		done <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("background check did not start")
	}
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"gpu":"new"}`))
	if _, err := svc.RefreshNodeDevice(ctx, peer.NodeID()); err != nil {
		t.Fatalf("manual device refresh failed: %v", err)
	}
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"gpu":"old"}`))
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	snapshot, _ := svc.Node(peer.NodeID())
	records, _, err := loadNodeStore(svc.nodes.storePath)
	if err != nil || !strings.Contains(string(snapshot.DeviceSnapshot.Snapshot), "new") ||
		!strings.Contains(string(records[peer.NodeID()].CachedDeviceSnapshot), "new") {
		t.Fatalf("older connection sync replaced newer device data: %+v, %v", snapshot.DeviceSnapshot, err)
	}
}

func waitForRemoteNodeState(t *testing.T, svc *Service, nodeID string, ready func(NodeSnapshot) bool) NodeSnapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snapshot, apiErr := svc.Node(nodeID)
		if apiErr == nil && ready(snapshot) {
			return snapshot
		}
		time.Sleep(10 * time.Millisecond)
	}
	snapshot, _ := svc.Node(nodeID)
	t.Fatalf("remote state was not synchronized: %+v", snapshot)
	return NodeSnapshot{}
}

func TestReconnectSyncClearsOrphanedInFlightDownloads(t *testing.T) {
	hub := newMockRemoteHub()
	svc, _ := newNodeTestService(t, hub)
	peer := newMockNodePeer("node-a", "linux/amd64")
	hub.mu.Lock()
	hub.peers[peer.NodeID()] = peer
	hub.mu.Unlock()
	if _, err := svc.nodes.registerCredentials(remote.PairedNodeCredentials{NodeID: peer.NodeID()}); err != nil {
		t.Fatal(err)
	}
	svc.nodes.updateNodeDownload(peer.NodeID(), RemoteDownloadTask{TaskID: "stale-dl", Title: "Model", State: "downloading"})
	svc.nodes.updateNodeDownload(peer.NodeID(), RemoteDownloadTask{TaskID: "done-dl", Title: "Done", State: "done"})

	setNodeResponse(peer, remote.MethodNodeDownloadList, map[string]any{"downloads": []any{}})
	svc.nodes.syncNodeDownloads(context.Background(), peer.NodeID())

	snap, apiErr := svc.Node(peer.NodeID())
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if len(snap.Downloads) != 1 || snap.Downloads[0].TaskID != "done-dl" {
		t.Fatalf("expected orphaned in-flight download cleared while keeping terminal task, got %+v", snap.Downloads)
	}
}

func TestShutdownWaitsForPostDownloadAssetRefresh(t *testing.T) {
	hub := newMockRemoteHub()
	svc, _ := newNodeTestService(t, hub)
	peer := newMockNodePeer("node-dl-shutdown", "linux/amd64")
	entered, release := make(chan struct{}), make(chan struct{})
	var scanFinished atomic.Bool
	var scans atomic.Int32
	peer.beforeCall = func(_ context.Context, method string) error {
		if method != remote.MethodNodeAssetsScan || scans.Add(1) != 1 {
			return nil
		}
		close(entered)
		<-release
		scanFinished.Store(true)
		return nil
	}
	hub.mu.Lock()
	hub.peers[peer.NodeID()] = peer
	hub.mu.Unlock()
	if _, err := svc.nodes.registerCredentials(remote.PairedNodeCredentials{NodeID: peer.NodeID()}); err != nil {
		t.Fatal(err)
	}
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(`{"models":[],"engines":[]}`))
	svc.nodes.updateNodeDownload(peer.NodeID(), RemoteDownloadTask{TaskID: "dl-1", Title: "Model", State: "done"})

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("post-download asset refresh did not start")
	}

	shutdownReturned := make(chan error, 1)
	go func() {
		shutdownReturned <- svc.Shutdown(context.Background())
	}()

	select {
	case err := <-shutdownReturned:
		t.Fatalf("Shutdown returned before in-flight node asset refresh finished: %v", err)
	case <-time.After(40 * time.Millisecond):
	}

	close(release)
	select {
	case err := <-shutdownReturned:
		if err != nil {
			t.Fatalf("Shutdown returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown did not complete after releasing refresh")
	}
	if !scanFinished.Load() {
		t.Fatal("expected post-download scan to finish before Shutdown returned")
	}
}

func TestProbeNodeKeepsLegacyAgentOnlineOnMethodNotFound(t *testing.T) {
	hub := newMockRemoteHub()
	svc, _ := newNodeTestService(t, hub)
	peer := newMockNodePeer("node-legacy", "linux/amd64")
	peer.errors[remote.MethodNodePing] = &remote.RPCError{Code: "method_not_found", Message: "node.ping"}
	hub.mu.Lock()
	hub.peers[peer.NodeID()] = peer
	hub.mu.Unlock()
	if _, err := svc.nodes.registerCredentials(remote.PairedNodeCredentials{NodeID: peer.NodeID()}); err != nil {
		t.Fatal(err)
	}
	result, apiErr := svc.ProbeNode(context.Background(), peer.NodeID())
	if apiErr != nil || !result.Online || result.LatencyMS == nil {
		t.Fatalf("legacy agent returning method_not_found on node.ping should remain online: res=%+v err=%v", result, apiErr)
	}
	snap, _ := svc.Node(peer.NodeID())
	if !snap.Online {
		t.Fatalf("node snapshot marked legacy online peer as offline: %+v", snap)
	}
}

func TestProbeNodeLimitsPingTimeoutWithoutBoundingAssetScan(t *testing.T) {
	hub := newMockRemoteHub()
	svc, _ := newNodeTestService(t, hub)
	peer := newMockNodePeer("node-slow-scan", "linux/amd64")
	var pingHasDeadline, scanHasDeadline bool
	peer.beforeCall = func(ctx context.Context, method string) error {
		_, hasDeadline := ctx.Deadline()
		if method == remote.MethodNodePing {
			pingHasDeadline = hasDeadline
		}
		if method == remote.MethodNodeAssetsScan {
			scanHasDeadline = hasDeadline
		}
		return nil
	}
	hub.mu.Lock()
	hub.peers[peer.NodeID()] = peer
	hub.mu.Unlock()
	if _, err := svc.nodes.registerCredentials(remote.PairedNodeCredentials{NodeID: peer.NodeID()}); err != nil {
		t.Fatal(err)
	}
	res, apiErr := svc.ProbeNode(context.Background(), peer.NodeID())
	if apiErr != nil || !res.Online {
		t.Fatalf("probe failed: res=%+v err=%v", res, apiErr)
	}
	if !pingHasDeadline || scanHasDeadline {
		t.Fatalf("expected 5s deadline only on ping, got pingHasDeadline=%v scanHasDeadline=%v", pingHasDeadline, scanHasDeadline)
	}
}
