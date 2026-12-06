package pages

import (
	"context"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
)

type nodeViewState struct {
	switcherOpen                bool
	checking                    map[string]bool
	checkAllBusy                bool
	configOpen                  bool
	configNodeID                string
	configNameDraft             string
	configWorkspaceDraft        string
	configCleanConfirm          bool
	removeOpen                  bool
	removeTargetID              string
	removeCleanCache            bool
	addDirOpen                  bool
	addDirNodeID                string
	addDirDraft                 string
	hwExpanded                  bool
	remoteModelSource           string
	remoteCustomURL             string
	remoteModelDetails          string
	remoteEngineDetails         string
	remoteEngineUpgradeExplicit bool
	remoteEngineUpgradePath     string
	remoteEngineSelection       downloadsUIState
	remoteStarterSelected       map[string]int
	downloadRequests            map[string]map[string]core.NodeDownloadStartRequest
	engineUpdateTargets         map[string]map[string]string
	engineUpdates               map[string]core.EngineUpdatesStatus
	engineUpdatesChecking       map[string]bool
	checkEngineUpdatesFn        func(context.Context, string) (core.EngineUpdatesStatus, *core.ApiError)
	updateEngineFn              func(context.Context, string, string) (core.RemoteDownloadTask, *core.ApiError)
	renameNodeFn                func(string, string) (core.NodeRecord, *core.ApiError)
	probeNodeFn                 func(context.Context, string) (core.NodeProbeResult, *core.ApiError)
	probeAllNodesFn             func(context.Context) ([]core.NodeProbeResult, *core.ApiError)
	removeNodeFn                func(string, core.NodeRemoveOptions) *core.ApiError
	addModelRootFn              func(context.Context, string, string) (core.NodeModelRoots, *core.ApiError)
	removeModelRootFn           func(context.Context, string, string) (core.NodeModelRoots, *core.ApiError)
	setWorkspaceFn              func(context.Context, string, string) (core.NodeModelRoots, *core.ApiError)
	startDownloadFn             func(context.Context, string, core.NodeDownloadStartRequest) (core.RemoteDownloadTask, *core.ApiError)
	cancelDownloadFn            func(context.Context, string, string) (core.RemoteDownloadTask, *core.ApiError)
	deleteAssetFn               func(context.Context, string, string, string) *core.ApiError
	refreshNodeAssetsFn         func(context.Context, string) (core.AssetsState, *core.ApiError)
	scheduleNodeProbeFn         func(func())

	snapshots                 []core.NodeSnapshot
	activeID                  string
	tunnels                   []remote.TunnelInfo
	tunnelsOpen               bool
	addOpen                   bool
	pairMode                  int
	pairOS                    int
	pairCandidateIdx          int
	pairing                   *remote.PairingSession
	pairingRequests           []remote.PairingRequest
	pairingErr                *core.ApiError
	copiedCommand             string
	copiedUntil               time.Time
	approveRequestID          string
	approveDisplayName        string
	catalog                   []core.EngineFamilyCatalog
	catalogNodeID             string
	unifiedReports            []core.UnifiedReportSummary
	reportsLoaded             bool
	comparePickerOpen         bool
	compareOpen               bool
	compareLoading            bool
	compareLeftRef            string
	compareRightRef           string
	comparison                *core.ReportComparison
	compareErr                *core.ApiError
	cleanNodeConfirm          bool
	cleanCacheConfirm         bool
	logOpen                   bool
	logReqSeq                 uint64
	logTitle                  string
	logText                   string
	serviceFormOpen           bool
	serviceModel              string
	serviceEngine             string
	serviceContext            string
	servicePort               string
	benchmarkFormOpen         bool
	benchmarkConfigs          string
	reportSyncOpen            bool
	reportSyncNodeID          string
	reportSyncID              string
	recentServices            map[string][]core.ServicePreset
	setActiveNodeFn           func(string) *core.ApiError
	decidePairingFn           func(remote.PairingDecision) (core.NodeRecord, *core.ApiError)
	startPairingFn            func(context.Context, remote.PairingSessionOptions) (remote.PairingSession, *core.ApiError)
	startServiceFn            func(context.Context, string, core.NodeServiceStartRequest) (core.EngineState, *core.ApiError)
	upgradeNodeFn             func(context.Context, string) (core.NodeRecord, *core.ApiError)
	startTargetServiceFn      func(context.Context, string, core.StandaloneStartRequest) (core.EngineState, *core.ApiError)
	stopTargetServiceFn       func(context.Context, string, string) (core.EngineState, *core.ApiError)
	startCandidateBenchmarkFn func(context.Context, string, core.RemoteCandidateBenchmarkRequest) (core.RunTask, *core.ApiError)
	startContextSpeedFn       func(context.Context, string, core.StartContextSpeedRequest) (core.RunTask, *core.ApiError)
	cancelBenchmarkFn         func(context.Context, string, string) (core.RunTask, *core.ApiError)
	nodeRunDetailFn           func(string, string) (core.RunTaskDetail, *core.ApiError)
	readContextSpeedFn        func(context.Context, string, string) (inferyard.ContextSpeedResult, *core.ApiError)
	startBenchmarkFn          func(context.Context, string, core.NodeBenchmarkStartRequest) ([]core.RunTask, *core.ApiError)
	syncReportFn              func(context.Context, string, string) (core.UnifiedReportSummary, *core.ApiError)
	fetchRemoteServiceLogs    func(string, string) (string, *core.ApiError)
	openTunnelFn              func(context.Context, remote.OpenTunnelRequest) (remote.TunnelInfo, *core.ApiError)
	closeTunnelFn             func(string) *core.ApiError
	compareReportsFn          func(string, string) (*core.ReportComparison, *core.ApiError)
	resumeRemoteFn            func(context.Context, string, string) ([]core.RunTask, *core.ApiError)
	rerunRemoteFn             func(context.Context, string, string) ([]core.RunTask, *core.ApiError)
	cleanNodeFn               func(context.Context, string) (core.WorkspaceCleanupResult, *core.ApiError)
	cleanReportCacheFn        func(...string) (core.WorkspaceCleanupResult, *core.ApiError)
}

func remoteReportReferenceParts(reference string) (string, string, bool) {
	if !strings.HasPrefix(reference, "remote://") {
		return "", "", false
	}
	parts := strings.Split(strings.TrimPrefix(reference, "remote://"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func localReportSummaries(reports []core.UnifiedReportSummary) []core.ReportSummary {
	out := make([]core.ReportSummary, 0, len(reports))
	for _, report := range reports {
		if !report.IsRemote {
			out = append(out, report.ReportSummary)
		}
	}
	return out
}

func (s *viewState) reportSummaries() []core.UnifiedReportSummary {
	if s.nodes.reportsLoaded {
		return s.nodes.unifiedReports
	}
	out := make([]core.UnifiedReportSummary, 0, len(s.reports))
	for _, report := range s.reports {
		out = append(out, core.UnifiedReportSummary{
			ReportSummary: report, ReportRef: report.ReportId,
			NodeID: core.LocalNodeID, NodeName: core.LocalNodeID, SourceOnline: true,
		})
	}
	return out
}

func (s *viewState) activeNode() core.NodeSnapshot {
	if s.nodes.activeID != "" {
		if node, ok := s.findNode(s.nodes.activeID); ok {
			return node
		}
	}
	node, _ := s.findNode(core.LocalNodeID)
	return node
}

func (s *viewState) findNode(nodeID string) (core.NodeSnapshot, bool) {
	for _, node := range s.nodes.snapshots {
		if node.Record.NodeID == nodeID {
			return node, true
		}
	}
	if nodeID == core.LocalNodeID {
		return core.NodeSnapshot{
			Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: core.LocalNodeID, Transport: core.NodeTransportLocal},
			Online: true, DeviceSnapshot: s.device, Services: s.managedServices,
		}, true
	}
	return core.NodeSnapshot{}, false
}

func (s *viewState) remoteView() bool {
	return s.activeNode().Record.NodeID != core.LocalNodeID
}

func nodeTargetPlatform(node core.NodeSnapshot) string {
	if platform := strings.TrimSpace(node.Record.Platform); platform != "" {
		return platform
	}
	if node.Record.OS != "" && node.Record.Arch != "" {
		return node.Record.OS + "/" + node.Record.Arch
	}
	return ""
}

func (s *viewState) tunnelForService(nodeID, serviceID string) *remote.TunnelInfo {
	for i := range s.nodes.tunnels {
		tunnel := &s.nodes.tunnels[i]
		if tunnel.NodeID == nodeID && tunnel.ServiceID == serviceID {
			return tunnel
		}
	}
	return nil
}

func (s *viewState) hasCachedRemoteReports() bool {
	for _, report := range s.nodes.unifiedReports {
		if report.IsRemote {
			return true
		}
	}
	return false
}

func (s *viewState) resetReportCompare() {
	s.nodes.compareOpen, s.nodes.comparePickerOpen, s.nodes.compareLoading = false, false, false
	s.nodes.comparison, s.nodes.compareErr = nil, nil
	s.nodes.compareLeftRef, s.nodes.compareRightRef = "", ""
}

func (s *viewState) dropLocalUnifiedReports() {
	kept := s.nodes.unifiedReports[:0]
	for _, report := range s.nodes.unifiedReports {
		if report.IsRemote {
			kept = append(kept, report)
		}
	}
	s.nodes.unifiedReports = kept
}

func (s *viewState) syncCachedRemoteReportStates() {
	online := map[string]bool{}
	for _, node := range s.nodes.snapshots {
		online[node.Record.NodeID] = node.Online
	}
	for i := range s.nodes.unifiedReports {
		report := &s.nodes.unifiedReports[i]
		if !report.IsRemote {
			continue
		}
		report.SourceOnline = online[report.NodeID]
		if !report.SourceOnline {
			report.CanResume, report.CanRerun = false, false
		}
	}
}
