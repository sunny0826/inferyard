//go:build ui_debug && !release

package pages

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
)

const previewROCmNodeID = "node-linux-rocm"

const previewSnapshotWin4090 = `{
	"hardware": {
		"platform": "Windows",
		"os_version": "11",
		"cpu_model": "AMD Ryzen 9 7950X",
		"logical_cpus": 32,
		"architecture": "amd64",
		"cpu_features": { "avx2": true, "avx512f": true },
		"memory_total_bytes": 68719476736,
		"memory_available_bytes": 41875931136,
		"disk_free_bytes": 442918502400,
		"ac_online": true,
		"gpu": {
			"status": "observed",
			"devices": [{
				"name": "NVIDIA GeForce RTX 4090",
				"vendor": "nvidia",
				"arch_family": "Ada Lovelace",
				"driver_version": "572.16",
				"memory_total_bytes": 25769803776
			}]
		}
	},
	"starter_recommendation": {
		"definition": "starter-recommendation.v1",
		"status": "recommended",
		"engine": "polystrata",
		"backend": "cuda",
		"model_id": "polystrata-qwen38-coder-iq1-m",
		"model_title": "Qwen3.8-Flash-Next Coder (IQ1_M)",
		"family": "coder",
		"size": "IQ1_M",
		"engine_core": "strata",
		"model_format": "strata_pack",
		"fit_level": "fits",
		"recommended_context": 131072,
		"estimated_download_bytes": 58400000000,
		"estimated_ram_bytes": 34359738368,
		"tier": "best",
		"disk_free_bytes": 442918502400,
		"reason": "polystrata_hardware_fit",
		"alternatives": [
			{
				"engine": "polystrata",
				"backend": "cuda",
				"model_id": "polystrata-qwen36-ud-q4-k-m",
				"model_title": "Qwen3.6-35B-A3B (UD-Q4_K_M)",
				"family": "qwen36",
				"size": "UD-Q4_K_M",
				"engine_core": "strata-poly",
				"model_format": "gguf",
				"fit_level": "fits",
				"recommended_context": 131072,
				"estimated_download_bytes": 22663387424,
				"estimated_ram_bytes": 20401094656,
				"tier": "balanced"
			},
			{
				"engine": "llama-cpp",
				"backend": "cuda",
				"model_id": "model-qwen3-14b-q4km",
				"model_title": "Qwen3-14B-Q4_K_M (GGUF)",
				"family": "qwen3",
				"model_format": "gguf",
				"fit_level": "fits",
				"recommended_context": 32768,
				"estimated_download_bytes": 9019431321,
				"estimated_ram_bytes": 11274289152,
				"tier": "fallback"
			}
		]
	}
}`

const previewSnapshotLinuxH100 = `{
	"hardware": {
		"platform": "Linux",
		"os_version": "Ubuntu 24.04",
		"cpu_model": "AMD EPYC 9354 32-Core Processor",
		"logical_cpus": 64,
		"architecture": "amd64",
		"cpu_features": { "avx2": true, "avx512f": true },
		"memory_total_bytes": 549755813888,
		"memory_available_bytes": 498216206336,
		"disk_free_bytes": 1979120929996,
		"ac_online": true,
		"gpu": {
			"status": "observed",
			"devices": [
				{
					"name": "NVIDIA H100 PCIe",
					"vendor": "nvidia",
					"arch_family": "Hopper",
					"driver_version": "565.57.01",
					"memory_total_bytes": 85899345920
				},
				{
					"name": "NVIDIA H100 PCIe",
					"vendor": "nvidia",
					"arch_family": "Hopper",
					"driver_version": "565.57.01",
					"memory_total_bytes": 85899345920
				}
			]
		}
	},
	"starter_recommendation": {
		"definition": "starter-recommendation.v1",
		"status": "recommended",
		"engine": "polystrata",
		"backend": "cuda",
		"model_id": "polystrata-qwen38-iq3-s",
		"model_title": "Qwen3.8-Flash-Next (IQ3_S)",
		"family": "qwen",
		"size": "IQ3_S",
		"engine_core": "strata",
		"model_format": "strata_pack",
		"fit_level": "fits",
		"recommended_context": 131072,
		"estimated_download_bytes": 83600000000,
		"estimated_ram_bytes": 66571993088,
		"tier": "best",
		"disk_free_bytes": 1979120929996,
		"reason": "polystrata_hardware_fit",
		"alternatives": [
			{
				"engine": "vllm",
				"backend": "cuda",
				"model_id": "vllm-deepseek-r1-70b-fp8",
				"model_title": "DeepSeek-R1-Distill-70B (FP8)",
				"family": "deepseek",
				"model_format": "safetensors",
				"fit_level": "fits",
				"recommended_context": 65536,
				"estimated_download_bytes": 73551314944,
				"estimated_ram_bytes": 90194313216,
				"tier": "balanced"
			}
		]
	}
}`

const previewSnapshotLinuxROCm = `{
	"hardware": {
		"platform": "Linux",
		"os_version": "Ubuntu 24.04",
		"cpu_model": "AMD Ryzen 7 7800X3D",
		"logical_cpus": 16,
		"architecture": "amd64",
		"cpu_features": { "avx2": true, "avx512f": true },
		"memory_total_bytes": 68719476736,
		"memory_available_bytes": 52613349376,
		"disk_free_bytes": 312459264000,
		"ac_online": true,
		"gpu": {
			"status": "observed",
			"devices": [{
				"name": "AMD Radeon RX 7900 XTX",
				"vendor": "amd",
				"arch_family": "RDNA 3",
				"driver_version": "ROCm 6.3",
				"memory_total_bytes": 25769803776
			}]
		}
	},
	"starter_recommendation": {
		"definition": "starter-recommendation.v1",
		"status": "recommended",
		"engine": "polystrata",
		"backend": "rocm",
		"model_id": "polystrata-qwen36-ud-q4-k-m",
		"model_title": "Qwen3.6-35B-A3B (UD-Q4_K_M)",
		"family": "qwen36",
		"size": "UD-Q4_K_M",
		"engine_core": "strata-poly",
		"model_format": "gguf",
		"fit_level": "fits",
		"recommended_context": 131072,
		"estimated_download_bytes": 22663387424,
		"estimated_ram_bytes": 20401094656,
		"tier": "best",
		"disk_free_bytes": 312459264000,
		"reason": "polystrata_hardware_fit",
		"alternatives": [
			{
				"engine": "llama-cpp",
				"backend": "rocm",
				"model_id": "model-qwen3-14b-q4km",
				"model_title": "Qwen3-14B-Q4_K_M (GGUF)",
				"family": "qwen3",
				"model_format": "gguf",
				"fit_level": "fits",
				"recommended_context": 32768,
				"estimated_download_bytes": 9019431321,
				"estimated_ram_bytes": 11274289152,
				"tier": "fallback"
			}
		]
	}
}`

func seedPreviewNodeFleet(s *viewState) {
	seedPreviewNodes(s)
	now := s.currentTime()
	pairedROCm := time.Date(2026, 11, 20, 14, 30, 0, 0, time.UTC)
	seenROCm := now.Add(-2 * time.Minute)
	capturedROCm := "2026-11-29 01:55 UTC"
	rocmNode := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID: previewROCmNodeID, DisplayName: "DevBox-ROCm", Hostname: "rocm-workstation",
			OS: "linux", Arch: "amd64", Platform: "linux/amd64", CLIVersion: "0.0.19",
			HardwareSummary: "Ubuntu 24.04 · RX 7900 XTX 24GB", Transport: core.NodeTransportSSH,
			SSHCommandSafe: "ssh ubuntu@10.0.4.12", PairedAt: pairedROCm, LastSeenAt: &seenROCm,
			AutostartInstalled: previewValue(false),
		},
		Online:         true,
		LatencyMS:      previewValue(24),
		DeviceSnapshot: core.DeviceResponse{Snapshot: json.RawMessage(previewSnapshotLinuxROCm), CapturedAt: &capturedROCm},
	}
	setPreviewNodeAssets(&rocmNode, "/home/ubuntu/.inferyard/workspace/models", 312459264000, nil, nil,
		[]inferyard.ScannedEngine{{Path: "/home/ubuntu/.inferyard/workspace/engines/llama-cpp/llama-server"}})
	s.nodes.snapshots = append(s.nodes.snapshots, rocmNode)
	s.nodes.tunnels = []remote.TunnelInfo{{
		TunnelID: "tunnel-win", NodeID: previewWinNodeID, NodeName: "Win-RTX4090",
		ServiceID: "qwen-win", ModelName: "Qwen3-32B-Q4_K_M", LocalPort: 18001, LocalURL: "http://127.0.0.1:18001/v1", RemotePort: 48857,
	}}
	s.nodes.unifiedReports = []core.UnifiedReportSummary{
		{ReportSummary: previewReportSummary("preview-report"), ReportRef: "preview-report", NodeID: core.LocalNodeID, NodeName: "Mac M3 Max", SourceOnline: true},
		{ReportSummary: previewReportSummary("compare-report"), ReportRef: previewRemoteRef, NodeID: previewWinNodeID, NodeName: "Win-RTX4090", IsRemote: true, SourceOnline: true, VerifiedFromRaw: true},
		{ReportSummary: previewReportSummary("h100-report"), ReportRef: "remote://node-linux-h100/h100-report", NodeID: previewCloudNodeID, NodeName: "Lab-H100", IsRemote: true, SourceOnline: false, VerifiedFromRaw: true},
	}
	s.nodes.reportsLoaded = true
}

func previewNodeRemoteLibraryScene(s *viewState) {
	seedPreviewNodeFleet(s)
	s.nodes.activeID = previewWinNodeID
	s.selected = "library"
	s.libraryTab = libraryTabRecommended
	if os.Getenv("INFERYARD_DEBUG_REMOTE_TAB") == "models" {
		s.libraryTab = libraryTabModels
	}
	s.nodes.switcherOpen = os.Getenv("INFERYARD_DEBUG_SWITCHER_OPEN") == "1"
	if p, ok := s.preview.(*previewSession); ok {
		win := s.previewNodeSnapshot(previewWinNodeID)
		win.Downloads = []core.RemoteDownloadTask{{
			TaskID: "remote-dl-seed", Title: "Qwen3-14B-Q4_K_M.gguf", Kind: "model", Format: "gguf",
			Source: core.DownloadSourceModelScope, State: "downloading", StartedAt: p.timestamp(),
			DownloadedBytes: 3428843520, TotalBytes: 9019431321, BytesPerSecond: 68.4 * 1048576,
		}}
		p.scheduleRemoteDownloadTick(previewWinNodeID, "remote-dl-seed")
	}
}

func previewNodeConfigDrawerScene(s *viewState) {
	seedPreviewNodeFleet(s)
	s.nodes.activeID = previewWinNodeID
	s.selected = "library"
	s.openNodeConfig(previewCloudNodeID)
}

func setPreviewNodeAssets(node *core.NodeSnapshot, root string, free int64, extra []string, models []inferyard.ScannedModel, engines []inferyard.ScannedEngine) {
	node.Record.ModelsRoot, node.Record.ExtraModelsRoots = root, extra
	if cut := strings.LastIndexAny(root, `/\`); cut > 0 {
		node.Record.WorkspaceRoot = root[:cut]
	}
	if models == nil {
		models = []inferyard.ScannedModel{}
	}
	if engines == nil {
		engines = []inferyard.ScannedEngine{}
	}
	var total int64
	for _, model := range models {
		if model.SizeBytes != nil {
			total += *model.SizeBytes
		}
	}
	scan := inferyard.AssetScan{
		Definition: inferyard.AssetScanDefinition, Models: models, Engines: engines, TotalModelBytes: &total,
		Roots: []inferyard.ScannedRoot{{Path: root, Kind: "models", DiskUsageBytes: total, DiskFreeBytes: &free}},
	}
	for _, dir := range extra {
		scan.Roots = append(scan.Roots, inferyard.ScannedRoot{Path: dir, Kind: "models"})
	}
	updatePreviewAssetSnapshot(node, scan)
	node.AssetsSnapshot.CapturedAt = node.DeviceSnapshot.CapturedAt
}

func updatePreviewAssetSnapshot(node *core.NodeSnapshot, scan inferyard.AssetScan) {
	raw, err := json.Marshal(scan)
	if err != nil {
		panic(err)
	}
	parsed, err := inferyard.ParseAssetScan(raw)
	if err != nil {
		panic(err)
	}
	node.AssetsSnapshot.Snapshot = raw
	node.AssetsSnapshot.Parsed = &parsed
}

func (s *viewState) previewNodeSnapshot(nodeID string) *core.NodeSnapshot {
	for i := range s.nodes.snapshots {
		if s.nodes.snapshots[i].Record.NodeID == nodeID {
			return &s.nodes.snapshots[i]
		}
	}
	return nil
}

func previewRemoteAssetPath(node *core.NodeSnapshot, root, name string) string {
	sep := "/"
	if nodeUsesWindowsPaths(*node) {
		sep = `\`
	}
	return strings.TrimRight(root, `/\`) + sep + name
}
