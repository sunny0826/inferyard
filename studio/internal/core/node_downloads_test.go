package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRemoteNodeDownloadProgressCancellationAndCompletion(t *testing.T) {
	ctx := context.Background()
	svc, hub, peer, _ := newTestNodeEnv(t, "gpu", "linux/amd64", func(p *mockNodePeer) {
		setNodeResponse(p, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "model-1", Kind: "model", State: "queued"})
		setNodeResponse(p, remote.MethodNodeDownloadCancel, RemoteDownloadTask{TaskID: "model-1", Kind: "model", State: "cancelled"})
		setNodeResponse(p, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
	})
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.AssetsSnapshot.Parsed != nil && !s.Refreshing })
	svc.mu.Lock()
	svc.settings.DownloadSource, svc.settings.DownloadProxy = DownloadSourceHuggingFace, ptr("https://proxy.example.test")
	svc.mu.Unlock()

	started, e := svc.StartNodeDownload(ctx, "gpu", NodeDownloadStartRequest{Kind: "model", SourceURL: "https://huggingface.co/org/model"})
	params := nodeRPCParams[map[string]any](t, peer, remote.MethodNodeDownloadStart)
	if e != nil || started.TaskID != "model-1" || params["source"] != DownloadSourceHuggingFace || params["proxy_origin"] != "https://proxy.example.test" {
		t.Fatalf("download start = %+v, %v, wire = %+v", started, e, params)
	}
	emitPeerEvent(hub, "gpu", remote.EventDownloadUpdated, `{"download":{"task_id":"model-1","state":"downloading","downloaded_bytes":42}}`)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool {
		return len(s.Downloads) == 1 && s.Downloads[0].DownloadedBytes == 42 && s.Downloads[0].State == "downloading"
	})
	cancelled, e := svc.CancelNodeDownload(ctx, "gpu", started.TaskID)
	if e != nil || cancelled.State != "cancelled" || nodeRPCParams[map[string]string](t, peer, remote.MethodNodeDownloadCancel)["task_id"] != started.TaskID {
		t.Fatalf("cancel download = %+v, %v", cancelled, e)
	}
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"disk_free_bytes":42}`))
	_, unsub, cursor := svc.Bus.Subscribe()
	defer unsub()
	emitPeerEvent(hub, "gpu", remote.EventDownloadUpdated, `{"task_id":"model-2","state":"done"}`)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool {
		return len(s.Downloads) == 2 && s.Downloads[0].State == "cancelled" && s.Downloads[1].State == "done" &&
			strings.Contains(string(s.DeviceSnapshot.Snapshot), "disk_free_bytes") && !s.AssetsSnapshot.AssetsRefreshing
	})
	events, _, _ := svc.Bus.After(cursor)
	if !slices.ContainsFunc(events, func(ev Event) bool { return ev.Type == "node.download.updated" }) {
		t.Fatal("missing download update event")
	}
}

func TestRemoteEngineDownloadUsesTheNodeBuild(t *testing.T) {
	for _, f := range []struct{ platform, family, release, build string }{
		{"windows/amd64", "llama-cpp", "llama-cpp-prism-b10743", "engine-windows-cuda-x64"},
		{"darwin/arm64", "mlx-lm", "mlx-lm-0.32.2", "engine-mlx-lm-macos-arm64"},
		{"linux/amd64", "llama-cpp", "llama-cpp-prism-b12232", "engine-linux-x64"},
		{"linux/amd64", "llama-cpp", "llama-cpp-prism-b12232", "engine-linux-cuda-x64"},
		{"darwin/arm64", "llama-cpp", "llama-cpp-upstream-b12973", "engine-upstream-b12973-macos-arm64"},
		{"linux/amd64", "llama-cpp", "llama-cpp-upstream-b12973", "engine-upstream-b12973-linux-cuda-x64"},
		{"linux/amd64", "vllm", "vllm-0.31.0", "engine-vllm-linux-x64"},
	} {
		t.Run(f.platform+"/"+f.build, func(t *testing.T) {
			svc, _, peer, _ := newTestNodeEnv(t, "gpu", f.platform, func(p *mockNodePeer) {
				setNodeResponse(p, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "engine-1", Kind: "engine", State: "queued"})
			})
			req := NodeDownloadStartRequest{Kind: "engine", Family: f.family, ReleaseID: f.release, BuildID: f.build, TargetPlatform: "windows/arm64"}
			if _, e := svc.StartNodeDownload(t.Context(), "gpu", req); e == nil || e.Code != "invalid_request" || len(peer.methodCalls(remote.MethodNodeDownloadStart)) != 0 {
				t.Fatalf("wrong platform accepted: %v", e)
			}
			req.TargetPlatform = ""
			_, e := svc.StartNodeDownload(t.Context(), "gpu", req)
			mustAPI(t, e)
			wire := nodeRPCParams[NodeDownloadStartRequest](t, peer, remote.MethodNodeDownloadStart)
			_, release, build, e := remoteEngineBuild(ManagedEngineInstallRequest{Family: f.family, ReleaseID: f.release, BuildID: f.build, TargetPlatform: f.platform})
			if e != nil || wire.TargetPlatform != f.platform || wire.SourceURL != managedEngineSourceURL(release, build) ||
				wire.InstallMode != string(build.AcquireMode) || wire.RuntimeProfile != build.Profile {
				t.Fatalf("wrong engine build forwarded: %+v, %v", wire, e)
			}
			if build.ManagedSpec != nil && (wire.Python != build.ManagedSpec.Python || !slices.Equal(wire.Packages, build.ManagedSpec.Packages) || !slices.Equal(wire.WheelURLs, build.ManagedSpec.WheelURLs)) {
				t.Fatalf("managed build spec not forwarded: %+v", wire)
			}
			var wantRuntimes []NodeRuntimeArchive
			for _, a := range build.Artifacts {
				if a.Role == "runtime" {
					wantRuntimes = append(wantRuntimes, NodeRuntimeArchive{SourceURL: a.URL, ExpectedSHA256: a.SHA256, Bytes: a.Bytes})
				}
				if a.Role == "engine" && wire.ExpectedSHA256 != a.SHA256 {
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
	opts := enginePrepareOptions(entry.URL, "/tmp/cuda-out", true, "", nil)
	if opts.Source != entry.URL || opts.OutDir != "/tmp/cuda-out" || !opts.Resume || opts.ExpectedSHA256 != entry.SHA256 || len(opts.RuntimeSources) != len(runtimes) {
		t.Fatalf("unexpected enginePrepareOptions: %+v", opts)
	}
	for i, rt := range runtimes {
		if opts.RuntimeSources[i].URL != rt.URL || opts.RuntimeSources[i].ExpectedSHA256 != rt.SHA256 {
			t.Fatalf("missing runtime URL/SHA256 in opts[%d]: got %+v want %+v", i, opts.RuntimeSources[i], rt)
		}
	}
	if total, want := catalogTotalBytes(entry.URL), entry.Bytes+runtimes[0].Bytes+runtimes[1].Bytes; total == nil || *total != want {
		t.Fatalf("catalogTotalBytes = %v, want %d", total, want)
	}
}

func TestRemoteDownloadCompletionRefreshesAssetsBeforeExposingDone(t *testing.T) {
	ctx := context.Background()
	var gatePostDownloadScan, gatedOnce atomic.Bool
	scanEntered, releaseScan := make(chan struct{}), make(chan struct{})
	svc, hub, peer, _ := newTestNodeEnv(t, "win", "windows/amd64", func(p *mockNodePeer) {
		setNodeResponse(p, remote.MethodNodeAssetsScan, winEngineScanJSON("b9000", "b8500"))
		setNodeResponse(p, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "upgrade-1", Kind: "engine", State: "queued"})
		setNodeResponse(p, remote.MethodNodeDownloadCancel, RemoteDownloadTask{TaskID: "upgrade-1", Kind: "engine", State: "done"})
		p.beforeCall = func(callCtx context.Context, method string) error {
			if method == remote.MethodNodeAssetsScan && gatePostDownloadScan.Load() && gatedOnce.CompareAndSwap(false, true) {
				return waitOrCtx(callCtx, scanEntered, releaseScan)
			}
			return nil
		}
	})
	waitForRemoteNodeState(t, svc, "win", func(s NodeSnapshot) bool { return len(ProjectNodeRegistry(s).Engines) == 2 && !s.Refreshing })

	started, apiErr := svc.StartNodeDownload(ctx, "win", NodeDownloadStartRequest{
		Kind: "engine", Title: "llama-cpp b9000", Source: "github",
		SourceURL: "https://github.com/ggml-org/llama.cpp/releases/download/b9000/llama.zip",
		Family:    "llama-cpp", ReleaseID: "b9000", OutName: "llama-cpp-b9000", Upgrade: true,
		ReplacePath: `C:\ws\engines\llama-cpp-b8500\llama-server.exe`,
	})
	if apiErr != nil || started.TaskID != "upgrade-1" {
		t.Fatalf("StartNodeDownload = %+v, %v", started, apiErr)
	}

	gatePostDownloadScan.Store(true)
	setNodeResponse(peer, remote.MethodNodeAssetsScan, winEngineScanJSON("b9000"))
	emitPeerEvent(hub, "win", remote.EventDownloadUpdated, `{"download":{"task_id":"upgrade-1","kind":"engine","state":"done","percent":100}}`)
	waitChan(t, scanEntered, "post-download asset scan did not start")

	assertNotPrematureDone := func(via string) {
		t.Helper()
		if snap, _ := svc.Node("win"); hasDownloadState(snap.Downloads, "upgrade-1", "done") {
			close(releaseScan)
			t.Fatalf("download marked done via %s before post-download asset scan finished; engines=%+v", via, ProjectNodeRegistry(snap).Engines)
		}
	}
	assertNotPrematureDone("download.updated event")
	if _, err := svc.CancelNodeDownload(ctx, "win", "upgrade-1"); err != nil {
		close(releaseScan)
		t.Fatalf("CancelNodeDownload returned error: %+v", err)
	}
	assertNotPrematureDone("CancelNodeDownload reply")

	setNodeResponse(peer, remote.MethodNodeDownloadList, map[string]any{"downloads": []RemoteDownloadTask{{TaskID: "upgrade-1", Kind: "engine", State: "done"}}})
	svc.nodes.syncNodeDownloadsWithRefresh(ctx, "win", true)
	assertNotPrematureDone("syncNodeDownloads")

	close(releaseScan)
	doneSnap := waitForRemoteNodeState(t, svc, "win", func(s NodeSnapshot) bool { return hasDownloadState(s.Downloads, "upgrade-1", "done") })
	if engines := ProjectNodeRegistry(doneSnap).Engines; len(engines) != 1 || engines[0].Name != "llama-cpp · b9000" {
		t.Fatalf("expected upgraded engine llama-cpp · b9000 once done, got %+v", engines)
	}
}
