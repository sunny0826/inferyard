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

func TestShutdownWaitsForEventTriggeredDownloadAssetRefresh(t *testing.T) {
	hub := newMockRemoteHub()
	peer := newMockNodePeer("node-dl-event-shutdown", "linux/amd64")
	hub.peers[peer.NodeID()] = peer
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
	entered, release := make(chan struct{}), make(chan struct{})
	var gateScan, scanFinished, gatedOnce atomic.Bool
	peer.beforeCall = func(_ context.Context, method string) error {
		if method != remote.MethodNodeAssetsScan || !gateScan.Load() || !gatedOnce.CompareAndSwap(false, true) {
			return nil
		}
		close(entered)
		<-release
		scanFinished.Store(true)
		return nil
	}
	svc, _ := newNodeTestService(t, hub)

	gateScan.Store(true)
	hub.events <- remote.HubEvent{
		Type: remote.HubEventPeerEvent, NodeID: peer.NodeID(), EventName: remote.EventDownloadUpdated,
		Payload: json.RawMessage(`{"download":{"task_id":"ev-dl-1","kind":"model","title":"Model","state":"done"}}`),
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("event-triggered post-download asset refresh did not start")
	}

	shutdownReturned := make(chan error, 1)
	go func() { shutdownReturned <- svc.Shutdown(context.Background()) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		svc.nodes.mu.RLock()
		closing := svc.nodes.closed
		svc.nodes.mu.RUnlock()
		if closing {
			break
		}
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("Shutdown did not enter NodeManager.close")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case err := <-shutdownReturned:
		t.Fatalf("Shutdown returned before event-triggered asset refresh finished: %v", err)
	case <-time.After(20 * time.Millisecond):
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
		t.Fatal("expected event-triggered post-download scan to finish before Shutdown returned")
	}
}

func TestConnectionSyncHandsOffFollowUpScanForLiveDoneDuringInitialScan(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peer := newMockNodePeer("node-handoff", "windows/amd64")
	hub.peers[peer.NodeID()] = peer
	const scanV1 = `{"definition":"asset-scan.v1","models":[],"engines":[{"path":"C:\\ws\\engines\\llama-cpp-b8500\\llama-server.exe","family":"llama-cpp","version":"b8500","distribution":"b8500","install_mode":"binary","managed":true,"deletable":true,"modified_ns":1}],"model_requests_sent":0}`
	const scanV2 = `{"definition":"asset-scan.v1","models":[],"engines":[{"path":"C:\\ws\\engines\\llama-cpp-b9000\\llama-server.exe","family":"llama-cpp","version":"b9000","distribution":"b9000","install_mode":"binary","managed":true,"deletable":true,"modified_ns":2}],"model_requests_sent":0}`
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(scanV1))
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"disk_free_bytes":100}`))

	firstScanEntered, releaseFirstScan := make(chan struct{}), make(chan struct{})
	secondScanEntered, releaseSecondScan := make(chan struct{}), make(chan struct{})
	var scanNum atomic.Int32
	peer.beforeCall = func(callCtx context.Context, method string) error {
		if method != remote.MethodNodeAssetsScan {
			return nil
		}
		switch scanNum.Add(1) {
		case 1:
			close(firstScanEntered)
			select {
			case <-releaseFirstScan:
			case <-callCtx.Done():
				return callCtx.Err()
			}
		case 2:
			close(secondScanEntered)
			select {
			case <-releaseSecondScan:
			case <-callCtx.Done():
				return callCtx.Err()
			}
		}
		return nil
	}
	svc, err := New(ctx, Options{SettingsPath: t.TempDir() + "/settings.json", RemoteHub: hub})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Shutdown(ctx) })

	<-firstScanEntered
	hub.events <- remote.HubEvent{
		Type: remote.HubEventPeerEvent, NodeID: peer.NodeID(), EventName: remote.EventDownloadUpdated,
		Payload: json.RawMessage(`{"download":{"task_id":"live-after-scan-start","kind":"engine","title":"b9000","state":"done"}}`),
	}
	waitForRemoteNodeState(t, svc, peer.NodeID(), func(_ NodeSnapshot) bool {
		rt := svc.nodes.runtime(peer.NodeID())
		rt.mu.RLock()
		_, queued := rt.completingDownloads["live-after-scan-start"]
		rt.mu.RUnlock()
		return queued
	})
	// First scan finishes with scanV1; live-after-scan-start requires minScanSeq=2 so it must stay uncommitted.
	close(releaseFirstScan)
	<-secondScanEntered
	if midSnap, _ := svc.Node(peer.NodeID()); len(midSnap.Downloads) != 0 {
		close(releaseSecondScan)
		t.Fatalf("first scanV1 prematurely exposed live-after-scan-start: %+v", midSnap.Downloads)
	}
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(scanV2))
	close(releaseSecondScan)

	snap := waitForRemoteNodeState(t, svc, peer.NodeID(), func(s NodeSnapshot) bool {
		for _, dl := range s.Downloads {
			if dl.TaskID == "live-after-scan-start" && dl.State == "done" {
				return true
			}
		}
		return false
	})
	if engines := ProjectNodeRegistry(snap).Engines; len(engines) != 1 || engines[0].Name != "llama-cpp · b9000" {
		t.Fatalf("expected follow-up scan to apply scanV2 before committing done, got %+v", engines)
	}
	if gotScans := len(peer.methodCalls(remote.MethodNodeAssetsScan)); gotScans != 2 {
		t.Fatalf("expected initial scan + 1 follow-up scan (2 total), got %d", gotScans)
	}
}

func TestSameTickOlderAssetScanDoesNotOverwriteNewerSnapshot(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peer := newMockNodePeer("node-same-tick", "windows/amd64")
	hub.peers[peer.NodeID()] = peer
	const staleScan = `{"definition":"asset-scan.v1","models":[],"engines":[{"path":"C:\\ws\\engines\\llama-cpp-b8500\\llama-server.exe","family":"llama-cpp","version":"b8500","distribution":"b8500","install_mode":"binary","managed":true,"deletable":true,"modified_ns":1}],"model_requests_sent":0}`
	const freshScan = `{"definition":"asset-scan.v1","models":[],"engines":[{"path":"C:\\ws\\engines\\llama-cpp-b9000\\llama-server.exe","family":"llama-cpp","version":"b9000","distribution":"b9000","install_mode":"binary","managed":true,"deletable":true,"modified_ns":2}],"model_requests_sent":0}`
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(staleScan))

	olderEntered, releaseOlder := make(chan struct{}), make(chan struct{})
	var gateTick atomic.Bool
	var scanCall atomic.Int32
	peer.beforeCall = func(callCtx context.Context, method string) error {
		if method == remote.MethodNodeAssetsScan && gateTick.Load() && scanCall.Add(1) == 1 {
			close(olderEntered)
			select {
			case <-releaseOlder:
			case <-callCtx.Done():
				return callCtx.Err()
			}
		}
		return nil
	}
	svc, _ := newNodeTestService(t, hub)

	gateTick.Store(true)
	fixedTick := time.Now().UTC().Add(time.Hour)
	olderDone := make(chan struct{})
	go func() {
		_, _ = svc.nodes.refreshNodeAssetsAt(ctx, peer.NodeID(), false, fixedTick)
		close(olderDone)
	}()
	<-olderEntered

	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(freshScan))
	if _, err := svc.nodes.refreshNodeAssetsAt(ctx, peer.NodeID(), true, fixedTick); err != nil {
		close(releaseOlder)
		t.Fatalf("newer refreshNodeAssetsAt failed: %+v", err)
	}
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(staleScan))
	close(releaseOlder)
	<-olderDone

	finalSnap, _ := svc.Node(peer.NodeID())
	if engines := ProjectNodeRegistry(finalSnap).Engines; len(engines) != 1 || engines[0].Name != "llama-cpp · b9000" {
		t.Fatalf("same-tick older asset scan overwrote newer snapshot: %+v", engines)
	}
}
