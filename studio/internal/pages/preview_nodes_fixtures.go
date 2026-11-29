//go:build ui_debug && !release

package pages

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

const previewROCmNodeID = "node-linux-rocm"

type previewNodeProbeMeta struct {
	LatencyMS   *int
	CheckedAt   time.Time
	LastError   *core.ApiError
	Autostart   *bool
	NetworkHint string
	SourceAddr  string
}

type previewRemoteDownloadTask struct {
	ID              string
	Title           string
	Kind            string // "model" | "engine"
	Format          string
	Source          string // "modelscope" | "huggingface" | "github"
	State           string // "downloading" | "failed"
	DownloadedBytes int64
	TotalBytes      int64
	RateBytesPerSec float64
}

type previewRemoteNodeAssets struct {
	RootPath        string
	ExtraRoots      []string
	DiskFreeBytes   int64
	VRAMBytes       int64
	RAMBytes        int64
	Models          []core.ModelAsset
	Engines         []core.EngineAsset
	Downloads       []previewRemoteDownloadTask
	StarterSelected int
}

type previewNodeUXState struct {
	switcherOpen     bool
	localCustomName  string
	checking         map[string]bool
	checkAllBusy     bool
	probeMeta        map[string]previewNodeProbeMeta
	configOpen       bool
	configNodeID     string
	configNameDraft  string
	removeOpen       bool
	removeTargetID   string
	removeCleanCache bool
	addDirOpen       bool
	addDirNodeID     string
	addDirDraft      string
	hwExpanded       bool
	remoteTab        int
	modelSource      string
	customURL        string
	nextTaskSeq      int
	assets           map[string]*previewRemoteNodeAssets
}

func newPreviewNodeUXState() *previewNodeUXState {
	return &previewNodeUXState{
		checking:    map[string]bool{},
		probeMeta:   map[string]previewNodeProbeMeta{},
		modelSource: core.DownloadSourceModelScope,
		assets:      map[string]*previewRemoteNodeAssets{},
	}
}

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

func (p *previewSession) initPreviewNodeUXDefault() {
	if p == nil || p.nodeUX == nil {
		return
	}
	autoTrue, autoFalse := true, false
	latWin, latROCm := 6, 24
	p.nodeUX.probeMeta[previewWinNodeID] = previewNodeProbeMeta{
		LatencyMS: &latWin, Autostart: &autoTrue, NetworkHint: "LAN", SourceAddr: "192.168.1.42:48860",
	}
	p.nodeUX.probeMeta[previewCloudNodeID] = previewNodeProbeMeta{
		Autostart: &autoTrue, NetworkHint: "Tailscale", SourceAddr: "100.84.1.18:48860",
	}
	p.nodeUX.probeMeta[previewROCmNodeID] = previewNodeProbeMeta{
		LatencyMS: &latROCm, Autostart: &autoFalse, SourceAddr: "ssh ubuntu@10.0.4.12",
	}
	p.nodeUX.assets[previewWinNodeID] = &previewRemoteNodeAssets{
		RootPath:      `D:\InferYard\workspace\models`,
		DiskFreeBytes: 442918502400,
		VRAMBytes:     24 << 30,
		RAMBytes:      64 << 30,
		Models: []core.ModelAsset{
			{Name: "Qwen3-32B-Q4_K_M.gguf", Format: "gguf", Available: true, SizeBytes: previewValue(int64(19864223744)), Path: `D:\InferYard\workspace\models\Qwen3-32B-Q4_K_M.gguf`, Deletable: true},
		},
		Engines: []core.EngineAsset{
			{Name: "PolyStrata (CUDA) · v0.2.21", Family: "polystrata", Path: `D:\InferYard\workspace\engines\polystrata`, Deletable: true},
			{Name: "llama.cpp (CUDA 12) · b12232", Family: "llama-cpp", Path: `D:\InferYard\workspace\engines\llama-cpp`, Deletable: true},
		},
	}
	p.nodeUX.assets[previewCloudNodeID] = &previewRemoteNodeAssets{
		RootPath:      "/data/inferyard/models",
		ExtraRoots:    []string{"/mnt/nvme0/llm-weights"},
		DiskFreeBytes: 1979120929996,
		VRAMBytes:     160 << 30,
		RAMBytes:      512 << 30,
		Models: []core.ModelAsset{
			{Name: "Qwen3-32B-Q8_0.gguf", Format: "gguf", Available: true, SizeBytes: previewValue(int64(34896609280)), Path: "/data/inferyard/models/Qwen3-32B-Q8_0.gguf", Deletable: true},
		},
		Engines: []core.EngineAsset{
			{Name: "vLLM (CUDA) · 0.31.0", Family: "vllm", Path: "/data/inferyard/engines/vllm", Deletable: true},
		},
	}
	p.nodeUX.assets[previewROCmNodeID] = &previewRemoteNodeAssets{
		RootPath:      "/home/ubuntu/.inferyard/workspace/models",
		DiskFreeBytes: 312459264000,
		VRAMBytes:     24 << 30,
		RAMBytes:      64 << 30,
		Models:        []core.ModelAsset{},
		Engines: []core.EngineAsset{
			{Name: "llama.cpp (ROCm) · b12232", Family: "llama-cpp", Path: "/home/ubuntu/.inferyard/workspace/engines/llama-cpp", Deletable: true},
		},
	}
}

func (p *previewSession) ensureRemoteAssets(node core.NodeSnapshot) *previewRemoteNodeAssets {
	if p.nodeUX.assets[node.Record.NodeID] != nil {
		return p.nodeUX.assets[node.Record.NodeID]
	}
	root := "/var/lib/inferyard/models"
	if strings.EqualFold(node.Record.OS, "windows") {
		root = `C:\InferYard\workspace\models`
	}
	created := &previewRemoteNodeAssets{RootPath: root, DiskFreeBytes: 200 << 30, VRAMBytes: 16 << 30, RAMBytes: 32 << 30}
	p.nodeUX.assets[node.Record.NodeID] = created
	return created
}

func seedPreviewNodeFleet(s *viewState) {
	seedPreviewNodes(s)
	now := time.Now()
	if p, ok := s.preview.(*previewSession); ok {
		now = p.now()
	}
	pairedROCm := time.Date(2026, 11, 20, 14, 30, 0, 0, time.UTC)
	seenROCm := now.Add(-2 * time.Minute)
	capturedROCm := "2026-11-29 01:55 UTC"
	rocmNode := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID: previewROCmNodeID, DisplayName: "DevBox-ROCm", Hostname: "rocm-workstation",
			OS: "linux", Arch: "amd64", Platform: "linux/amd64", CLIVersion: "0.0.19",
			HardwareSummary: "Ubuntu 24.04 · RX 7900 XTX 24GB", Transport: core.NodeTransportSSH,
			SSHCommandSafe: "ssh ubuntu@10.0.4.12", PairedAt: pairedROCm, LastSeenAt: &seenROCm,
		},
		Online:         true,
		DeviceSnapshot: core.DeviceResponse{Snapshot: json.RawMessage(previewSnapshotLinuxROCm), CapturedAt: &capturedROCm},
	}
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
	if p, ok := s.preview.(*previewSession); ok && p.nodeUX != nil {
		p.nodeUX.remoteTab = libraryTabRecommended
		if os.Getenv("INFERYARD_DEBUG_REMOTE_TAB") == "models" {
			p.nodeUX.remoteTab = libraryTabModels
		}
		if os.Getenv("INFERYARD_DEBUG_SWITCHER_OPEN") == "1" {
			p.nodeUX.switcherOpen = true
		}
		winAssets := p.ensureRemoteAssets(s.activeNode())
		winAssets.Downloads = []previewRemoteDownloadTask{{
			ID: "remote-dl-seed", Title: "Qwen3-14B-Q4_K_M.gguf", Kind: "model", Format: "gguf",
			Source: core.DownloadSourceModelScope, State: "downloading",
			DownloadedBytes: 3428843520, TotalBytes: 9019431321, RateBytesPerSec: 68.4 * 1048576,
		}}
		p.scheduleRemoteDownloadTick(previewWinNodeID, "remote-dl-seed")
	}
}

func previewNodeConfigDrawerScene(s *viewState) {
	seedPreviewNodeFleet(s)
	s.nodes.activeID = previewWinNodeID
	s.selected = "library"
	if p, ok := s.preview.(*previewSession); ok && p.nodeUX != nil {
		p.openPreviewNodeConfig(previewCloudNodeID)
	}
}

func (p *previewSession) scheduleRemoteDownloadTick(nodeID, taskID string) {
	if p == nil || p.nodeUX == nil {
		return
	}
	p.after("remote-dl-"+nodeID+"-"+taskID, 700*time.Millisecond, func() {
		assets := p.nodeUX.assets[nodeID]
		if assets == nil {
			return
		}
		for i := range assets.Downloads {
			dl := &assets.Downloads[i]
			if dl.ID != taskID || dl.State != "downloading" {
				continue
			}
			step := max(int64(512<<20), dl.TotalBytes/5)
			dl.DownloadedBytes += step
			if dl.DownloadedBytes < dl.TotalBytes {
				p.scheduleRemoteDownloadTick(nodeID, taskID)
				return
			}
			finished := *dl
			assets.Downloads = append(assets.Downloads[:i], assets.Downloads[i+1:]...)
			p.completeRemoteDownload(nodeID, finished)
			return
		}
	})
}

func (p *previewSession) completeRemoteDownload(nodeID string, task previewRemoteDownloadTask) {
	assets := p.nodeUX.assets[nodeID]
	if assets == nil {
		return
	}
	sep := "/"
	if strings.Contains(assets.RootPath, `\`) {
		sep = `\`
	}
	if task.Kind == "engine" {
		assets.Engines = append(assets.Engines, core.EngineAsset{
			Name: task.Title, Family: task.Format, Path: assets.RootPath + sep + task.Title, Deletable: true,
		})
	} else {
		size := task.TotalBytes
		assets.Models = append(assets.Models, core.ModelAsset{
			Name: task.Title, Format: task.Format, Available: true, SizeBytes: &size,
			Path: assets.RootPath + sep + task.Title, Deletable: true,
		})
		if assets.DiskFreeBytes > size {
			assets.DiskFreeBytes -= size
		}
	}
	if node, ok := p.findPreviewNode(nodeID); ok {
		p.state.enqueueStatusToast(l10n.TRf("preview.nodes.lib.toast.dl_done", "node", nodeDisplayName(node), "name", task.Title))
	}
}
