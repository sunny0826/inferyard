package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
	"slices"
	"testing"
)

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

func TestRemoteServicePreservesQuantizationAcrossScanOrder(t *testing.T) {
	scan := inferyard.AssetScan{
		Models: []inferyard.ScannedModel{
			{Name: "Qwen", Path: "/models/Qwen-Q3.gguf", Format: "gguf", Available: true},
			{Name: "Qwen", Path: "/models/Qwen-Q4.gguf", Format: "gguf", Available: true},
			{Name: "Qwen", Path: "/extra/Qwen-Q3.gguf", Format: "gguf", Available: true},
		},
		Engines: []inferyard.ScannedEngine{{Family: "polystrata", Path: "/engine/polystrata"}},
	}
	node := NodeSnapshot{AssetsSnapshot: AssetsState{Parsed: &scan}}
	reg := ProjectNodeRegistry(node)
	for range 2 {
		for _, choice := range reg.Models {
			req := StandaloneStartRequest{Model: choice.Name, Engine: reg.Engines[0].Name}
			got, _, _, _, _, _, _, err := resolveRemoteServiceAssets(node, req)
			if err != nil || got != choice.Path {
				t.Fatalf("selected %q, resolved %q (%v)", choice.Path, got, err)
			}
		}
		scan.Models = append(scan.Models[1:], scan.Models[0])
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
