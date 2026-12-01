package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemoteNodeDownloadProgressCancellationAndCompletion(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peer := newMockNodePeer("gpu", "linux/amd64")
	hub.peers["gpu"] = peer
	task := RemoteDownloadTask{TaskID: "model-1", Kind: "model", State: "queued"}
	setNodeResponse(peer, remote.MethodNodeDownloadStart, task)
	setNodeResponse(peer, remote.MethodNodeDownloadCancel, RemoteDownloadTask{TaskID: "model-1", Kind: "model", State: "cancelled"})
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.AssetsSnapshot.Parsed != nil && !s.Refreshing })
	svc.mu.Lock()
	svc.settings.DownloadSource, svc.settings.DownloadProxy = DownloadSourceHuggingFace, ptr("https://proxy.example.test")
	svc.mu.Unlock()
	started, e := svc.StartNodeDownload(ctx, "gpu", NodeDownloadStartRequest{Kind: "model", SourceURL: "https://huggingface.co/org/model"})
	params := nodeRPCParams[map[string]any](t, peer, remote.MethodNodeDownloadStart)
	if e != nil || started.TaskID != "model-1" || params["source"] != DownloadSourceHuggingFace || params["proxy_origin"] != "https://proxy.example.test" {
		t.Fatalf("download start = %+v, %v, wire = %+v", started, e, params)
	}
	hub.events <- remote.HubEvent{
		Type: remote.HubEventPeerEvent, NodeID: "gpu", EventName: remote.EventDownloadUpdated,
		Payload: json.RawMessage(`{"download":{"task_id":"model-1","state":"downloading","downloaded_bytes":42}}`),
	}
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool {
		return len(s.Downloads) == 1 && s.Downloads[0].DownloadedBytes == 42 && s.Downloads[0].State == "downloading"
	})
	cancelled, e := svc.CancelNodeDownload(ctx, "gpu", started.TaskID)
	if e != nil || cancelled.State != "cancelled" ||
		nodeRPCParams[map[string]string](t, peer, remote.MethodNodeDownloadCancel)["task_id"] != started.TaskID {
		t.Fatalf("cancel download = %+v, %v", cancelled, e)
	}
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"disk_free_bytes":42}`))
	_, unsub, cursor := svc.Bus.Subscribe()
	defer unsub()
	hub.events <- remote.HubEvent{
		Type: remote.HubEventPeerEvent, NodeID: "gpu", EventName: remote.EventDownloadUpdated,
		Payload: json.RawMessage(`{"task_id":"model-2","state":"done"}`),
	}
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool {
		return len(s.Downloads) == 2 && s.Downloads[0].State == "cancelled" && s.Downloads[1].State == "done" &&
			strings.Contains(string(s.DeviceSnapshot.Snapshot), "disk_free_bytes") && !s.AssetsSnapshot.AssetsRefreshing
	})
	events, _, _ := svc.Bus.After(cursor)
	if !slices.ContainsFunc(events, func(event Event) bool { return event.Type == "node.download.updated" }) {
		t.Fatal("missing download update event")
	}
}

func TestRemoteEngineDownloadUsesTheNodeBuild(t *testing.T) {
	for _, fixture := range []struct {
		platform, family, release, build string
	}{
		{"windows/amd64", "llama-cpp", "llama-cpp-prism-b10743", "engine-windows-cuda-x64"},
		{"darwin/arm64", "mlx-lm", "mlx-lm-0.32.2", "engine-mlx-lm-macos-arm64"},
		{"linux/amd64", "llama-cpp", "llama-cpp-prism-b12232", "engine-linux-x64"},
		{"linux/amd64", "llama-cpp", "llama-cpp-prism-b12232", "engine-linux-cuda-x64"},
		{"linux/amd64", "vllm", "vllm-0.31.0", "engine-vllm-linux-x64"},
	} {
		t.Run(fixture.platform+"/"+fixture.build, func(t *testing.T) {
			hub := newMockRemoteHub()
			peer := newMockNodePeer("gpu", fixture.platform)
			hub.peers["gpu"] = peer
			setNodeResponse(peer, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "engine-1", Kind: "engine", State: "queued"})
			svc, _ := newNodeTestService(t, hub)
			req := NodeDownloadStartRequest{Kind: "engine", Family: fixture.family, ReleaseID: fixture.release, BuildID: fixture.build}
			req.TargetPlatform = "windows/arm64"
			if _, e := svc.StartNodeDownload(t.Context(), "gpu", req); e == nil || e.Code != "invalid_request" ||
				len(peer.methodCalls(remote.MethodNodeDownloadStart)) != 0 {
				t.Fatalf("wrong platform accepted: %v", e)
			}
			req.TargetPlatform = ""
			if _, e := svc.StartNodeDownload(t.Context(), "gpu", req); e != nil {
				t.Fatal(e)
			}
			wire := nodeRPCParams[NodeDownloadStartRequest](t, peer, remote.MethodNodeDownloadStart)
			_, release, build, e := remoteEngineBuild(ManagedEngineInstallRequest{
				Family: fixture.family, ReleaseID: fixture.release, BuildID: fixture.build, TargetPlatform: fixture.platform,
			})
			if e != nil || wire.TargetPlatform != fixture.platform || wire.SourceURL != managedEngineSourceURL(release, build) ||
				wire.InstallMode != string(build.AcquireMode) || wire.RuntimeProfile != build.Profile {
				t.Fatalf("wrong engine build forwarded: %+v, %v", wire, e)
			}
			if build.ManagedSpec != nil && (wire.Python != build.ManagedSpec.Python || !slices.Equal(wire.Packages, build.ManagedSpec.Packages) ||
				!slices.Equal(wire.WheelURLs, build.ManagedSpec.WheelURLs)) {
				t.Fatalf("managed build spec not forwarded: %+v", wire)
			}
			var wantRuntimes []NodeRuntimeArchive
			for _, artifact := range build.Artifacts {
				if artifact.Role == "runtime" {
					wantRuntimes = append(wantRuntimes, NodeRuntimeArchive{
						SourceURL:      artifact.URL,
						ExpectedSHA256: artifact.SHA256,
						Bytes:          artifact.Bytes,
					})
				}
				if artifact.Role == "engine" && wire.ExpectedSHA256 != artifact.SHA256 {
					t.Fatalf("wrong engine checksum: %+v", wire)
				}
			}
			switch len(wantRuntimes) {
			case 0:
				if wire.RuntimeSourceURL != "" || len(wire.RuntimeSources) != 0 {
					t.Fatalf("unexpected runtime artifacts: %+v", wire)
				}
			case 1:
				if wire.RuntimeSourceURL != wantRuntimes[0].SourceURL || wire.RuntimeExpectedSHA256 != wantRuntimes[0].ExpectedSHA256 {
					t.Fatalf("wrong single runtime artifact: %+v", wire)
				}
			default:
				if !slices.Equal(wire.RuntimeSources, wantRuntimes) {
					t.Fatalf("wrong multi-runtime artifacts: got %+v, want %+v", wire.RuntimeSources, wantRuntimes)
				}
			}
		})
	}
}

func TestLinuxCUDAEnginePrepareArgsIncludePinnedRuntimeWheels(t *testing.T) {
	entry, ok := CatalogEntryByID("engine-linux-cuda-x64")
	if !ok {
		t.Fatal("missing engine-linux-cuda-x64 catalog entry")
	}
	runtimes := entry.AllRuntimeArchives()
	if len(runtimes) != 2 {
		t.Fatalf("len(AllRuntimeArchives) = %d, want 2", len(runtimes))
	}
	args := enginePrepareArgs(entry.URL, "/tmp/cuda-out", true)
	for _, rt := range runtimes {
		if !slices.Contains(args, rt.URL) || !slices.Contains(args, rt.SHA256) {
			t.Fatalf("missing runtime URL/SHA256 in args: %v", args)
		}
	}
	total := catalogTotalBytes(entry.URL)
	wantTotal := entry.Bytes + runtimes[0].Bytes + runtimes[1].Bytes
	if total == nil || *total != wantTotal {
		t.Fatalf("catalogTotalBytes = %v, want %d", total, wantTotal)
	}
}

func TestRemoteDownloadCompletionRefreshesAssetsBeforeExposingDone(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peer := newMockNodePeer("win", "windows/amd64")
	hub.peers["win"] = peer

	const beforeUpgradeScan = `{"definition":"asset-scan.v1","models":[],"engines":[{"path":"C:\\ws\\engines\\llama-cpp-b9000\\llama-server.exe","family":"llama-cpp","version":"b9000","distribution":"b9000","install_mode":"binary","managed":true,"deletable":true,"modified_ns":2},{"path":"C:\\ws\\engines\\llama-cpp-b8500\\llama-server.exe","family":"llama-cpp","version":"b8500","distribution":"b8500","install_mode":"binary","managed":true,"deletable":true,"modified_ns":1}],"model_requests_sent":0}`
	const afterUpgradeScan = `{"definition":"asset-scan.v1","models":[],"engines":[{"path":"C:\\ws\\engines\\llama-cpp-b9000\\llama-server.exe","family":"llama-cpp","version":"b9000","distribution":"b9000","install_mode":"binary","managed":true,"deletable":true,"modified_ns":2}],"model_requests_sent":0}`

	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(beforeUpgradeScan))
	setNodeResponse(peer, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "upgrade-1", Kind: "engine", State: "queued"})
	setNodeResponse(peer, remote.MethodNodeDownloadCancel, RemoteDownloadTask{TaskID: "upgrade-1", Kind: "engine", State: "done"})
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "win", func(s NodeSnapshot) bool {
		return len(ProjectNodeRegistry(s).Engines) == 2 && !s.Refreshing
	})

	var gatePostDownloadScan atomic.Bool
	scanEntered, releaseScan := make(chan struct{}), make(chan struct{})
	var gatedOnce atomic.Bool
	peer.beforeCall = func(callCtx context.Context, method string) error {
		if method == remote.MethodNodeAssetsScan && gatePostDownloadScan.Load() && gatedOnce.CompareAndSwap(false, true) {
			close(scanEntered)
			select {
			case <-releaseScan:
			case <-callCtx.Done():
				return callCtx.Err()
			}
		}
		return nil
	}

	started, apiErr := svc.StartNodeDownload(ctx, "win", NodeDownloadStartRequest{
		Kind:        "engine",
		Title:       "llama-cpp b9000",
		Source:      "github",
		SourceURL:   "https://github.com/ggml-org/llama.cpp/releases/download/b9000/llama.zip",
		Family:      "llama-cpp",
		ReleaseID:   "b9000",
		OutName:     "llama-cpp-b9000",
		Upgrade:     true,
		ReplacePath: `C:\ws\engines\llama-cpp-b8500\llama-server.exe`,
	})
	if apiErr != nil || started.TaskID != "upgrade-1" {
		t.Fatalf("StartNodeDownload = %+v, %v", started, apiErr)
	}

	gatePostDownloadScan.Store(true)
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(afterUpgradeScan))
	hub.events <- remote.HubEvent{
		Type:      remote.HubEventPeerEvent,
		NodeID:    "win",
		EventName: remote.EventDownloadUpdated,
		Payload:   json.RawMessage(`{"download":{"task_id":"upgrade-1","kind":"engine","state":"done","percent":100}}`),
	}

	select {
	case <-scanEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("post-download asset scan did not start")
	}

	assertNotPrematureDone := func(via string) {
		t.Helper()
		snap, _ := svc.Node("win")
		for _, dl := range snap.Downloads {
			if dl.TaskID == "upgrade-1" && dl.State == "done" {
				close(releaseScan)
				t.Fatalf("download marked done via %s before post-download asset scan finished; engines=%+v", via, ProjectNodeRegistry(snap).Engines)
			}
		}
	}
	assertNotPrematureDone("download.updated event")

	// A cancel RPC arriving after the node already finished returns state="done";
	// it must not bypass the in-flight asset scan gate.
	if _, cancelErr := svc.CancelNodeDownload(ctx, "win", "upgrade-1"); cancelErr != nil {
		close(releaseScan)
		t.Fatalf("CancelNodeDownload returned error: %+v", cancelErr)
	}
	assertNotPrematureDone("CancelNodeDownload reply")

	// A concurrent download_list sync must also keep state!="done" until the scan finishes.
	setNodeResponse(peer, remote.MethodNodeDownloadList, map[string]any{
		"downloads": []RemoteDownloadTask{{TaskID: "upgrade-1", Kind: "engine", State: "done"}},
	})
	svc.nodes.syncNodeDownloads(ctx, "win")
	assertNotPrematureDone("syncNodeDownloads")

	close(releaseScan)
	doneSnap := waitForRemoteNodeState(t, svc, "win", func(s NodeSnapshot) bool {
		return slices.ContainsFunc(s.Downloads, func(dl RemoteDownloadTask) bool {
			return dl.TaskID == "upgrade-1" && dl.State == "done"
		})
	})
	engines := ProjectNodeRegistry(doneSnap).Engines
	if len(engines) != 1 || engines[0].Name != "llama-cpp · b9000" {
		t.Fatalf("expected upgraded engine llama-cpp · b9000 once download is done, got %+v", engines)
	}
}

func TestReconnectDownloadListDoneWaitsForAssetRefreshAndRejectsOlderScan(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peer := newMockNodePeer("win-reconn", "windows/amd64")
	hub.peers["win-reconn"] = peer

	const staleScan = `{"definition":"asset-scan.v1","models":[],"engines":[{"path":"C:\\ws\\engines\\llama-cpp-b8500\\llama-server.exe","family":"llama-cpp","version":"b8500","distribution":"b8500","install_mode":"binary","managed":true,"deletable":true,"modified_ns":1}],"model_requests_sent":0}`
	const freshScan = `{"definition":"asset-scan.v1","models":[],"engines":[{"path":"C:\\ws\\engines\\llama-cpp-b9000\\llama-server.exe","family":"llama-cpp","version":"b9000","distribution":"b9000","install_mode":"binary","managed":true,"deletable":true,"modified_ns":2}],"model_requests_sent":0}`

	// 0. Production connect/reconnect: N historical done tasks + replayed offline done event share 1 scan.
	history := []RemoteDownloadTask{
		{TaskID: "hist-1", Kind: "model", Title: "m1", State: "done"},
		{TaskID: "hist-2", Kind: "model", Title: "m2", State: "done"},
		{TaskID: "hist-3", Kind: "engine", Title: "e1", State: "done"},
		{TaskID: "hist-4", Kind: "engine", Title: "e2", State: "done"},
	}
	setNodeResponse(peer, remote.MethodNodeDownloadList, map[string]any{"downloads": history})
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(staleScan))
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"disk_free_bytes":100}`))
	setNodeResponse(peer, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "mid-sync-dl", Kind: "model", Title: "live", State: "queued"})

	initScanEntered, releaseInitScan := make(chan struct{}), make(chan struct{})
	var replayedOnce, gatedInitOnce atomic.Bool
	peer.beforeCall = func(callCtx context.Context, method string) error {
		if method == remote.MethodServiceList && replayedOnce.CompareAndSwap(false, true) {
			hub.events <- remote.HubEvent{
				Type: remote.HubEventPeerEvent, NodeID: "win-reconn", EventName: remote.EventDownloadUpdated,
				Payload: json.RawMessage(`{"download":{"task_id":"replayed-done","kind":"model","title":"m5","state":"done"}}`),
			}
		}
		if method == remote.MethodNodeAssetsScan && gatedInitOnce.CompareAndSwap(false, true) {
			close(initScanEntered)
			select {
			case <-releaseInitScan:
			case <-callCtx.Done():
				return callCtx.Err()
			}
		}
		return nil
	}
	svc, err := New(ctx, Options{SettingsPath: filepath.Join(t.TempDir(), "config", "settings.json"), RemoteHub: hub})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Shutdown(ctx) })
	_, unsubInit, initCursor := svc.Bus.Subscribe()
	defer unsubInit()

	<-initScanEntered
	waitForRemoteNodeState(t, svc, "win-reconn", func(_ NodeSnapshot) bool {
		rt := svc.nodes.runtime("win-reconn")
		rt.mu.RLock()
		_, hasReplayed := rt.completingDownloads["replayed-done"]
		rt.mu.RUnlock()
		return hasReplayed
	})
	if midInit, _ := svc.Node("win-reconn"); len(midInit.Downloads) != 0 {
		close(releaseInitScan)
		t.Fatalf("expected historical/replayed done tasks hidden during initial scan, got %+v", midInit.Downloads)
	}
	if _, startErr := svc.StartNodeDownload(ctx, "win-reconn", NodeDownloadStartRequest{
		Kind: "model", Title: "live", Source: "huggingface", SourceURL: "https://huggingface.co/org/model",
	}); startErr != nil {
		close(releaseInitScan)
		t.Fatalf("StartNodeDownload(mid-sync-dl): %+v", startErr)
	}
	close(releaseInitScan)

	initSnap := waitForRemoteNodeState(t, svc, "win-reconn", func(s NodeSnapshot) bool {
		rt := svc.nodes.runtime("win-reconn")
		rt.mu.RLock()
		syncDone := rt.librarySyncPending == 0 && !rt.downloadRefreshQueued
		rt.mu.RUnlock()
		return syncDone && len(s.Downloads) == len(history)+2 && len(ProjectNodeRegistry(s).Engines) == 1
	})
	if !slices.ContainsFunc(initSnap.Downloads, func(dl RemoteDownloadTask) bool { return dl.TaskID == "mid-sync-dl" && dl.State == "queued" }) {
		t.Fatalf("expected mid-scan started download to remain in Downloads, got %+v", initSnap.Downloads)
	}
	for _, id := range []string{"hist-1", "hist-2", "hist-3", "hist-4", "replayed-done"} {
		if !slices.ContainsFunc(initSnap.Downloads, func(dl RemoteDownloadTask) bool { return dl.TaskID == id && dl.State == "done" }) {
			t.Fatalf("missing committed download %s in %+v", id, initSnap.Downloads)
		}
	}
	if gotScans, gotDevices := len(peer.methodCalls(remote.MethodNodeAssetsScan)), len(peer.methodCalls(remote.MethodNodeDeviceCheck)); gotScans != 1 || gotDevices != 1 {
		t.Fatalf("expected 1 asset scan and 1 device check for connect + replay, got scans=%d devices=%d", gotScans, gotDevices)
	}
	initEvents, _, _ := svc.Bus.After(initCursor)
	if !slices.ContainsFunc(initEvents, func(ev Event) bool { return ev.Type == "node.download.updated" && strings.Contains(string(ev.Data), "hist-1") }) {
		t.Fatal("expected node.download.updated event when list-discovered done tasks commit")
	}

	// 1. Cancel RPC returning done first (before any download.updated event) independently gates on asset scan.
	setNodeResponse(peer, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "cancel-first", Kind: "engine", State: "queued"})
	setNodeResponse(peer, remote.MethodNodeDownloadCancel, RemoteDownloadTask{TaskID: "cancel-first", Kind: "engine", State: "done"})
	if _, err := svc.StartNodeDownload(ctx, "win-reconn", NodeDownloadStartRequest{
		Kind: "engine", Title: "b9000", Source: "github", SourceURL: "https://github.com/ggml-org/llama.cpp/releases/download/b9000/llama.zip",
	}); err != nil {
		t.Fatalf("StartNodeDownload(cancel-first): %+v", err)
	}
	cancelScanEntered, releaseCancelScan := make(chan struct{}), make(chan struct{})
	var gateCancelScan, gatedCancelOnce atomic.Bool
	peer.beforeCall = func(callCtx context.Context, method string) error {
		if method == remote.MethodNodeAssetsScan && gateCancelScan.Load() && gatedCancelOnce.CompareAndSwap(false, true) {
			close(cancelScanEntered)
			select {
			case <-releaseCancelScan:
			case <-callCtx.Done():
				return callCtx.Err()
			}
		}
		return nil
	}
	gateCancelScan.Store(true)
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(freshScan))
	if _, err := svc.CancelNodeDownload(ctx, "win-reconn", "cancel-first"); err != nil {
		t.Fatalf("CancelNodeDownload(cancel-first): %+v", err)
	}
	<-cancelScanEntered
	if snap, _ := svc.Node("win-reconn"); slices.ContainsFunc(snap.Downloads, func(dl RemoteDownloadTask) bool {
		return dl.TaskID == "cancel-first" && dl.State == "done"
	}) {
		close(releaseCancelScan)
		t.Fatal("CancelNodeDownload first-seen done bypassed asset scan gate")
	}
	close(releaseCancelScan)
	waitForRemoteNodeState(t, svc, "win-reconn", func(s NodeSnapshot) bool {
		return slices.ContainsFunc(s.Downloads, func(dl RemoteDownloadTask) bool {
			return dl.TaskID == "cancel-first" && dl.State == "done"
		})
	})

	// 2. Failed post-download asset scan (disconnect) keeps task uncommitted until reconnect scan succeeds.
	gateCancelScan.Store(false)
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(staleScan))
	if _, err := svc.RefreshNodeAssets(ctx, "win-reconn"); err != nil {
		t.Fatalf("reset RefreshNodeAssets: %+v", err)
	}
	setNodeResponse(peer, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "offline-done", Kind: "engine", State: "queued"})
	if _, err := svc.StartNodeDownload(ctx, "win-reconn", NodeDownloadStartRequest{
		Kind: "engine", Title: "b9000", Source: "github", SourceURL: "https://github.com/ggml-org/llama.cpp/releases/download/b9000/llama.zip",
	}); err != nil {
		t.Fatalf("StartNodeDownload(offline-done): %+v", err)
	}
	failedScanDone := make(chan struct{})
	var failOnce atomic.Bool
	peer.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodNodeAssetsScan && failOnce.CompareAndSwap(false, true) {
			defer close(failedScanDone)
			return remote.ErrPeerOffline
		}
		return nil
	}
	hub.events <- remote.HubEvent{
		Type: remote.HubEventPeerEvent, NodeID: "win-reconn", EventName: remote.EventDownloadUpdated,
		Payload: json.RawMessage(`{"download":{"task_id":"offline-done","kind":"engine","state":"done"}}`),
	}
	<-failedScanDone
	waitForRemoteNodeState(t, svc, "win-reconn", func(_ NodeSnapshot) bool {
		rt := svc.nodes.runtime("win-reconn")
		rt.mu.RLock()
		defer rt.mu.RUnlock()
		return !rt.downloadRefreshQueued
	})
	if snap, _ := svc.Node("win-reconn"); slices.ContainsFunc(snap.Downloads, func(dl RemoteDownloadTask) bool {
		return dl.TaskID == "offline-done" && dl.State == "done"
	}) {
		t.Fatal("failed post-download scan still published done against stale engine snapshot")
	}
	peer.beforeCall = nil
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(freshScan))
	setNodeResponse(peer, remote.MethodNodeDownloadList, map[string]any{
		"downloads": append(slices.Clone(history), RemoteDownloadTask{TaskID: "offline-done", Kind: "engine", Title: "b9000", State: "done"}),
	})
	// Block store persistence with a non-empty directory at storePath: scan succeeds over RPC,
	// but persistLocked fails, so appliedAssetsSeq must not advance and done must stay uncommitted.
	storeBackup := svc.nodes.storePath + ".bak"
	if err := os.Rename(svc.nodes.storePath, storeBackup); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(svc.nodes.storePath, "blocker"), 0o700); err != nil {
		t.Fatal(err)
	}
	if syncErr := svc.nodes.syncNodeLibrary(ctx, "win-reconn"); syncErr == nil {
		t.Fatal("expected syncNodeLibrary to report persistence failure")
	}
	if snap, _ := svc.Node("win-reconn"); slices.ContainsFunc(snap.Downloads, func(dl RemoteDownloadTask) bool {
		return dl.TaskID == "offline-done" && dl.State == "done"
	}) {
		t.Fatal("persistence failure still committed done")
	}
	if err := os.RemoveAll(svc.nodes.storePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(storeBackup, svc.nodes.storePath); err != nil {
		t.Fatal(err)
	}
	pInfo := peer.Info()
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: "win-reconn", Peer: &pInfo}
	recoveredSnap := waitForRemoteNodeState(t, svc, "win-reconn", func(s NodeSnapshot) bool {
		return slices.ContainsFunc(s.Downloads, func(dl RemoteDownloadTask) bool {
			return dl.TaskID == "offline-done" && dl.State == "done"
		})
	})
	if engines := ProjectNodeRegistry(recoveredSnap).Engines; len(engines) != 1 || engines[0].Name != "llama-cpp · b9000" {
		t.Fatalf("expected fresh engine after reconnect recovery, got %+v", engines)
	}

	// 3. Same wall-clock tick: earlier-started scan finishing later must not overwrite newer scan.
	fixedTick := time.Now().UTC().Add(time.Hour)
	olderEntered, releaseOlder := make(chan struct{}), make(chan struct{})
	var scanCall atomic.Int32
	peer.beforeCall = func(callCtx context.Context, method string) error {
		if method == remote.MethodNodeAssetsScan && scanCall.Add(1) == 1 {
			close(olderEntered)
			select {
			case <-releaseOlder:
			case <-callCtx.Done():
				return callCtx.Err()
			}
		}
		return nil
	}
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(staleScan))
	olderDone := make(chan struct{})
	go func() {
		_, _ = svc.nodes.refreshNodeAssetsAt(ctx, "win-reconn", false, fixedTick)
		close(olderDone)
	}()
	<-olderEntered

	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(freshScan))
	if _, err := svc.nodes.refreshNodeAssetsAt(ctx, "win-reconn", true, fixedTick); err != nil {
		close(releaseOlder)
		t.Fatalf("newer refreshNodeAssetsAt failed: %+v", err)
	}
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(staleScan))
	close(releaseOlder)
	<-olderDone

	finalSnap, _ := svc.Node("win-reconn")
	if engines := ProjectNodeRegistry(finalSnap).Engines; len(engines) != 1 || engines[0].Name != "llama-cpp · b9000" {
		t.Fatalf("same-tick older asset scan overwrote newer snapshot: %+v", engines)
	}
}
