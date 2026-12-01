package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"slices"
	"strings"
	"testing"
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
