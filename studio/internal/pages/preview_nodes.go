//go:build ui_debug && !release

package pages

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
)

const (
	previewWinNodeID   = "node-win-4090"
	previewCloudNodeID = "node-linux-h100"
	previewRemoteRef   = "remote://node-win-4090/report-win"
)

func seedPreviewNodes(s *viewState) {
	pairedBase := time.Date(2026, 11, 18, 9, 20, 0, 0, time.UTC)
	now := s.currentTime()
	winSeen := now.Add(-20 * time.Second)
	h100Seen := now.Add(-2 * time.Hour)
	macCaptured := "2026-11-29 01:58 UTC"
	winCaptured := "2026-11-29 01:58 UTC"
	h100Captured := "2026-11-28 23:50 UTC"

	local := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID: core.LocalNodeID, DisplayName: "Mac M3 Max", Hostname: "macbook-pro-m3max",
			OS: "darwin", Arch: "arm64", Platform: "darwin/arm64", CLIVersion: core.Version,
			HardwareSummary: "macOS · M3 Max 48GB", Transport: core.NodeTransportLocal,
		},
		Online:   true,
		Services: s.managedServices,
		DeviceSnapshot: core.DeviceResponse{
			Snapshot:   json.RawMessage(previewSnapshotMac48),
			CapturedAt: &macCaptured,
		},
	}
	win := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID: previewWinNodeID, DisplayName: "Win-RTX4090", Hostname: "DESKTOP-RTX4090",
			OS: "windows", Arch: "amd64", Platform: "windows/amd64", CLIVersion: core.Version,
			HardwareSummary: "Windows 11 · RTX 4090 24GB", Transport: core.NodeTransportMTLS,
			PairedAt: pairedBase, LastSeenAt: &winSeen,
			NetworkHint: "LAN", LastRemoteAddr: "192.168.1.42:48860", AutostartInstalled: previewValue(true),
		},
		Online:    true,
		LatencyMS: previewValue(6),
		DeviceSnapshot: core.DeviceResponse{
			Snapshot:   json.RawMessage(previewSnapshotWin4090),
			CapturedAt: &winCaptured,
		},
		Services: []core.EngineState{{
			ServiceID: "qwen-win", State: "running", ModelName: "Qwen3-32B-Q4_K_M", EngineName: "PolyStrata (CUDA)",
			Port: 48857, Endpoint: "http://127.0.0.1:48857", ServedModel: "Qwen3-32B-Q4_K_M", RuntimeMemoryGB: previewValue(19.4),
		}},
	}
	linuxNode := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID: previewCloudNodeID, DisplayName: "Lab-H100", Hostname: "gpu-node-h100",
			OS: "linux", Arch: "amd64", Platform: "linux/amd64", CLIVersion: core.Version,
			HardwareSummary: "Ubuntu 24.04 · 2× H100 80GB", Transport: core.NodeTransportMTLS,
			PairedAt: pairedBase.Add(48 * time.Hour), LastSeenAt: &h100Seen,
			NetworkHint: "Tailscale", LastRemoteAddr: "100.84.1.18:48860", AutostartInstalled: previewValue(true),
		},
		Online: false,
		DeviceSnapshot: core.DeviceResponse{
			Snapshot:   json.RawMessage(previewSnapshotLinuxH100),
			CapturedAt: &h100Captured,
		},
	}
	setPreviewNodeAssets(&local, "/Users/demo/.inferyard/workspace/models", 0, nil, nil, nil)
	setPreviewNodeAssets(&win, `D:\InferYard\workspace\models`, 442918502400, nil, []inferyard.ScannedModel{
		{Name: "Qwen3-32B-Q4_K_M.gguf", Format: "gguf", Available: true, SizeBytes: previewValue(int64(19864223744)), ContextLength: previewValue(int64(131072)), Path: `D:\InferYard\workspace\models\Qwen3-32B-Q4_K_M.gguf`},
	}, []inferyard.ScannedEngine{
		{Path: `D:\InferYard\workspace\engines\polystrata\polystrata.exe`, Family: "polystrata", Version: "0.4.0", InstallMode: "binary", Managed: previewValue(true), Deletable: previewValue(true)},
		{Path: `D:\InferYard\workspace\engines\llama-cpp-b8500\llama-server.exe`, Family: "llama-cpp", Version: "b8500", Distribution: "b8500-cuda", InstallMode: "binary", Managed: previewValue(true), Deletable: previewValue(true)},
	})
	setPreviewNodeAssets(&linuxNode, "/data/inferyard/models", 1979120929996, []string{"/mnt/nvme0/llm-weights"}, []inferyard.ScannedModel{
		{Name: "Qwen3-32B-Q8_0.gguf", Format: "gguf", Available: true, SizeBytes: previewValue(int64(34896609280)), ContextLength: previewValue(int64(131072)), Path: "/data/inferyard/models/Qwen3-32B-Q8_0.gguf"},
	}, []inferyard.ScannedEngine{{Path: "/data/inferyard/engines/vllm/installation.json", Family: "vllm", Version: "0.8.5", InstallMode: "managed_venv", Managed: previewValue(true), Deletable: previewValue(true)}})
	s.nodes.snapshots = []core.NodeSnapshot{local, win, linuxNode}
	s.benchFlowOpen = false
	s.nodes.engineUpdates = map[string]core.EngineUpdatesStatus{
		previewWinNodeID: {
			State:          core.EngineUpdateCheckReady,
			UpdatableCount: 1,
			Updates: map[string]core.EngineUpdateInfo{
				"llama-cpp · b8500-cuda": {
					Engine:           "llama-cpp · b8500-cuda",
					Family:           "llama-cpp",
					InstalledVersion: "b8500",
					LatestVersion:    "b9000",
					ReleaseID:        "b9000",
					ReleaseVersion:   "b9000",
					DownloadURL:      "https://github.com/ggml-org/llama.cpp/releases/download/b9000/llama-b9000-bin-win-cuda-12.4-x64.zip",
					Distribution:     "b9000-cuda",
					Variant:          "CUDA 12",
					Source:           "github",
					Action:           core.EngineUpdateActionDownload,
					HasUpdate:        true,
				},
			},
		},
	}
	s.nodes.activeID = previewWinNodeID
	s.nodes.setActiveNodeFn = func(nodeID string) *core.ApiError { return nil }
	s.nodes.openTunnelFn = func(_ context.Context, req remote.OpenTunnelRequest) (remote.TunnelInfo, *core.ApiError) {
		tunnel := remote.TunnelInfo{TunnelID: "tunnel-preview-new", NodeID: req.NodeID, NodeName: req.NodeName, ServiceID: req.ServiceID, ModelName: req.ModelName, LocalPort: 18003, LocalURL: "http://127.0.0.1:18003/v1", RemotePort: req.RemotePort, CreatedAt: s.currentTime()}
		s.nodes.tunnels = append(s.nodes.tunnels, tunnel)
		return tunnel, nil
	}
	s.nodes.closeTunnelFn = func(tunnelID string) *core.ApiError {
		kept := s.nodes.tunnels[:0]
		for _, tunnel := range s.nodes.tunnels {
			if tunnel.TunnelID != tunnelID {
				kept = append(kept, tunnel)
			}
		}
		s.nodes.tunnels = kept
		return nil
	}
	s.nodes.startPairingFn = func(context.Context, remote.PairingSessionOptions) (remote.PairingSession, *core.ApiError) {
		return *previewPairingSession(), nil
	}
	s.nodes.decidePairingFn = func(decision remote.PairingDecision) (core.NodeRecord, *core.ApiError) {
		rec := win.Record
		if name := strings.TrimSpace(decision.DisplayName); name != "" {
			rec.DisplayName = name
			for i := range s.nodes.snapshots {
				if s.nodes.snapshots[i].Record.NodeID == rec.NodeID {
					s.nodes.snapshots[i].Record.DisplayName = name
				}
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
		kept := s.nodes.unifiedReports[:0]
		for _, report := range s.nodes.unifiedReports {
			if !report.IsRemote {
				kept = append(kept, report)
			}
		}
		s.nodes.unifiedReports = kept
		return core.WorkspaceCleanupResult{}, nil
	}
}

func previewPairingSession() *remote.PairingSession {
	now := time.Now()
	candidates := []remote.PairingCandidate{
		{
			Host:           "192.168.1.25",
			Network:        "LAN",
			UnixCommand:    "curl -fsSL http://192.168.1.25:48860/839204 | sh",
			WindowsCommand: "irm http://192.168.1.25:48860/839204 | iex",
		},
		{
			Host:           "100.84.1.2",
			Network:        "Tailscale",
			UnixCommand:    "curl -fsSL http://100.84.1.2:48860/839204 | sh",
			WindowsCommand: "irm http://100.84.1.2:48860/839204 | iex",
		},
	}
	return &remote.PairingSession{
		Code:           "839204",
		FormattedCode:  "839-204",
		CLICommand:     "inferyard join 839-204",
		Candidates:     candidates,
		UnixCommand:    candidates[0].UnixCommand,
		WindowsCommand: candidates[0].WindowsCommand,
		CreatedAt:      now,
		ExpiresAt:      now.Add(5 * time.Minute),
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

func previewNodeReportsScene(s *viewState) {
	seedPreviewNodes(s)
	s.selected = "reports"
	local := core.UnifiedReportSummary{ReportSummary: previewReportSummary("preview-report"), ReportRef: "preview-report", NodeID: core.LocalNodeID, NodeName: "Mac M3 Max", SourceOnline: true}
	remoteSummary := core.UnifiedReportSummary{ReportSummary: previewReportSummary("compare-report"), ReportRef: previewRemoteRef, NodeID: previewWinNodeID, NodeName: "Win-RTX4090", IsRemote: true, SourceOnline: true, VerifiedFromRaw: true, CanResume: true, CanRerun: true}
	s.nodes.unifiedReports = []core.UnifiedReportSummary{local, remoteSummary}
	s.nodes.reportsLoaded = true
	s.nodes.compareLeftRef, s.nodes.compareRightRef = "preview-report", previewRemoteRef
	s.nodes.comparison = previewNodeComparison(s.nodes.compareLeftRef, s.nodes.compareRightRef)
	s.nodes.compareOpen = true
}

func previewNodeComparison(left, right string) *core.ReportComparison {
	passed, valid := int64(104), int64(120)
	rate := 104.0 / 120.0
	leftLatencyP50, rightLatencyP50 := 980.0, 420.0
	leftLatencyP95, rightLatencyP95 := 1840.0, 760.0
	leftTTFTP50, leftTTFTP95 := 82.0, 160.0
	leftOutput, rightOutput := 31.2, 68.4
	leftMemory, rightMemory := 20.1*float64(1<<30), 19.4*float64(1<<30)
	leftTemp := 74.2
	ratio := rightOutput / leftOutput
	quality := core.ReportCompareMetrics{Passed: &passed, Valid: &valid, Rate: &rate}
	leftMetrics := &core.ReportCompareMetrics{
		LatencyP50Ms: &leftLatencyP50, LatencyP95Ms: &leftLatencyP95, TTFTP50MS: &leftTTFTP50, TTFTP95MS: &leftTTFTP95,
		OutputTokensPerSecond: &leftOutput, PeakMemoryBytes: &leftMemory, PeakWorkingSetBytes: &leftMemory, PeakTemperatureCelsius: &leftTemp,
	}
	rightMetrics := &core.ReportCompareMetrics{
		LatencyP50Ms: &rightLatencyP50, LatencyP95Ms: &rightLatencyP95,
		OutputTokensPerSecond: &rightOutput, PeakMemoryBytes: &rightMemory, PeakWorkingSetBytes: &rightMemory,
	}
	pass := "pass"
	latency := 118.0
	return &core.ReportComparison{
		LeftRef: left, RightRef: right, LeftQuality: quality, RightQuality: quality,
		Runs: []core.ReportCompareRun{{
			LeftRunID: "run-mac", RightRunID: "run-win", Model: "Qwen3-32B-Q4_K_M",
			LeftModel: "Qwen3-32B-Q4_K_M", RightModel: "Qwen3-32B-Q8_0", Left: leftMetrics, Right: rightMetrics, SpeedupRatio: &ratio,
		}},
		Cases: []core.ReportCompareCase{{CaseID: "zh-core-001", Left: &core.ReportRequest{CaseID: "zh-core-001", Quality: &pass, LatencyMS: &latency}, Right: &core.ReportRequest{CaseID: "zh-core-001", Quality: &pass, LatencyMS: &latency}}},
	}
}
