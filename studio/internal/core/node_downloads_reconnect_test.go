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
)

func TestReconnectDownloadListDoneWaitsForAssetRefreshAndRejectsOlderScan(t *testing.T) {
	ctx := context.Background()
	hub, peer := newMockRemoteHub(), newMockNodePeer("win-reconn", "windows/amd64")
	hub.peers["win-reconn"] = peer
	staleScan, freshScan := winEngineScanJSON("b8500"), winEngineScanJSON("b9000")

	history := []RemoteDownloadTask{
		{TaskID: "active-in-list", Kind: "model", Title: "in-flight", State: "downloading"},
		{TaskID: "hist-1", Kind: "model", Title: "m1", State: "done"},
		{TaskID: "hist-2", Kind: "engine", Title: "e1", State: "done"},
		{TaskID: "replayed-done", Kind: "model", Title: "m3", State: "done"},
	}
	setNodeResponse(peer, remote.MethodNodeDownloadList, map[string]any{"downloads": history})
	setNodeResponse(peer, remote.MethodNodeAssetsScan, staleScan)
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"disk_free_bytes":100}`))
	setNodeResponse(peer, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "mid-list-dl", Kind: "model", Title: "live", State: "queued"})

	listEntered, releaseList := make(chan struct{}), make(chan struct{})
	initScanEntered, releaseInitScan := make(chan struct{}), make(chan struct{})
	cancelScanEntered, releaseCancelScan := make(chan struct{}), make(chan struct{})
	failedScanDone := make(chan struct{})
	var phase atomic.Int32
	var gatedListOnce, gatedInitOnce, gatedCancelOnce, failOnce atomic.Bool
	peer.beforeCall = func(callCtx context.Context, method string) error {
		switch phase.Load() {
		case 0:
			if method == remote.MethodNodeDownloadList && gatedListOnce.CompareAndSwap(false, true) {
				return waitOrCtx(callCtx, listEntered, releaseList)
			}
			if method == remote.MethodNodeAssetsScan && gatedInitOnce.CompareAndSwap(false, true) {
				return waitOrCtx(callCtx, initScanEntered, releaseInitScan)
			}
		case 1:
			if method == remote.MethodNodeAssetsScan && gatedCancelOnce.CompareAndSwap(false, true) {
				return waitOrCtx(callCtx, cancelScanEntered, releaseCancelScan)
			}
		case 2:
			if method == remote.MethodNodeAssetsScan && failOnce.CompareAndSwap(false, true) {
				defer close(failedScanDone)
				return remote.ErrPeerOffline
			}
		}
		return nil
	}
	svc := newTestService(t, Options{SettingsPath: filepath.Join(t.TempDir(), "config", "settings.json"), RemoteHub: hub})
	_, unsubInit, initCursor := svc.Bus.Subscribe()
	defer unsubInit()

	<-listEntered
	emitPeerEvent(hub, "win-reconn", remote.EventDownloadUpdated, `{"download":{"task_id":"replayed-done","kind":"model","title":"m3","state":"done"}}`)
	waitForRemoteNodeState(t, svc, "win-reconn", func(_ NodeSnapshot) bool {
		rt := svc.nodes.runtime("win-reconn")
		rt.mu.RLock()
		_, hasReplayed := rt.completingDownloads["replayed-done"]
		rt.mu.RUnlock()
		return hasReplayed
	})
	if _, err := svc.StartNodeDownload(ctx, "win-reconn", NodeDownloadStartRequest{Kind: "model", Title: "live", Source: "huggingface", SourceURL: "https://huggingface.co/org/model"}); err != nil {
		close(releaseList)
		t.Fatalf("StartNodeDownload(mid-list-dl): %+v", err)
	}
	close(releaseList)

	<-initScanEntered
	if midInit, _ := svc.Node("win-reconn"); len(midInit.Downloads) != 2 ||
		!hasDownloadState(midInit.Downloads, "active-in-list", "downloading") || !hasDownloadState(midInit.Downloads, "mid-list-dl", "queued") {
		close(releaseInitScan)
		t.Fatalf("expected active-in-list + mid-list-dl visible and done tasks hidden during scan, got %+v", midInit.Downloads)
	}
	close(releaseInitScan)

	initSnap := waitForRemoteNodeState(t, svc, "win-reconn", func(s NodeSnapshot) bool {
		rt := svc.nodes.runtime("win-reconn")
		rt.mu.RLock()
		syncDone := rt.librarySyncPending == 0 && !rt.downloadRefreshQueued
		rt.mu.RUnlock()
		return syncDone && len(s.Downloads) == len(history)+1 && len(ProjectNodeRegistry(s).Engines) == 1
	})
	for _, id := range []string{"hist-1", "hist-2", "replayed-done"} {
		if !hasDownloadState(initSnap.Downloads, id, "done") {
			t.Fatalf("missing committed download %s in %+v", id, initSnap.Downloads)
		}
	}
	if gotScans, gotDevices := len(peer.methodCalls(remote.MethodNodeAssetsScan)), len(peer.methodCalls(remote.MethodNodeDeviceCheck)); gotScans != 1 || gotDevices != 1 {
		t.Fatalf("expected 1 asset scan and 1 device check, got scans=%d devices=%d", gotScans, gotDevices)
	}
	if evs, _, _ := svc.Bus.After(initCursor); !slices.ContainsFunc(evs, func(ev Event) bool {
		return ev.Type == "node.download.updated" && strings.Contains(string(ev.Data), "hist-1")
	}) {
		t.Fatal("expected node.download.updated event when list-discovered done tasks commit")
	}

	b9000Req := NodeDownloadStartRequest{Kind: "engine", Title: "b9000", Source: "github", SourceURL: "https://github.com/ggml-org/llama.cpp/releases/download/b9000/llama.zip"}
	setNodeResponse(peer, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "cancel-first", Kind: "engine", State: "queued"})
	setNodeResponse(peer, remote.MethodNodeDownloadCancel, RemoteDownloadTask{TaskID: "cancel-first", Kind: "engine", State: "done"})
	_, apiErr := svc.StartNodeDownload(ctx, "win-reconn", b9000Req)
	mustAPI(t, apiErr)
	phase.Store(1)
	setNodeResponse(peer, remote.MethodNodeAssetsScan, freshScan)
	_, apiErr = svc.CancelNodeDownload(ctx, "win-reconn", "cancel-first")
	mustAPI(t, apiErr)
	<-cancelScanEntered
	if snap, _ := svc.Node("win-reconn"); hasDownloadState(snap.Downloads, "cancel-first", "done") {
		close(releaseCancelScan)
		t.Fatal("CancelNodeDownload first-seen done bypassed asset scan gate")
	}
	close(releaseCancelScan)
	waitForRemoteNodeState(t, svc, "win-reconn", func(s NodeSnapshot) bool { return hasDownloadState(s.Downloads, "cancel-first", "done") })

	phase.Store(3)
	setNodeResponse(peer, remote.MethodNodeAssetsScan, staleScan)
	_, apiErr = svc.RefreshNodeAssets(ctx, "win-reconn")
	mustAPI(t, apiErr)
	setNodeResponse(peer, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "offline-done", Kind: "engine", State: "queued"})
	_, apiErr = svc.StartNodeDownload(ctx, "win-reconn", b9000Req)
	mustAPI(t, apiErr)
	phase.Store(2)
	emitPeerEvent(hub, "win-reconn", remote.EventDownloadUpdated, `{"download":{"task_id":"offline-done","kind":"engine","state":"done"}}`)
	<-failedScanDone
	waitForRemoteNodeState(t, svc, "win-reconn", func(_ NodeSnapshot) bool {
		rt := svc.nodes.runtime("win-reconn")
		rt.mu.RLock()
		defer rt.mu.RUnlock()
		return !rt.downloadRefreshQueued
	})
	if snap, _ := svc.Node("win-reconn"); hasDownloadState(snap.Downloads, "offline-done", "done") {
		t.Fatal("failed post-download scan still published done against stale engine snapshot")
	}
	phase.Store(3)
	setNodeResponse(peer, remote.MethodNodeAssetsScan, freshScan)
	setNodeResponse(peer, remote.MethodNodeDownloadList, map[string]any{
		"downloads": append(slices.Clone(history), RemoteDownloadTask{TaskID: "offline-done", Kind: "engine", Title: "b9000", State: "done"}),
	})
	storeBackup := svc.nodes.storePath + ".bak"
	must(t, os.Rename(svc.nodes.storePath, storeBackup))
	mustMkdir(t, filepath.Join(svc.nodes.storePath, "blocker"))
	if syncErr := svc.nodes.syncNodeLibrary(ctx, "win-reconn"); syncErr == nil {
		t.Fatal("expected syncNodeLibrary to report persistence failure")
	}
	if snap, _ := svc.Node("win-reconn"); hasDownloadState(snap.Downloads, "offline-done", "done") {
		t.Fatal("persistence failure still committed done")
	}
	must(t, os.RemoveAll(svc.nodes.storePath))
	must(t, os.Rename(storeBackup, svc.nodes.storePath))
	pInfo := peer.Info()
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: "win-reconn", Peer: &pInfo}
	recoveredSnap := waitForRemoteNodeState(t, svc, "win-reconn", func(s NodeSnapshot) bool { return hasDownloadState(s.Downloads, "offline-done", "done") })
	if engines := ProjectNodeRegistry(recoveredSnap).Engines; len(engines) != 1 || engines[0].Name != "llama-cpp · b9000" {
		t.Fatalf("expected fresh engine after reconnect recovery, got %+v", engines)
	}
}
