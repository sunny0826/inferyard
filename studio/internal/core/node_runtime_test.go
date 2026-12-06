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
	peer.beforeCall = func(callCtx context.Context, method string) error {
		if method == remote.MethodNodeDeviceCheck && checks.Add(1) == 1 {
			return waitOrCtx(callCtx, entered, release)
		}
		return nil
	}
	registerMockPeer(t, svc, hub, peer)
	done := make(chan *ApiError, 1)
	go func() {
		_, err := svc.nodes.refreshNodeDevice(ctx, peer.NodeID(), false)
		done <- err
	}()
	waitChan(t, entered, "background check did not start")
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"gpu":"new"}`))
	_, apiErr := svc.RefreshNodeDevice(ctx, peer.NodeID())
	mustAPI(t, apiErr)
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"gpu":"old"}`))
	close(release)
	mustAPI(t, <-done)

	snapshot, _ := svc.Node(peer.NodeID())
	records, _, err := loadNodeStore(svc.nodes.storePath)
	if err != nil || !strings.Contains(string(snapshot.DeviceSnapshot.Snapshot), "new") ||
		!strings.Contains(string(records[peer.NodeID()].CachedDeviceSnapshot), "new") {
		t.Fatalf("older connection sync replaced newer device data: %+v, %v", snapshot.DeviceSnapshot, err)
	}
}

func TestReconnectSyncClearsOrphanedInFlightDownloads(t *testing.T) {
	hub := newMockRemoteHub()
	svc, _ := newNodeTestService(t, hub)
	peer := newMockNodePeer("node-a", "linux/amd64")
	registerMockPeer(t, svc, hub, peer)
	svc.nodes.updateNodeDownload(peer.NodeID(), RemoteDownloadTask{TaskID: "stale-dl", Title: "Model", State: "downloading"})
	svc.nodes.updateNodeDownload(peer.NodeID(), RemoteDownloadTask{TaskID: "done-dl", Title: "Done", State: "done"})

	setNodeResponse(peer, remote.MethodNodeDownloadList, map[string]any{"downloads": []any{}})
	svc.nodes.syncNodeDownloadsWithRefresh(context.Background(), peer.NodeID(), true)
	snap, apiErr := svc.Node(peer.NodeID())
	mustAPI(t, apiErr)
	if len(snap.Downloads) != 1 || snap.Downloads[0].TaskID != "done-dl" {
		t.Fatalf("expected orphaned in-flight download cleared while keeping terminal task, got %+v", snap.Downloads)
	}
}

func assertShutdownBlocksUntilReleased(t *testing.T, svc *Service, waitClosed bool, release chan struct{}, scanFinished *atomic.Bool) {
	t.Helper()
	shutdownReturned := make(chan error, 1)
	go func() { shutdownReturned <- svc.Shutdown(context.Background()) }()
	if waitClosed {
		wait(t, func() bool {
			svc.nodes.mu.RLock()
			defer svc.nodes.mu.RUnlock()
			return svc.nodes.closed
		})
	}
	select {
	case err := <-shutdownReturned:
		t.Fatalf("Shutdown returned before in-flight node asset refresh finished: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-shutdownReturned:
		must(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown did not complete after releasing refresh")
	}
	if !scanFinished.Load() {
		t.Fatal("expected post-download scan to finish before Shutdown returned")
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
		if method == remote.MethodNodeAssetsScan && scans.Add(1) == 1 {
			close(entered)
			<-release
			scanFinished.Store(true)
		}
		return nil
	}
	registerMockPeer(t, svc, hub, peer)
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(`{"models":[],"engines":[]}`))
	svc.nodes.updateNodeDownload(peer.NodeID(), RemoteDownloadTask{TaskID: "dl-1", Title: "Model", State: "done"})
	waitChan(t, entered, "post-download asset refresh did not start")
	assertShutdownBlocksUntilReleased(t, svc, false, release, &scanFinished)
}

func TestProbeNodeKeepsLegacyAgentOnlineOnMethodNotFound(t *testing.T) {
	hub := newMockRemoteHub()
	svc, _ := newNodeTestService(t, hub)
	peer := newMockNodePeer("node-legacy", "linux/amd64")
	peer.errors[remote.MethodNodePing] = &remote.RPCError{Code: "method_not_found", Message: "node.ping"}
	registerMockPeer(t, svc, hub, peer)
	res, apiErr := svc.ProbeNode(context.Background(), peer.NodeID())
	if apiErr != nil || !res.Online || res.LatencyMS == nil {
		t.Fatalf("legacy agent returning method_not_found on node.ping should remain online: res=%+v err=%v", res, apiErr)
	}
	if snap, _ := svc.Node(peer.NodeID()); !snap.Online {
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
		switch method {
		case remote.MethodNodePing:
			pingHasDeadline = hasDeadline
		case remote.MethodNodeAssetsScan:
			scanHasDeadline = hasDeadline
		}
		return nil
	}
	registerMockPeer(t, svc, hub, peer)
	res, apiErr := svc.ProbeNode(context.Background(), peer.NodeID())
	if apiErr != nil || !res.Online || !pingHasDeadline || scanHasDeadline {
		t.Fatalf("probe=%+v err=%v pingHasDeadline=%v scanHasDeadline=%v", res, apiErr, pingHasDeadline, scanHasDeadline)
	}
}

func TestShutdownWaitsForEventTriggeredDownloadAssetRefresh(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var gateScan, scanFinished, gatedOnce atomic.Bool
	svc, hub, peer, _ := newTestNodeEnv(t, "node-dl-event-shutdown", "linux/amd64", func(p *mockNodePeer) {
		setNodeResponse(p, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
		p.beforeCall = func(_ context.Context, method string) error {
			if method == remote.MethodNodeAssetsScan && gateScan.Load() && gatedOnce.CompareAndSwap(false, true) {
				close(entered)
				<-release
				scanFinished.Store(true)
			}
			return nil
		}
	})
	gateScan.Store(true)
	emitPeerEvent(hub, peer.NodeID(), remote.EventDownloadUpdated, `{"download":{"task_id":"ev-dl-1","kind":"model","title":"Model","state":"done"}}`)
	waitChan(t, entered, "event-triggered post-download asset refresh did not start")
	assertShutdownBlocksUntilReleased(t, svc, true, release, &scanFinished)
}

func TestConnectionSyncHandsOffFollowUpScanForLiveDoneDuringInitialScan(t *testing.T) {
	hub, peer := newMockRemoteHub(), newMockNodePeer("node-handoff", "windows/amd64")
	hub.peers[peer.NodeID()] = peer
	setNodeResponse(peer, remote.MethodNodeAssetsScan, winEngineScanJSON("b8500"))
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
			return waitOrCtx(callCtx, firstScanEntered, releaseFirstScan)
		case 2:
			return waitOrCtx(callCtx, secondScanEntered, releaseSecondScan)
		}
		return nil
	}
	svc := newTestService(t, Options{RemoteHub: hub})

	<-firstScanEntered
	emitPeerEvent(hub, peer.NodeID(), remote.EventDownloadUpdated, `{"download":{"task_id":"live-after-scan-start","kind":"engine","title":"b9000","state":"done"}}`)
	waitForRemoteNodeState(t, svc, peer.NodeID(), func(_ NodeSnapshot) bool {
		rt := svc.nodes.runtime(peer.NodeID())
		rt.mu.RLock()
		_, queued := rt.completingDownloads["live-after-scan-start"]
		rt.mu.RUnlock()
		return queued
	})
	close(releaseFirstScan)
	<-secondScanEntered
	if midSnap, _ := svc.Node(peer.NodeID()); len(midSnap.Downloads) != 0 {
		close(releaseSecondScan)
		t.Fatalf("first scanV1 prematurely exposed live-after-scan-start: %+v", midSnap.Downloads)
	}
	setNodeResponse(peer, remote.MethodNodeAssetsScan, winEngineScanJSON("b9000"))
	close(releaseSecondScan)

	snap := waitForRemoteNodeState(t, svc, peer.NodeID(), func(s NodeSnapshot) bool { return hasDownloadState(s.Downloads, "live-after-scan-start", "done") })
	if engines := ProjectNodeRegistry(snap).Engines; len(engines) != 1 || engines[0].Name != "llama-cpp · b9000" {
		t.Fatalf("expected follow-up scan to apply scanV2 before committing done, got %+v", engines)
	}
	if gotScans := len(peer.methodCalls(remote.MethodNodeAssetsScan)); gotScans != 2 {
		t.Fatalf("expected initial scan + 1 follow-up scan (2 total), got %d", gotScans)
	}
}

func TestSameTickOlderAssetScanDoesNotOverwriteNewerSnapshot(t *testing.T) {
	ctx := context.Background()
	staleScan, freshScan := winEngineScanJSON("b8500"), winEngineScanJSON("b9000")
	olderEntered, releaseOlder := make(chan struct{}), make(chan struct{})
	var gateTick atomic.Bool
	var scanCall atomic.Int32
	svc, _, peer, _ := newTestNodeEnv(t, "node-same-tick", "windows/amd64", func(p *mockNodePeer) {
		setNodeResponse(p, remote.MethodNodeAssetsScan, staleScan)
		p.beforeCall = func(callCtx context.Context, method string) error {
			if method == remote.MethodNodeAssetsScan && gateTick.Load() && scanCall.Add(1) == 1 {
				return waitOrCtx(callCtx, olderEntered, releaseOlder)
			}
			return nil
		}
	})

	gateTick.Store(true)
	fixedTick := time.Now().UTC().Add(time.Hour)
	olderDone := make(chan struct{})
	go func() {
		_, _ = svc.nodes.refreshNodeAssetsAt(ctx, peer.NodeID(), false, fixedTick)
		close(olderDone)
	}()
	<-olderEntered

	setNodeResponse(peer, remote.MethodNodeAssetsScan, freshScan)
	if _, err := svc.nodes.refreshNodeAssetsAt(ctx, peer.NodeID(), true, fixedTick); err != nil {
		close(releaseOlder)
		t.Fatalf("newer refreshNodeAssetsAt failed: %+v", err)
	}
	setNodeResponse(peer, remote.MethodNodeAssetsScan, staleScan)
	close(releaseOlder)
	<-olderDone

	finalSnap, _ := svc.Node(peer.NodeID())
	if engines := ProjectNodeRegistry(finalSnap).Engines; len(engines) != 1 || engines[0].Name != "llama-cpp · b9000" {
		t.Fatalf("same-tick older asset scan overwrote newer snapshot: %+v", engines)
	}
}
