package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func newMockReleaseAPIServer(t *testing.T, routes map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for substr, body := range routes {
			if strings.Contains(r.URL.Path, substr) {
				_ = json.NewEncoder(w).Encode(body)
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNodeRegistryProjectsModelsEnginesAndRoots(t *testing.T) {
	svc, _, _, _ := newTestNodeEnv(t, "node-lib", "linux/amd64", func(p *mockNodePeer) {
		p.responses[remote.MethodNodeModelRootsGet] = map[string]any{"primary_root": "/home/gpu/.local/share/inferyard/node/workspace/models", "extra_roots": []string{"/mnt/models"}}
		p.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(
			[]map[string]any{{"path": "/home/gpu/.local/share/inferyard/node/workspace/models/qwen.gguf", "name": "Qwen3-8B", "format": "gguf", "size_bytes": 4096, "architecture": "qwen3", "context_length": 32768, "available": true, "reason": nil}},
			[]map[string]any{
				{"path": "/home/gpu/.local/share/inferyard/node/workspace/engines/llama-cpp-b8000/llama-server", "receipt": "/home/gpu/.local/share/inferyard/node/workspace/engines/llama-cpp-b8000/engine-prepare.json", "family": "llama-cpp", "version": "b8000", "distribution": "b8000-cuda", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 100},
				{"path": "/home/gpu/.local/share/inferyard/node/workspace/engines/vllm-latest/installation.json", "receipt": "/home/gpu/.local/share/inferyard/node/workspace/engines/vllm-latest/installation.json", "family": "vllm", "version": "0.6.0", "install_mode": "managed_venv", "managed": true, "deletable": true, "modified_ns": 90},
			},
			map[string]any{"path": "/home/gpu/.local/share/inferyard/node/workspace/models", "kind": "models", "disk_usage_bytes": 4096, "disk_free_bytes": 999999},
		)
	})
	waitForRemoteNodeState(t, svc, "node-lib", func(s NodeSnapshot) bool {
		return s.AssetsSnapshot.Parsed != nil && len(s.AssetsSnapshot.Parsed.Models) == 1 && s.Record.ModelsRoot != ""
	})

	reg, apiErr := svc.NodeRegistry("node-lib")
	mustAPI(t, apiErr)
	if len(reg.Models) != 1 || reg.Models[0].Name != "Qwen3-8B" || !reg.Models[0].Deletable {
		t.Fatalf("unexpected projected models: %+v", reg.Models)
	}
	if reg.TotalModelBytes != 4096 || reg.DiskFreeBytes == nil || *reg.DiskFreeBytes != 999999 {
		t.Fatalf("unexpected storage metrics: total=%d free=%v", reg.TotalModelBytes, reg.DiskFreeBytes)
	}
	if len(reg.Engines) != 2 || reg.Engines[0].Family != "llama-cpp" || reg.Engines[0].Version != "b8000" || !reg.Engines[0].Managed ||
		reg.Engines[1].Family != "vllm" || reg.Engines[1].Kind != "local_installation" || reg.Engines[1].InstallMode != "managed_venv" {
		t.Fatalf("unexpected engine projections: %+v", reg.Engines)
	}
}

func TestCheckAndUpdateNodeEngineUsesRemotePlatform(t *testing.T) {
	srv := newMockReleaseAPIServer(t, map[string]any{
		"/repos/ggml-org/llama.cpp/releases/latest": map[string]any{
			"tag_name": "b99999", "html_url": "https://github.com/ggml-org/llama.cpp/releases/tag/b99999",
			"assets": []map[string]any{{"name": "llama-b99999-bin-ubuntu-x64.tar.gz", "browser_download_url": "https://github.com/ggml-org/llama.cpp/releases/download/b99999/llama-b99999-bin-ubuntu-x64.tar.gz", "size": 12345}},
		},
		"/pypi/vllm/json": map[string]any{"info": map[string]any{"version": "0.99.0"}},
	})
	svc, _, peer, _ := newTestNodeEnv(t, "node-upd", "linux/amd64", func(p *mockNodePeer) {
		p.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(nil, []map[string]any{
			{"path": "/srv/workspace/engines/llama-cpp-b8000/llama-server", "receipt": "/srv/workspace/engines/llama-cpp-b8000/engine-prepare.json", "family": "llama-cpp", "version": "b8000", "distribution": "b8000-cpu", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 100},
			{"path": "/srv/workspace/engines/vllm-latest/installation.json", "receipt": "/srv/workspace/engines/vllm-latest/installation.json", "family": "vllm", "version": "0.6.0", "install_mode": "managed_venv", "managed": true, "deletable": true, "modified_ns": 90},
		})
		p.responses[remote.MethodNodeDownloadStart] = map[string]any{"task_id": "dl-1", "kind": "engine", "title": "upgrade", "state": "queued"}
	})
	waitForRemoteNodeState(t, svc, "node-upd", func(s NodeSnapshot) bool {
		return s.AssetsSnapshot.Parsed != nil && len(s.AssetsSnapshot.Parsed.Engines) == 2
	})
	svc.engineUpdater.opts.GitHubAPIBase, svc.engineUpdater.opts.PyPIAPIBase, svc.engineUpdater.opts.AllowInsecureHTTP = srv.URL, srv.URL, true

	status, apiErr := svc.CheckNodeEngineUpdates(context.Background(), "node-upd")
	mustAPI(t, apiErr)
	if status.UpdatableCount != 2 {
		t.Fatalf("expected 2 updatable engines, got %+v", status)
	}
	if llama := status.Updates["llama-cpp · b8000-cpu"]; !llama.HasUpdate || llama.LatestVersion != "b99999" || !llama.CanOneClickUpdate() {
		t.Fatalf("unexpected llama update info: %+v", llama)
	}
	if vllm := status.Updates["vllm · 0.6.0"]; !vllm.HasUpdate || vllm.Action != EngineUpdateActionVenv {
		t.Fatalf("unexpected vllm update info: %+v", vllm)
	}

	llamaReq, apiErr := svc.BuildNodeEngineUpdateRequest("node-upd", "llama-cpp · b8000-cpu")
	mustAPI(t, apiErr)
	_, apiErr = svc.StartNodeDownload(context.Background(), "node-upd", llamaReq)
	mustAPI(t, apiErr)
	if p := nodeRPCParams[NodeDownloadStartRequest](t, peer, remote.MethodNodeDownloadStart); !p.Upgrade || p.ReplacePath != "/srv/workspace/engines/llama-cpp-b8000/llama-server" || p.SourceURL == "" {
		t.Fatalf("unexpected binary upgrade params: %+v", p)
	}

	vllmReq, apiErr := svc.BuildNodeEngineUpdateRequest("node-upd", "vllm · 0.6.0")
	mustAPI(t, apiErr)
	_, apiErr = svc.StartNodeDownload(context.Background(), "node-upd", vllmReq)
	mustAPI(t, apiErr)
	if p := nodeRPCParams[NodeDownloadStartRequest](t, peer, remote.MethodNodeDownloadStart); !p.Upgrade || p.InstallMode != "managed_venv" || p.ReplacePath != "/srv/workspace/engines/vllm-latest/installation.json" || !slices.Equal(p.Packages, []string{"vllm"}) || len(p.WheelURLs) != 0 {
		t.Fatalf("unexpected venv upgrade params: %+v", p)
	}
}

func TestRemoteEngineUpdateIsolationAndEdgeCases(t *testing.T) {
	srv := newMockReleaseAPIServer(t, map[string]any{
		"/pypi/vllm/json": map[string]any{"info": map[string]any{"version": "0.99.0"}},
		"/repos/ggml-org/llama.cpp/releases/latest": map[string]any{
			"tag_name": "b99999",
			"assets": []map[string]any{
				{"name": "llama-b99999-bin-ubuntu-x64.tar.gz", "browser_download_url": "https://github.com/ggml-org/llama.cpp/releases/download/b99999/llama-b99999-bin-ubuntu-x64.tar.gz", "size": 100},
				{"name": "llama-b99999-bin-ubuntu-x64-cuda.tar.gz", "browser_download_url": "https://github.com/ggml-org/llama.cpp/releases/download/b99999/llama-b99999-bin-ubuntu-x64-cuda.tar.gz", "size": 200},
			},
		},
	})
	peerA, peerB := newMockNodePeer("node-a", "linux/amd64"), newMockNodePeer("node-b", "darwin/arm64")
	peerA.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(nil, []map[string]any{
		{"path": "/srv/engines/llama-cpu/llama-server", "family": "llama-cpp", "version": "b99999", "distribution": "b99999-cpu", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 120},
		{"path": "/srv/engines/llama-cuda/llama-server", "family": "llama-cpp", "version": "b8000", "distribution": "b8000-cuda", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 110},
		{"path": "/srv/engines/vllm-ro/installation.json", "family": "vllm", "version": "0.6.0", "install_mode": "managed_venv", "managed": true, "deletable": false, "modified_ns": 100},
		{"path": "/srv/engines/polystrata/installation.json", "family": "polystrata", "version": "0.1.0", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 90},
	})
	peerB.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(nil, nil)
	hub := newMockRemoteHub()
	hub.peers[peerA.NodeID()], hub.peers[peerB.NodeID()] = peerA, peerB
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "node-a", func(s NodeSnapshot) bool {
		return s.AssetsSnapshot.Parsed != nil && len(s.AssetsSnapshot.Parsed.Engines) == 4
	})
	svc.engineUpdater.opts.Platform, svc.engineUpdater.opts.GitHubAPIBase, svc.engineUpdater.opts.PyPIAPIBase, svc.engineUpdater.opts.AllowInsecureHTTP = "darwin/arm64", srv.URL, srv.URL, true

	statusA, apiErr := svc.CheckNodeEngineUpdates(context.Background(), "node-a")
	mustAPI(t, apiErr)
	cudaInfo := statusA.Updates["llama-cpp · b8000-cuda"]
	if !cudaInfo.HasUpdate || cudaInfo.LatestInstalled || !cudaInfo.CanOneClickUpdate() || !strings.Contains(cudaInfo.DownloadURL, "cuda") {
		t.Fatalf("unexpected outdated CUDA build update info: %+v", cudaInfo)
	}
	if statusA.UpdatableCount != 3 {
		t.Fatalf("expected UpdatableCount=3, got %+v", statusA)
	}
	if got := countUpdatableEngineTargets(map[string]EngineUpdateInfo{
		"llama-cpp · b99999-cpu": statusA.Updates["llama-cpp · b99999-cpu"],
		"llama-cpp · b8000-cuda": cudaInfo,
	}); got != 1 {
		t.Fatalf("expected CPU-latest + CUDA-outdated count=1, got %d", got)
	}
	peerA.responses[remote.MethodNodeDownloadStart] = map[string]any{"task_id": "dl-cuda", "kind": "engine", "title": "cuda", "state": "queued"}
	cudaReq, apiErr := svc.BuildNodeEngineUpdateRequest("node-a", "llama-cpp · b8000-cuda")
	mustAPI(t, apiErr)
	_, apiErr = svc.StartNodeDownload(context.Background(), "node-a", cudaReq)
	mustAPI(t, apiErr)
	if p := nodeRPCParams[NodeDownloadStartRequest](t, peerA, remote.MethodNodeDownloadStart); !strings.HasSuffix(p.OutName, "-cuda") || !strings.Contains(p.SourceURL, "cuda") {
		t.Fatalf("expected -cuda out_name and cuda source_url, got %+v", p)
	}
	if statusA.Updates["vllm · 0.6.0"].CanOneClickUpdate() || statusA.Updates["polystrata · 0.1.0"].CanOneClickUpdate() {
		t.Fatalf("non-deletable venv or remote polystrata must not be one-click updatable: %+v", statusA.Updates)
	}
	if statusB := svc.NodeEngineUpdates("node-b"); statusB.State != EngineUpdateCheckIdle || statusB.CheckedAt != nil {
		t.Fatalf("node-b update check state polluted by node-a: %+v", statusB)
	}
}

func TestRemoteDarwinVLLMPicksRemotePythonMinorWheel(t *testing.T) {
	srv := newMockReleaseAPIServer(t, map[string]any{
		"/repos/vllm-project/vllm/releases/latest": map[string]any{
			"tag_name": "v0.99.0",
			"assets": []map[string]any{
				{"name": "vllm-0.99.0+cpu-cp312-cp312-macosx_11_0_arm64.whl", "browser_download_url": "https://example.invalid/vllm-cp312.whl"},
				{"name": "vllm-0.99.0+cpu-cp313-cp313-macosx_11_0_arm64.whl", "browser_download_url": "https://example.invalid/vllm-cp313.whl"},
			},
		},
		"/repos/vllm-project/vllm-metal/releases/latest": map[string]any{
			"tag_name": "v0.99.0",
			"assets": []map[string]any{
				{"name": "vllm_metal-0.99.0-cp312-cp312-macosx_15_0_arm64.whl", "browser_download_url": "https://example.invalid/metal-cp312.whl"},
				{"name": "vllm_metal-0.99.0-cp313-cp313-macosx_15_0_arm64.whl", "browser_download_url": "https://example.invalid/metal-cp313.whl"},
			},
		},
	})
	svc, _, _, _ := newTestNodeEnv(t, "node-mac", "darwin/arm64", func(p *mockNodePeer) {
		p.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(nil, []map[string]any{
			{"path": "/Users/mac/engines/vllm/installation.json", "family": "vllm", "version": "0.8.0", "install_mode": "managed_venv", "python": "3.13", "managed": true, "deletable": true, "modified_ns": 100},
		})
	})
	waitForRemoteNodeState(t, svc, "node-mac", func(s NodeSnapshot) bool {
		return s.AssetsSnapshot.Parsed != nil && len(s.AssetsSnapshot.Parsed.Engines) == 1
	})
	svc.engineUpdater.opts.Platform, svc.engineUpdater.opts.GitHubAPIBase, svc.engineUpdater.opts.AllowInsecureHTTP = "linux/amd64", srv.URL, true

	status, apiErr := svc.CheckNodeEngineUpdates(context.Background(), "node-mac")
	mustAPI(t, apiErr)
	info := status.Updates["vllm · 0.8.0"]
	if !info.CanOneClickUpdate() || len(info.WheelURLs) != 2 || !strings.Contains(info.WheelURLs[0], "cp313") || !strings.Contains(info.WheelURLs[1], "cp313") {
		t.Fatalf("expected cp313 wheels for remote darwin Python 3.13, got %+v", info)
	}
	for _, tc := range []struct {
		urls  []string
		minor string
		want  bool
	}{
		{info.WheelURLs, "12", false},
		{[]string{"https://example.invalid/vllm-0.99.0-cp313-abi3-macosx_11_0_arm64.whl"}, "12", false},
		{[]string{"https://example.invalid/vllm-0.99.0-cp38-abi3-macosx_11_0_arm64.whl"}, "12", true},
		{info.WheelURLs, "13", true},
	} {
		if wheelsMatchPythonMinor(tc.urls, tc.minor) != tc.want {
			t.Fatalf("wheelsMatchPythonMinor(%v, %q) != %v", tc.urls, tc.minor, tc.want)
		}
	}
	if fam, ok := DefaultEngineCatalog().FamilyByID("polystrata"); ok {
		if url, _, _, _ := catalogDirectArtifactFor(fam, "", "linux/amd64", false); url == "" {
			t.Fatal("expected polystrata catalog artifact to remain available when wantCUDA=false")
		}
	}
}

func TestRemoteNodeWorkspaceSetCachesDownloadDirectory(t *testing.T) {
	ctx := context.Background()
	svc, _, peer, _ := newTestNodeEnv(t, "gpu", "windows/amd64", func(p *mockNodePeer) {
		setNodeResponse(p, remote.MethodNodeModelRootsGet, NodeModelRoots{PrimaryRoot: `C:\ws\models`, WorkspaceRoot: `C:\ws`})
		setNodeResponse(p, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
	})
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.AssetsSnapshot.Parsed != nil && !s.Refreshing })
	if _, e := svc.SetNodeWorkspace(ctx, "gpu", " "); e == nil || e.Code != "invalid_request" {
		t.Fatalf("blank workspace accepted: %v", e)
	}
	want := NodeModelRoots{PrimaryRoot: `D:\AI\models`, ExtraRoots: []string{`C:\ws\models`}, WorkspaceRoot: `D:\AI`}
	setNodeResponse(peer, remote.MethodNodeWorkspaceSet, want)
	scans := len(peer.methodCalls(remote.MethodNodeAssetsScan))
	roots, e := svc.SetNodeWorkspace(ctx, "gpu", `D:\AI`)
	params := nodeRPCParams[map[string]string](t, peer, remote.MethodNodeWorkspaceSet)
	records, _, err := loadNodeStore(svc.nodes.storePath)
	if e != nil || err != nil || params["path"] != `D:\AI` || roots.WorkspaceRoot != want.WorkspaceRoot {
		t.Fatalf("workspace set = %+v, %v, wire = %+v", roots, e, params)
	}
	if got := records["gpu"]; got.WorkspaceRoot != `D:\AI` || got.ModelsRoot != want.PrimaryRoot || !slices.Equal(got.ExtraModelsRoots, want.ExtraRoots) {
		t.Fatalf("cached record = %+v", got)
	}
	if len(peer.methodCalls(remote.MethodNodeAssetsScan)) <= scans {
		t.Fatal("workspace change did not refresh remote assets")
	}
}

func TestRemoteLibraryUsesNodeDeletableVerdictFromRawScan(t *testing.T) {
	snap := NodeSnapshot{Record: NodeRecord{ModelsRoot: `D:\AI\models`}}
	snap.AssetsSnapshot.Snapshot = json.RawMessage(`{"definition":"asset-scan.v1","engines":[],"model_requests_sent":0,"models":[
		{"path":"C:\\old\\models\\a.gguf","format":"gguf","available":true,"deletable":true},
		{"path":"D:\\AI\\models\\b.gguf","format":"gguf","available":true,"deletable":false},
		{"path":"D:\\AI\\models\\c.gguf","format":"gguf","available":true}]}`)
	reg, _, _ := projectNodeRegistry(snap)
	if reg.ScanIncomplete || len(reg.Models) != 3 || !slices.Equal([]bool{reg.Models[0].Deletable, reg.Models[1].Deletable, reg.Models[2].Deletable}, []bool{true, false, true}) {
		t.Fatalf("unexpected deletable verdict: %+v", reg)
	}
}

func TestRefreshNodeAssetsRequestsEngineMetadata(t *testing.T) {
	svc, _, peer, _ := newTestNodeEnv(t, "node-meta", "linux/amd64", func(p *mockNodePeer) {
		p.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(nil, []map[string]any{
			{"path": "/opt/engines/llama-cpp-b8508/llama-server", "receipt": "/opt/engines/llama-cpp-b8508/engine-prepare.json", "family": "llama-cpp", "version": "b8508", "distribution": "b8508-cuda", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 1764400000000000000},
		})
	})
	state, apiErr := svc.RefreshNodeAssets(context.Background(), "node-meta")
	mustAPI(t, apiErr)
	if state.Parsed == nil || len(state.Parsed.Engines) != 1 || state.Parsed.Engines[0].Version != "b8508" || state.Parsed.Engines[0].Distribution != "b8508-cuda" {
		t.Fatalf("unexpected engine metadata: %+v", state.Parsed)
	}
	if params := nodeRPCParams[map[string]any](t, peer, remote.MethodNodeAssetsScan); params["include_engine_meta"] != true {
		t.Fatalf("expected include_engine_meta=true, got %+v", params)
	}
}

func TestRemoteEngineNamesStayStableAcrossCPUAndCUDABuilds(t *testing.T) {
	cpu := inferyard.ScannedEngine{Family: "llama-cpp", Version: "b1", Distribution: "b1-cpu", Path: "/e/cpu/llama-server"}
	cuda := inferyard.ScannedEngine{Family: "llama-cpp", Version: "b1", Distribution: "b1-cuda", Path: "/e/cuda/llama-server"}
	vllm := inferyard.ScannedEngine{Family: "vllm", Version: "0.31.0", Path: "/e/vllm/venv/bin/python3"}
	for _, order := range [][]inferyard.ScannedEngine{{cpu, cuda}, {cuda, cpu}} {
		seen, names := map[string]int{}, map[string]string{}
		for _, eng := range order {
			names[eng.Path] = remoteEngineDisplayName(eng, seen)
		}
		if names[cpu.Path] != "llama-cpp · b1-cpu" || names[cuda.Path] != "llama-cpp · b1-cuda" {
			t.Fatalf("names depend on scan order: %v", names)
		}
	}
	if got := remoteEngineDisplayName(vllm, map[string]int{}); got != "vllm · 0.31.0" {
		t.Fatalf("engine without distribution = %q", got)
	}
}
