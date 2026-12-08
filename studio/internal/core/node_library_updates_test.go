package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/core/version"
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
		if version.WheelsMatchPythonMinor(tc.urls, tc.minor) != tc.want {
			t.Fatalf("WheelsMatchPythonMinor(%v, %q) != %v", tc.urls, tc.minor, tc.want)
		}
	}
	if fam, ok := DefaultEngineCatalog().FamilyByID("polystrata"); ok {
		if url, _, _, _ := catalogDirectArtifactFor(fam, "", "linux/amd64", false); url == "" {
			t.Fatal("expected polystrata catalog artifact to remain available when wantCUDA=false")
		}
	}
}

func TestDarwinVLLMUpdateAlignsLaggingMetalAndReleaseListFallback(t *testing.T) {
	v34Core := map[string]any{"name": "vllm-0.34.0+cpu-cp38-abi3-macosx_11_0_arm64.whl", "browser_download_url": "https://github.com/vllm-project/vllm/releases/download/v0.34.0/vllm-0.34.0+cpu-cp38-abi3-macosx_11_0_arm64.whl", "size": 100}
	v35Core := map[string]any{"name": "vllm-0.35.0+cpu-cp38-abi3-macosx_11_0_arm64.whl", "browser_download_url": "https://github.com/vllm-project/vllm/releases/download/v0.35.0/vllm-0.35.0+cpu-cp38-abi3-macosx_11_0_arm64.whl", "size": 100}
	v34Metal := map[string]any{"name": "vllm_metal-0.34.0-cp312-cp312-macosx_15_0_arm64.whl", "browser_download_url": "https://github.com/vllm-project/vllm-metal/releases/download/v0.34.0/vllm_metal-0.34.0-cp312-cp312-macosx_15_0_arm64.whl", "size": 100}

	t.Run("vllm ahead of vllm-metal aligns to lagging tag", func(t *testing.T) {
		exactRoutes := map[string]any{
			"/repos/vllm-project/vllm/releases/latest":        map[string]any{"tag_name": "v0.35.0", "assets": []any{v35Core}},
			"/repos/vllm-project/vllm-metal/releases/latest":  map[string]any{"tag_name": "v0.34.0", "assets": []any{v34Metal}},
			"/repos/vllm-project/vllm/releases/tags/v0.34.0":  map[string]any{"tag_name": "v0.34.0", "assets": []any{v34Core}},
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body, ok := exactRoutes[r.URL.Path]; ok {
				_ = json.NewEncoder(w).Encode(body)
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)

		svc, _, _, _ := newTestNodeEnv(t, "node-vllm-lag", "darwin/arm64", func(p *mockNodePeer) {
			p.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(nil, []map[string]any{
				{"path": "/Users/mac/engines/vllm/installation.json", "family": "vllm", "version": "0.31.0+cpu", "install_mode": "managed_venv", "python": "3.12", "managed": true, "deletable": true, "modified_ns": 100},
			})
		})
		waitForRemoteNodeState(t, svc, "node-vllm-lag", func(s NodeSnapshot) bool {
			return s.AssetsSnapshot.Parsed != nil && len(s.AssetsSnapshot.Parsed.Engines) == 1
		})
		svc.engineUpdater.opts.GitHubAPIBase, svc.engineUpdater.opts.AllowInsecureHTTP = srv.URL, true

		status, apiErr := svc.CheckNodeEngineUpdates(context.Background(), "node-vllm-lag")
		mustAPI(t, apiErr)
		info := status.Updates["vllm · 0.31.0+cpu"]
		if !info.HasUpdate || !info.CanOneClickUpdate() || strings.TrimPrefix(info.LatestVersion, "v") != "0.34.0" || len(info.WheelURLs) != 2 {
			t.Fatalf("expected aligned v0.34.0 one-click update, got %+v", info)
		}
	})

	t.Run("latest release missing wheels falls back to previous matched release", func(t *testing.T) {
		exactRoutes := map[string]any{
			"/repos/vllm-project/vllm/releases/latest":       map[string]any{"tag_name": "v0.35.0", "assets": []any{v35Core}},
			"/repos/vllm-project/vllm-metal/releases/latest": map[string]any{"tag_name": "v0.35.0", "assets": []any{}},
			"/repos/vllm-project/vllm/releases": []any{
				map[string]any{"tag_name": "v0.35.0", "assets": []any{v35Core}},
				map[string]any{"tag_name": "v0.34.0", "assets": []any{v34Core}},
			},
			"/repos/vllm-project/vllm-metal/releases": []any{
				map[string]any{"tag_name": "v0.35.0", "assets": []any{}},
				map[string]any{"tag_name": "v0.34.0", "assets": []any{v34Metal}},
			},
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body, ok := exactRoutes[r.URL.Path]; ok {
				_ = json.NewEncoder(w).Encode(body)
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)

		svc, _, _, _ := newTestNodeEnv(t, "node-vllm-list", "darwin/arm64", func(p *mockNodePeer) {
			p.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(nil, []map[string]any{
				{"path": "/Users/mac/engines/vllm/installation.json", "family": "vllm", "version": "0.31.0+cpu", "install_mode": "managed_venv", "python": "3.12", "managed": true, "deletable": true, "modified_ns": 100},
			})
		})
		waitForRemoteNodeState(t, svc, "node-vllm-list", func(s NodeSnapshot) bool {
			return s.AssetsSnapshot.Parsed != nil && len(s.AssetsSnapshot.Parsed.Engines) == 1
		})
		svc.engineUpdater.opts.GitHubAPIBase, svc.engineUpdater.opts.AllowInsecureHTTP = srv.URL, true

		status, apiErr := svc.CheckNodeEngineUpdates(context.Background(), "node-vllm-list")
		mustAPI(t, apiErr)
		info := status.Updates["vllm · 0.31.0+cpu"]
		if !info.HasUpdate || !info.CanOneClickUpdate() || strings.TrimPrefix(info.LatestVersion, "v") != "0.34.0" {
			t.Fatalf("expected fallback to v0.34.0 with wheels, got %+v", info)
		}
	})
}
