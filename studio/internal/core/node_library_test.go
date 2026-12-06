package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNodeRegistryProjectsModelsEnginesAndRoots(t *testing.T) {
	peer := newMockNodePeer("node-lib", "linux/amd64")
	peer.responses[remote.MethodNodeModelRootsGet] = map[string]any{
		"primary_root": "/home/gpu/.local/share/inferyard/node/workspace/models",
		"extra_roots":  []string{"/mnt/models"},
	}
	peer.responses[remote.MethodNodeAssetsScan] = map[string]any{
		"definition": "asset-scan.v1",
		"models": []map[string]any{
			{
				"path":           "/home/gpu/.local/share/inferyard/node/workspace/models/qwen.gguf",
				"name":           "Qwen3-8B",
				"format":         "gguf",
				"size_bytes":     4096,
				"architecture":   "qwen3",
				"context_length": 32768,
				"available":      true,
				"reason":         nil,
			},
		},
		"engines": []map[string]any{
			{
				"path":         "/home/gpu/.local/share/inferyard/node/workspace/engines/llama-cpp-b8000/llama-server",
				"receipt":      "/home/gpu/.local/share/inferyard/node/workspace/engines/llama-cpp-b8000/engine-prepare.json",
				"family":       "llama-cpp",
				"version":      "b8000",
				"distribution": "b8000-cuda",
				"install_mode": "binary",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  100,
			},
			{
				"path":         "/home/gpu/.local/share/inferyard/node/workspace/engines/vllm-latest/installation.json",
				"receipt":      "/home/gpu/.local/share/inferyard/node/workspace/engines/vllm-latest/installation.json",
				"family":       "vllm",
				"version":      "0.6.0",
				"install_mode": "managed_venv",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  90,
			},
		},
		"roots": []map[string]any{
			{
				"path":             "/home/gpu/.local/share/inferyard/node/workspace/models",
				"kind":             "models",
				"disk_usage_bytes": 4096,
				"disk_free_bytes":  999999,
			},
		},
		"total_model_bytes":   4096,
		"model_requests_sent": 0,
	}
	hub := newMockRemoteHub()
	hub.peers[peer.NodeID()] = peer
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "node-lib", func(snap NodeSnapshot) bool {
		return snap.AssetsSnapshot.Parsed != nil && len(snap.AssetsSnapshot.Parsed.Models) == 1 && snap.Record.ModelsRoot != ""
	})

	reg, apiErr := svc.NodeRegistry("node-lib")
	if apiErr != nil {
		t.Fatalf("NodeRegistry failed: %+v", apiErr)
	}
	if len(reg.Models) != 1 || reg.Models[0].Name != "Qwen3-8B" || !reg.Models[0].Deletable {
		t.Fatalf("unexpected projected models: %+v", reg.Models)
	}
	if reg.TotalModelBytes != 4096 || reg.DiskFreeBytes == nil || *reg.DiskFreeBytes != 999999 {
		t.Fatalf("unexpected storage metrics: total=%d free=%v", reg.TotalModelBytes, reg.DiskFreeBytes)
	}
	if len(reg.Engines) != 2 {
		t.Fatalf("expected 2 engines, got %+v", reg.Engines)
	}
	if reg.Engines[0].Family != "llama-cpp" || reg.Engines[0].Version != "b8000" || !reg.Engines[0].Managed {
		t.Fatalf("unexpected binary engine projection: %+v", reg.Engines[0])
	}
	if reg.Engines[1].Family != "vllm" || reg.Engines[1].Kind != "local_installation" || reg.Engines[1].InstallMode != "managed_venv" {
		t.Fatalf("unexpected venv engine projection: %+v", reg.Engines[1])
	}
}

func TestCheckAndUpdateNodeEngineUsesRemotePlatform(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/repos/ggml-org/llama.cpp/releases/latest"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "b99999",
				"html_url": "https://github.com/ggml-org/llama.cpp/releases/tag/b99999",
				"assets": []map[string]any{
					{
						"name":                 "llama-b99999-bin-ubuntu-x64.tar.gz",
						"browser_download_url": "https://github.com/ggml-org/llama.cpp/releases/download/b99999/llama-b99999-bin-ubuntu-x64.tar.gz",
						"size":                 12345,
					},
				},
			})
		case strings.Contains(r.URL.Path, "/pypi/vllm/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"version": "0.99.0"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	peer := newMockNodePeer("node-upd", "linux/amd64")
	peer.responses[remote.MethodNodeAssetsScan] = map[string]any{
		"definition": "asset-scan.v1",
		"models":     []any{},
		"engines": []map[string]any{
			{
				"path":         "/srv/workspace/engines/llama-cpp-b8000/llama-server",
				"receipt":      "/srv/workspace/engines/llama-cpp-b8000/engine-prepare.json",
				"family":       "llama-cpp",
				"version":      "b8000",
				"distribution": "b8000-cpu",
				"install_mode": "binary",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  100,
			},
			{
				"path":         "/srv/workspace/engines/vllm-latest/installation.json",
				"receipt":      "/srv/workspace/engines/vllm-latest/installation.json",
				"family":       "vllm",
				"version":      "0.6.0",
				"install_mode": "managed_venv",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  90,
			},
		},
		"model_requests_sent": 0,
	}
	peer.responses[remote.MethodNodeDownloadStart] = map[string]any{
		"task_id": "dl-1",
		"kind":    "engine",
		"title":   "upgrade",
		"state":   "queued",
	}
	hub := newMockRemoteHub()
	hub.peers[peer.NodeID()] = peer
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "node-upd", func(snap NodeSnapshot) bool {
		return snap.AssetsSnapshot.Parsed != nil && len(snap.AssetsSnapshot.Parsed.Engines) == 2
	})
	svc.engineUpdater.opts.GitHubAPIBase = srv.URL
	svc.engineUpdater.opts.PyPIAPIBase = srv.URL
	svc.engineUpdater.opts.AllowInsecureHTTP = true

	status, apiErr := svc.CheckNodeEngineUpdates(context.Background(), "node-upd")
	if apiErr != nil {
		t.Fatalf("CheckNodeEngineUpdates failed: %+v", apiErr)
	}
	if status.UpdatableCount != 2 {
		t.Fatalf("expected 2 updatable engines, got %+v", status)
	}
	llamaInfo := status.Updates["llama-cpp · b8000-cpu"]
	if !llamaInfo.HasUpdate || llamaInfo.LatestVersion != "b99999" || !llamaInfo.CanOneClickUpdate() {
		t.Fatalf("unexpected llama update info: %+v", llamaInfo)
	}
	vllmInfo := status.Updates["vllm · 0.6.0"]
	if !vllmInfo.HasUpdate || vllmInfo.Action != EngineUpdateActionVenv {
		t.Fatalf("unexpected vllm update info: %+v", vllmInfo)
	}

	llamaReq, apiErr := svc.BuildNodeEngineUpdateRequest("node-upd", "llama-cpp · b8000-cpu")
	if apiErr != nil {
		t.Fatalf("BuildNodeEngineUpdateRequest llama failed: %+v", apiErr)
	}
	if _, apiErr = svc.StartNodeDownload(context.Background(), "node-upd", llamaReq); apiErr != nil {
		t.Fatalf("StartNodeDownload llama failed: %+v", apiErr)
	}
	var binParams NodeDownloadStartRequest
	binParams = nodeRPCParams[NodeDownloadStartRequest](t, peer, remote.MethodNodeDownloadStart)
	if !binParams.Upgrade || binParams.ReplacePath != "/srv/workspace/engines/llama-cpp-b8000/llama-server" || binParams.SourceURL == "" {
		t.Fatalf("unexpected binary upgrade params: %+v", binParams)
	}

	vllmReq, apiErr := svc.BuildNodeEngineUpdateRequest("node-upd", "vllm · 0.6.0")
	if apiErr != nil {
		t.Fatalf("BuildNodeEngineUpdateRequest vllm failed: %+v", apiErr)
	}
	if _, apiErr = svc.StartNodeDownload(context.Background(), "node-upd", vllmReq); apiErr != nil {
		t.Fatalf("StartNodeDownload vllm failed: %+v", apiErr)
	}
	venvParams := nodeRPCParams[NodeDownloadStartRequest](t, peer, remote.MethodNodeDownloadStart)
	if !venvParams.Upgrade || venvParams.InstallMode != "managed_venv" || venvParams.ReplacePath != "/srv/workspace/engines/vllm-latest/installation.json" || len(venvParams.Packages) != 1 || venvParams.Packages[0] != "vllm" || len(venvParams.WheelURLs) != 0 {
		t.Fatalf("unexpected venv upgrade params: %+v", venvParams)
	}
}

func TestRemoteEngineUpdateIsolationAndEdgeCases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/pypi/vllm/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"version": "0.99.0"},
			})
		case strings.Contains(r.URL.Path, "/repos/ggml-org/llama.cpp/releases/latest"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "b99999",
				"assets": []map[string]any{
					{
						"name":                 "llama-b99999-bin-ubuntu-x64.tar.gz",
						"browser_download_url": "https://github.com/ggml-org/llama.cpp/releases/download/b99999/llama-b99999-bin-ubuntu-x64.tar.gz",
						"size":                 100,
					},
					{
						"name":                 "llama-b99999-bin-ubuntu-x64-cuda.tar.gz",
						"browser_download_url": "https://github.com/ggml-org/llama.cpp/releases/download/b99999/llama-b99999-bin-ubuntu-x64-cuda.tar.gz",
						"size":                 200,
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	peerA := newMockNodePeer("node-a", "linux/amd64")
	peerA.responses[remote.MethodNodeAssetsScan] = map[string]any{
		"definition": "asset-scan.v1",
		"models":     []any{},
		"engines": []map[string]any{
			{
				"path":         "/srv/engines/llama-cpu/llama-server",
				"family":       "llama-cpp",
				"version":      "b99999",
				"distribution": "b99999-cpu",
				"install_mode": "binary",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  120,
			},
			{
				"path":         "/srv/engines/llama-cuda/llama-server",
				"family":       "llama-cpp",
				"version":      "b8000",
				"distribution": "b8000-cuda",
				"install_mode": "binary",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  110,
			},
			{
				"path":         "/srv/engines/vllm-ro/installation.json",
				"family":       "vllm",
				"version":      "0.6.0",
				"install_mode": "managed_venv",
				"managed":      true,
				"deletable":    false,
				"modified_ns":  100,
			},
			{
				"path":         "/srv/engines/polystrata/installation.json",
				"family":       "polystrata",
				"version":      "0.1.0",
				"install_mode": "binary",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  90,
			},
		},
		"model_requests_sent": 0,
	}
	peerB := newMockNodePeer("node-b", "darwin/arm64")
	peerB.responses[remote.MethodNodeAssetsScan] = map[string]any{
		"definition":          "asset-scan.v1",
		"models":              []any{},
		"engines":             []any{},
		"model_requests_sent": 0,
	}
	hub := newMockRemoteHub()
	hub.peers[peerA.NodeID()] = peerA
	hub.peers[peerB.NodeID()] = peerB
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "node-a", func(snap NodeSnapshot) bool {
		return snap.AssetsSnapshot.Parsed != nil && len(snap.AssetsSnapshot.Parsed.Engines) == 4
	})
	svc.engineUpdater.opts.Platform = "darwin/arm64"
	svc.engineUpdater.opts.GitHubAPIBase = srv.URL
	svc.engineUpdater.opts.PyPIAPIBase = srv.URL
	svc.engineUpdater.opts.AllowInsecureHTTP = true

	statusA, apiErr := svc.CheckNodeEngineUpdates(context.Background(), "node-a")
	if apiErr != nil {
		t.Fatalf("CheckNodeEngineUpdates node-a failed: %+v", apiErr)
	}
	cudaInfo := statusA.Updates["llama-cpp · b8000-cuda"]
	if !cudaInfo.HasUpdate || cudaInfo.LatestInstalled || !cudaInfo.CanOneClickUpdate() {
		t.Fatalf("expected outdated CUDA build to remain updatable: %+v", cudaInfo)
	}
	if !strings.Contains(cudaInfo.DownloadURL, "cuda") {
		t.Fatalf("expected Linux CUDA build to pick CUDA asset, got %q", cudaInfo.DownloadURL)
	}
	if statusA.UpdatableCount != 3 {
		t.Fatalf("expected UpdatableCount=3 (cuda llama-cpp + vllm + polystrata), got %+v", statusA)
	}
	onlyCPUAndCUDA := map[string]EngineUpdateInfo{
		"llama-cpp · b99999-cpu": statusA.Updates["llama-cpp · b99999-cpu"],
		"llama-cpp · b8000-cuda": statusA.Updates["llama-cpp · b8000-cuda"],
	}
	if got := countUpdatableEngineTargets(onlyCPUAndCUDA); got != 1 {
		t.Fatalf("expected CPU-latest + CUDA-outdated count=1, got %d", got)
	}
	peerA.responses[remote.MethodNodeDownloadStart] = map[string]any{"task_id": "dl-cuda", "kind": "engine", "title": "cuda", "state": "queued"}
	cudaReq, apiErr := svc.BuildNodeEngineUpdateRequest("node-a", "llama-cpp · b8000-cuda")
	if apiErr != nil {
		t.Fatalf("BuildNodeEngineUpdateRequest CUDA failed: %+v", apiErr)
	}
	if _, apiErr = svc.StartNodeDownload(context.Background(), "node-a", cudaReq); apiErr != nil {
		t.Fatalf("StartNodeDownload CUDA failed: %+v", apiErr)
	}
	cudaParams := nodeRPCParams[NodeDownloadStartRequest](t, peerA, remote.MethodNodeDownloadStart)
	if !strings.HasSuffix(cudaParams.OutName, "-cuda") || !strings.Contains(cudaParams.SourceURL, "cuda") {
		t.Fatalf("expected -cuda out_name and cuda source_url, got %+v", cudaParams)
	}
	roVllm := statusA.Updates["vllm · 0.6.0"]
	if roVllm.CanOneClickUpdate() {
		t.Fatalf("non-deletable venv must not be one-click updatable: %+v", roVllm)
	}
	psInfo := statusA.Updates["polystrata · 0.1.0"]
	if psInfo.CanOneClickUpdate() {
		t.Fatalf("remote polystrata must not be one-click updatable: %+v", psInfo)
	}
	statusB := svc.NodeEngineUpdates("node-b")
	if statusB.State != EngineUpdateCheckIdle || statusB.CheckedAt != nil {
		t.Fatalf("node-b update check state polluted by node-a: %+v", statusB)
	}
}
