package pages

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestRemoteLibraryUpgradeRetryDeleteAndDedup(t *testing.T) {
	// 1. Delete confirmation uses node-reported delete_path when present and keeps raw path for RPC.
	var pending pendingAssetDelete
	var dummy viewState
	dummy.openRemoteDeleteConfirm(&pending, "node-1", "model", "qwen-4b", "/srv/models/qwen-4b/qwen-4b.gguf", "/srv/models/qwen-4b", nil)
	if pending.path != "/srv/models/qwen-4b/qwen-4b.gguf" || pending.displayPath != "/srv/models/qwen-4b" {
		t.Fatalf("managed model confirm paths = (%q, %q)", pending.path, pending.displayPath)
	}
	dummy.openRemoteDeleteConfirm(&pending, "node-1", "model", "manual", "/srv/models/manual/a.gguf", "", nil)
	if pending.path != "/srv/models/manual/a.gguf" || pending.displayPath != "/srv/models/manual/a.gguf" {
		t.Fatalf("unreceipted model confirm paths = (%q, %q)", pending.path, pending.displayPath)
	}

	// 2. visibleRemoteDownloads keeps distinct failed variants and hides resolved failures after retry.
	tasks := []core.RemoteDownloadTask{
		{TaskID: "t-cpu", Kind: "engine", Title: "llama-cpp b9000", SourceURL: "https://example.invalid/cpu.tar.gz", State: "failed", StartedAt: "2026-01-01T00:00:01Z"},
		{TaskID: "t-cuda-fail", Kind: "engine", Title: "llama-cpp b9000", SourceURL: "https://example.invalid/cuda.tar.gz", State: "failed", StartedAt: "2026-01-01T00:00:02Z"},
		{TaskID: "t-cuda-ok", Kind: "engine", Title: "llama-cpp b9000", SourceURL: "https://example.invalid/cuda.tar.gz", OutPath: "/srv/engines/llama-cuda", State: "done", StartedAt: "2026-01-01T00:00:05Z"},
	}
	visible := visibleRemoteDownloads(tasks, nil)
	if len(visible) != 1 || visible[0].TaskID != "t-cpu" {
		t.Fatalf("visibleRemoteDownloads = %+v, want only unresolved t-cpu", visible)
	}

	// 3. activeEngineUpdateTaskActive isolates independent venv engines of same family.
	boolTrue := true
	node := core.NodeSnapshot{
		Record: core.NodeRecord{NodeID: "node-v", DisplayName: "Linux", OS: "linux", Arch: "amd64"},
		Online: true,
		AssetsSnapshot: core.AssetsState{
			Parsed: &inferyard.AssetScan{
				Engines: []inferyard.ScannedEngine{
					{Family: "vllm", Path: "/srv/engines/vllm-a/installation.json", Version: "0.7.0", Managed: &boolTrue, Deletable: &boolTrue},
					{Family: "vllm", Path: "/srv/engines/vllm-b/installation.json", Version: "0.7.0", Managed: &boolTrue, Deletable: &boolTrue},
				},
			},
		},
		Downloads: []core.RemoteDownloadTask{
			{TaskID: "dl-vllm-a", Kind: "engine", Title: "vllm 0.8.0", State: "downloading"},
		},
	}
	s := &viewState{
		nodes: nodeViewState{
			activeID:            "node-v",
			snapshots:           []core.NodeSnapshot{node},
			engineUpdateTargets: map[string]map[string]string{"node-v": {"dl-vllm-a": "vllm-a"}},
			downloadRequests: map[string]map[string]core.NodeDownloadStartRequest{
				"node-v": {
					"dl-vllm-a": {Kind: "engine", Family: "vllm", InstallMode: "managed_venv", Upgrade: true, ReplacePath: "/srv/engines/vllm-a/installation.json"},
				},
			},
		},
	}
	upd := core.EngineUpdateInfo{Family: "vllm", LatestVersion: "0.8.0", Action: core.EngineUpdateActionVenv, HasUpdate: true}
	if !s.activeEngineUpdateTaskActive(core.EngineAsset{Name: "vllm-a", Family: "vllm"}, upd) {
		t.Fatal("expected vllm-a to be marked active")
	}
	if s.activeEngineUpdateTaskActive(core.EngineAsset{Name: "vllm-b", Family: "vllm"}, upd) {
		t.Fatal("expected vllm-b NOT to be disabled by vllm-a update task")
	}

	// 4. Retry preserves Upgrade/ReplacePath and keeps Resume=false for managed_venv.
	retryReq, ok := s.nodeDownloadRetryRequest(node, node.Downloads[0])
	if !ok || !retryReq.Upgrade || retryReq.ReplacePath != "/srv/engines/vllm-a/installation.json" || retryReq.Resume {
		t.Fatalf("unexpected managed_venv retry request: ok=%v req=%+v", ok, retryReq)
	}

	// 5. remoteEngineRequestForTarget enforces version upgrade, explicit non-deletable isolation, and variant OutName.
	nodeLlama := core.NodeSnapshot{
		Record: core.NodeRecord{NodeID: "node-l", DisplayName: "Win", OS: "windows", Arch: "amd64"},
		AssetsSnapshot: core.AssetsState{
			Parsed: &inferyard.AssetScan{
				Engines: []inferyard.ScannedEngine{
					{Family: "llama-cpp", Distribution: "cpu", Version: "b8000", Path: `C:\engines\llama-cpu\llama-server.exe`, Managed: &boolTrue, Deletable: &boolTrue},
					{Family: "llama-cpp", Distribution: "cuda", Version: "b8500", Path: `C:\engines\llama-cuda\llama-server.exe`, Managed: &boolTrue, Deletable: &boolTrue},
				},
			},
		},
	}
	fam := core.EngineFamilyCatalog{ID: "llama-cpp", Name: "llama.cpp", ModelFormat: "gguf"}
	relNew := core.EngineRelease{ID: "b9000", Version: "b9000"}
	relOld := core.EngineRelease{ID: "b8200", Version: "b8200"}
	cudaBuild := core.EnginePlatformBuild{ID: "win-cuda", Platform: "windows/amd64", Variant: "CUDA 12", AcquireMode: "direct_download"}
	req, targetName, isUpgrade := remoteEngineRequestForTarget(nodeLlama, fam, relNew, cudaBuild, false, "")
	if !isUpgrade || !req.Upgrade || req.ReplacePath != `C:\engines\llama-cuda\llama-server.exe` || targetName == "" || req.OutName != "llama-cpp-b9000-cuda" {
		t.Fatalf("unexpected CUDA upgrade request: isUpgrade=%v target=%q req=%+v", isUpgrade, targetName, req)
	}
	// Downgrade must not be treated as upgrade.
	if reqDown, _, upDown := remoteEngineRequestForTarget(nodeLlama, fam, relOld, cudaBuild, false, ""); upDown || reqDown.Upgrade || reqDown.ReplacePath != "" {
		t.Fatalf("downgrade should not trigger upgrade: up=%v req=%+v", upDown, reqDown)
	}
	// Explicit non-deletable engine opening drawer must not hijack sibling managed engine.
	if reqExp, _, upExp := remoteEngineRequestForTarget(nodeLlama, fam, relNew, cudaBuild, true, ""); upExp || reqExp.Upgrade || reqExp.ReplacePath != "" {
		t.Fatalf("explicit non-deletable target must not auto-replace sibling engine: up=%v req=%+v", upExp, reqExp)
	}
	// Exact same version & variant is detected as already installed to prevent duplicate conflict.
	relSameCUDA := core.EngineRelease{ID: "b8500", Version: "b8500"}
	if !remoteEngineExactBuildInstalled(nodeLlama, fam, relSameCUDA, cudaBuild) {
		t.Fatal("expected exact CUDA build b8500 to be detected as installed")
	}
	cpuBuild := core.EnginePlatformBuild{ID: "win-cpu", Platform: "windows/amd64", Variant: "CPU", AcquireMode: "direct_download"}
	if remoteEngineExactBuildInstalled(nodeLlama, fam, relSameCUDA, cpuBuild) {
		t.Fatal("expected CPU build b8500 NOT to match installed CUDA b8500")
	}
}

func TestRemoteServicesUsesUnifiedParamsDrawerAndTunnelBar(t *testing.T) {
	s := remoteFormTestState("services", true)
	node := &s.nodes.snapshots[0]
	node.DeviceSnapshot.Snapshot = json.RawMessage(`{"hardware":{"memory_total_bytes":68719476736,"memory_available_bytes":51539607552,"gpu":{"devices":[{"memory_kind":"discrete","memory_total_bytes":25769803776,"memory_free_bytes":21474836480}]}}}`)
	node.AssetsSnapshot.Snapshot = json.RawMessage(`{"definition":"asset-scan.v1","models":[{"path":"/srv/models/Qwen3-8B.gguf","name":"Qwen3-8B","format":"gguf","size_bytes":5368709120,"context_length":32768,"available":true}],"engines":[{"path":"/srv/engines/llama-cpp-b8000/llama-server","family":"llama-cpp","version":"b8000","install_mode":"binary","managed":true,"deletable":true,"modified_ns":1}],"roots":[{"path":"/srv/models","kind":"models","disk_usage_bytes":5368709120,"disk_free_bytes":999999999}],"model_requests_sent":0}`)
	memGB := 5.2
	node.Services = []core.EngineState{{
		ServiceID:       "svc-remote-1",
		State:           "running",
		Origin:          core.EngineOriginStandalone,
		ModelName:       "Qwen3-8B",
		EngineName:      "llama-cpp · b8000",
		Family:          "llama-cpp",
		ContextSize:     16384,
		Port:            18090,
		Endpoint:        "http://127.0.0.1:18090",
		RuntimeMemoryGB: &memGB,
	}}
	updates := make(chan func(), 4)
	s.updateWindow = func(update func()) { updates <- update }
	var launchedNode string
	var launchedReq core.StandaloneStartRequest
	s.nodes.startTargetServiceFn = func(_ context.Context, nodeID string, req core.StandaloneStartRequest) (core.EngineState, *core.ApiError) {
		launchedNode, launchedReq = nodeID, req
		return core.EngineState{ServiceID: "svc-remote-2", State: "starting", ModelName: req.Model, EngineName: req.Engine}, nil
	}

	tt := ui.NewTester(s.view, 1280, 1400)
	tt.Frame()
	if !tt.HasText("Qwen3-8B") || !tt.HasText("5.2 GiB · 实测") || !tt.HasText(l10n.TR("nodes.tunnels.map_action")) {
		t.Fatalf("unified remote service card missing model, runtime memory, or tunnel bar: %v", tt.Texts())
	}
	if tt.HasText(l10n.TR("services.section.discovered")) {
		t.Fatal("remote services page must not render local discovered services section")
	}

	click(t, tt, l10n.TR("services.page.action.start_model"))
	tt.Frame()
	if !s.serviceParams.open || s.serviceParams.model != "Qwen3-8B" || s.serviceParams.engine != "llama-cpp · b8000" {
		t.Fatalf("unified params drawer did not populate remote assets: %+v", s.serviceParams)
	}
	s.serviceParams.lanAccess = true
	s.serviceParams.gpuLayersText = "24"
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("services.params.action.start"))
	select {
	case upd := <-updates:
		upd()
	case <-time.After(time.Second):
		t.Fatal("remote service launch did not complete")
	}
	if launchedNode != "node-a" || launchedReq.Model != "Qwen3-8B" || launchedReq.Engine != "llama-cpp · b8000" || !launchedReq.LANAccess || launchedReq.GPULayers == nil || *launchedReq.GPULayers != 24 {
		t.Fatalf("unexpected remote launch request: node=%q req=%+v", launchedNode, launchedReq)
	}
}
