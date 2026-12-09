//go:build ui_debug && !release

package pages

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
)

const (
	previewWinNodeID   = "node-win-4090"
	previewCloudNodeID = "node-linux-h100"
	previewROCmNodeID  = "node-linux-rocm"
	previewRemoteRef   = "remote://node-win-4090/report-win"
)

func seedPreviewNodes(s *viewState) {
	pairedBase := time.Date(2026, 11, 18, 9, 20, 0, 0, time.UTC)
	now := s.currentTime()
	winSeen, h100Seen := now.Add(-20*time.Second), now.Add(-2*time.Hour)
	macCap, winCap, h100Cap := "2026-11-29 01:58 UTC", "2026-11-29 01:58 UTC", "2026-11-28 23:50 UTC"

	local := core.NodeSnapshot{
		Record:         core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "Mac M3 Max", Hostname: "macbook-pro-m3max", OS: "darwin", Arch: "arm64", Platform: "darwin/arm64", CLIVersion: core.Version, HardwareSummary: "macOS · M3 Max 48GB", Transport: core.NodeTransportLocal},
		Online:         true,
		Services:       s.managedServices,
		DeviceSnapshot: core.DeviceResponse{Snapshot: previewSnapshotMac48, CapturedAt: &macCap},
	}
	win := core.NodeSnapshot{
		Record:         core.NodeRecord{NodeID: previewWinNodeID, DisplayName: "Win-RTX4090", Hostname: "DESKTOP-RTX4090", OS: "windows", Arch: "amd64", Platform: "windows/amd64", CLIVersion: core.Version, HardwareSummary: "Windows 11 · RTX 4090 24GB", Transport: core.NodeTransportMTLS, PairedAt: pairedBase, LastSeenAt: &winSeen, NetworkHint: "LAN", LastRemoteAddr: "192.168.1.42:48860", AutostartInstalled: previewValue(true)},
		Online:         true,
		LatencyMS:      previewValue(6),
		DeviceSnapshot: core.DeviceResponse{Snapshot: previewSnapshotWin4090, CapturedAt: &winCap},
		Services: []core.EngineState{{
			ServiceID: "qwen-win", State: "running", ModelName: "Qwen3-32B-Q4_K_M", EngineName: "PolyStrata (CUDA)",
			Port: 48857, Endpoint: "http://127.0.0.1:48857", ServedModel: "Qwen3-32B-Q4_K_M", RuntimeMemoryGB: previewValue(19.4),
		}},
	}
	linuxNode := core.NodeSnapshot{
		Record:         core.NodeRecord{NodeID: previewCloudNodeID, DisplayName: "Lab-H100", Hostname: "gpu-node-h100", OS: "linux", Arch: "amd64", Platform: "linux/amd64", CLIVersion: core.Version, HardwareSummary: "Ubuntu 24.04 · 2× H100 80GB", Transport: core.NodeTransportMTLS, PairedAt: pairedBase.Add(48 * time.Hour), LastSeenAt: &h100Seen, NetworkHint: "Tailscale", LastRemoteAddr: "100.84.1.18:48860", AutostartInstalled: previewValue(true)},
		Online:         false,
		DeviceSnapshot: core.DeviceResponse{Snapshot: previewSnapshotLinuxH100, CapturedAt: &h100Cap},
	}
	setPreviewNodeAssets(&local, "/Users/demo/.inferyard/workspace/models", 0, nil, nil, nil)
	setPreviewNodeAssets(&win, `D:\InferYard\workspace\models`, 442918502400, nil,
		[]inferyard.ScannedModel{{Name: "Qwen3-32B-Q4_K_M.gguf", Format: "gguf", Available: true, SizeBytes: previewValue(int64(19864223744)), ContextLength: previewValue(int64(131072)), Path: `D:\InferYard\workspace\models\Qwen3-32B-Q4_K_M.gguf`}},
		[]inferyard.ScannedEngine{
			{Path: `D:\InferYard\workspace\engines\polystrata\polystrata.exe`, Family: "polystrata", Version: "0.4.0", InstallMode: "binary", Managed: previewValue(true), Deletable: previewValue(true)},
			{Path: `D:\InferYard\workspace\engines\llama-cpp-b8500\llama-server.exe`, Family: "llama-cpp", Version: "b8500", Distribution: "b8500-cuda", InstallMode: "binary", Managed: previewValue(true), Deletable: previewValue(true)},
		})
	setPreviewNodeAssets(&linuxNode, "/data/inferyard/models", 1979120929996, []string{"/mnt/nvme0/llm-weights"},
		[]inferyard.ScannedModel{{Name: "Qwen3-32B-Q8_0.gguf", Format: "gguf", Available: true, SizeBytes: previewValue(int64(34896609280)), ContextLength: previewValue(int64(131072)), Path: "/data/inferyard/models/Qwen3-32B-Q8_0.gguf"}},
		[]inferyard.ScannedEngine{{Path: "/data/inferyard/engines/vllm/installation.json", Family: "vllm", Version: "0.8.5", InstallMode: "managed_venv", Managed: previewValue(true), Deletable: previewValue(true)}})

	s.nodes.snapshots = []core.NodeSnapshot{local, win, linuxNode}
	s.benchFlowOpen = false
	s.nodes.engineUpdates = map[string]core.EngineUpdatesStatus{
		previewWinNodeID: {
			State: core.EngineUpdateCheckReady, UpdatableCount: 1,
			Updates: map[string]core.EngineUpdateInfo{
				"llama-cpp · b8500-cuda": {
					Engine: "llama-cpp · b8500-cuda", Family: "llama-cpp", InstalledVersion: "b8500", LatestVersion: "b9000",
					ReleaseID: "b9000", ReleaseVersion: "b9000", Distribution: "b9000-cuda", Variant: "CUDA 12", Source: "github",
					DownloadURL: "https://github.com/ggml-org/llama.cpp/releases/download/b9000/llama-b9000-bin-win-cuda-12.4-x64.zip",
					Action:      core.EngineUpdateActionDownload, HasUpdate: true,
				},
			},
		},
	}
	s.nodes.activeID = previewWinNodeID
	s.nodes.setActiveNodeFn = func(string) *core.ApiError { return nil }
	s.nodes.openTunnelFn = func(_ context.Context, req remote.OpenTunnelRequest) (remote.TunnelInfo, *core.ApiError) {
		tunnel := remote.TunnelInfo{TunnelID: "tunnel-preview-new", NodeID: req.NodeID, NodeName: req.NodeName, ServiceID: req.ServiceID, ModelName: req.ModelName, LocalPort: 18003, LocalURL: "http://127.0.0.1:18003/v1", RemotePort: req.RemotePort, CreatedAt: s.currentTime()}
		s.nodes.tunnels = append(s.nodes.tunnels, tunnel)
		return tunnel, nil
	}
	s.nodes.closeTunnelFn = func(tunnelID string) *core.ApiError {
		s.nodes.tunnels = slices.DeleteFunc(s.nodes.tunnels, func(t remote.TunnelInfo) bool { return t.TunnelID == tunnelID })
		return nil
	}
	s.nodes.startPairingFn = func(context.Context, remote.PairingSessionOptions) (remote.PairingSession, *core.ApiError) {
		return *previewPairingSession(), nil
	}
	s.nodes.decidePairingFn = func(decision remote.PairingDecision) (core.NodeRecord, *core.ApiError) {
		rec := win.Record
		if name := strings.TrimSpace(decision.DisplayName); name != "" {
			rec.DisplayName = name
			if n := s.previewNodeSnapshot(rec.NodeID); n != nil {
				n.Record.DisplayName = name
			}
		}
		return rec, nil
	}
	s.nodes.compareReportsFn = func(left, right string) (*core.ReportComparison, *core.ApiError) {
		return previewNodeComparison(left, right), nil
	}
	s.nodes.cleanNodeFn = func(context.Context, string) (core.WorkspaceCleanupResult, *core.ApiError) {
		return core.WorkspaceCleanupResult{}, nil
	}
	s.nodes.cleanReportCacheFn = func(...string) (core.WorkspaceCleanupResult, *core.ApiError) {
		s.nodes.unifiedReports = slices.DeleteFunc(s.nodes.unifiedReports, func(r core.UnifiedReportSummary) bool { return r.IsRemote })
		return core.WorkspaceCleanupResult{}, nil
	}
}

func seedPreviewNodeFleet(s *viewState) {
	seedPreviewNodes(s)
	now := s.currentTime()
	seenROCm := now.Add(-2 * time.Minute)
	capturedROCm := "2026-11-29 01:55 UTC"
	rocmNode := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID: previewROCmNodeID, DisplayName: "DevBox-ROCm", Hostname: "rocm-workstation",
			OS: "linux", Arch: "amd64", Platform: "linux/amd64", CLIVersion: "0.0.19",
			HardwareSummary: "Ubuntu 24.04 · RX 7900 XTX 24GB", Transport: core.NodeTransportSSH,
			SSHCommandSafe: "ssh ubuntu@10.0.4.12", PairedAt: time.Date(2026, 11, 20, 14, 30, 0, 0, time.UTC),
			LastSeenAt: &seenROCm, AutostartInstalled: previewValue(false),
		},
		Online: true, LatencyMS: previewValue(24),
		DeviceSnapshot: core.DeviceResponse{Snapshot: previewSnapshotLinuxROCm, CapturedAt: &capturedROCm},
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

func previewPairingSession() *remote.PairingSession {
	now := time.Now()
	candidates := []remote.PairingCandidate{
		{Host: "192.168.1.25", Network: "LAN", UnixCommand: "curl -fsSL http://192.168.1.25:48860/839204 | sh", WindowsCommand: "irm http://192.168.1.25:48860/839204 | iex"},
		{Host: "100.84.1.2", Network: "Tailscale", UnixCommand: "curl -fsSL http://100.84.1.2:48860/839204 | sh", WindowsCommand: "irm http://100.84.1.2:48860/839204 | iex"},
	}
	return &remote.PairingSession{
		Code: "839204", FormattedCode: "839-204", CLICommand: "inferyardd node join 839-204",
		Candidates: candidates, UnixCommand: candidates[0].UnixCommand, WindowsCommand: candidates[0].WindowsCommand,
		CreatedAt: now, ExpiresAt: now.Add(5 * time.Minute),
	}
}

func previewPairingRequest() remote.PairingRequest {
	return remote.PairingRequest{
		RequestID: "pair-preview", Code: "839204", FormattedCode: "839-204", Hostname: "Win-RTX4090",
		OS: "windows", Arch: "amd64", Platform: "windows/amd64", HardwareSummary: "RTX 4090 24GB · 64GB RAM",
		SourceIP: "192.168.1.42", SourceHint: "LAN", Options: []remote.PairingOption{remote.PairingApprove, remote.PairingReject},
	}
}

func previewNodePairingScene(s *viewState) {
	seedPreviewNodes(s)
	s.nodes.activeID = core.LocalNodeID
	s.nodes.addOpen, s.nodes.pairMode, s.nodes.pairing = true, 0, previewPairingSession()
	s.nodes.pairingRequests = nil
}

func previewNodePairingInstallScene(s *viewState) {
	previewNodePairingScene(s)
	s.nodes.pairMode = 1
}

func previewNodePairingConfirmScene(s *viewState) {
	previewNodePairingScene(s)
	s.nodes.pairingRequests = []remote.PairingRequest{previewPairingRequest()}
}

func previewNodeRemoteServicesScene(s *viewState) {
	seedPreviewNodes(s)
	s.selected = "services"
	s.nodes.tunnels = []remote.TunnelInfo{
		{TunnelID: "tunnel-win", NodeID: previewWinNodeID, NodeName: "Win-RTX4090", ServiceID: "qwen-win", ModelName: "Qwen3-32B-Q4_K_M", LocalPort: 18001, LocalURL: "http://127.0.0.1:18001/v1", RemotePort: 48857},
		{TunnelID: "tunnel-cloud", NodeID: previewCloudNodeID, NodeName: "Lab-H100", ServiceID: "qwen-cloud", ModelName: "Qwen3-32B-Q4_K_M", LocalPort: 18002, LocalURL: "http://127.0.0.1:18002/v1", RemotePort: 48858},
	}
}

func previewNodeRemoteLibraryScene(s *viewState) {
	seedPreviewNodeFleet(s)
	s.nodes.activeID, s.selected = previewWinNodeID, "overview"
	if os.Getenv("INFERYARD_DEBUG_REMOTE_TAB") == "models" {
		s.selected = "models"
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
	s.nodes.activeID, s.selected = previewWinNodeID, "overview"
	s.openNodeConfig(previewCloudNodeID)
}

func previewNodeReportsScene(s *viewState) {
	seedPreviewNodes(s)
	s.selected = "reports"
	s.nodes.unifiedReports = []core.UnifiedReportSummary{
		{ReportSummary: previewReportSummary("preview-report"), ReportRef: "preview-report", NodeID: core.LocalNodeID, NodeName: "Mac M3 Max", SourceOnline: true},
		{ReportSummary: previewReportSummary("compare-report"), ReportRef: previewRemoteRef, NodeID: previewWinNodeID, NodeName: "Win-RTX4090", IsRemote: true, SourceOnline: true, VerifiedFromRaw: true, CanResume: true, CanRerun: true},
	}
	s.nodes.reportsLoaded, s.nodes.compareOpen = true, true
	s.nodes.compareLeftRef, s.nodes.compareRightRef = "preview-report", previewRemoteRef
	s.nodes.comparison = previewNodeComparison(s.nodes.compareLeftRef, s.nodes.compareRightRef)
}

func previewNodeComparison(left, right string) *core.ReportComparison {
	quality := core.ReportCompareMetrics{Passed: previewValue(int64(104)), Valid: previewValue(int64(120)), Rate: previewValue(104.0 / 120.0)}
	leftMetrics := &core.ReportCompareMetrics{LatencyP50Ms: previewValue(980.0), LatencyP95Ms: previewValue(1840.0), OutputTokensPerSecond: previewValue(31.2), PeakMemoryBytes: previewValue(20.1 * float64(1<<30))}
	rightMetrics := &core.ReportCompareMetrics{LatencyP50Ms: previewValue(420.0), LatencyP95Ms: previewValue(760.0), OutputTokensPerSecond: previewValue(68.4), PeakMemoryBytes: previewValue(19.4 * float64(1<<30))}
	req := &core.ReportRequest{CaseID: "zh-core-001", Quality: previewValue("pass"), LatencyMS: previewValue(118.0)}
	return &core.ReportComparison{
		LeftRef: left, RightRef: right, LeftQuality: quality, RightQuality: quality,
		Runs: []core.ReportCompareRun{{
			LeftRunID: "run-mac", RightRunID: "run-win", Model: "Qwen3-32B-Q4_K_M",
			LeftModel: "Qwen3-32B-Q4_K_M", RightModel: "Qwen3-32B-Q8_0",
			Left: leftMetrics, Right: rightMetrics, SpeedupRatio: previewValue(68.4 / 31.2),
		}},
		Cases: []core.ReportCompareCase{{CaseID: "zh-core-001", Left: req, Right: req}},
	}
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
	for _, m := range models {
		if m.SizeBytes != nil {
			total += *m.SizeBytes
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
	node.AssetsSnapshot.Snapshot, node.AssetsSnapshot.Parsed = raw, &parsed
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
