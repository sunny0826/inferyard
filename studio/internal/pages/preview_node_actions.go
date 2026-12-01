//go:build ui_debug && !release

package pages

import (
	"context"
	"slices"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
)

func (p *previewSession) seedNodeActions() {
	s := p.state
	if len(s.nodes.snapshots) == 0 {
		node := s.activeNode()
		node.Record.OS, node.Record.Arch, node.Record.Platform = "darwin", "arm64", "darwin/arm64"
		node.Record.CLIVersion = core.Version
		s.nodes.snapshots = []core.NodeSnapshot{node}
	}
	s.nodes.remoteModelSource = core.DownloadSourceModelScope
	s.nodes.renameNodeFn = p.renameNode
	s.nodes.probeNodeFn = p.probeNode
	s.nodes.probeAllNodesFn = p.probeAllNodes
	s.nodes.removeNodeFn = p.removeNode
	s.nodes.addModelRootFn = p.addModelRoot
	s.nodes.removeModelRootFn = p.removeModelRoot
	s.nodes.setWorkspaceFn = p.setWorkspace
	s.nodes.startDownloadFn = p.startNodeDownload
	s.nodes.cancelDownloadFn = p.cancelNodeDownload
	s.nodes.deleteAssetFn = p.deleteNodeAsset
	s.nodes.refreshNodeAssetsFn = p.refreshNodeAssets
	s.nodes.scheduleNodeProbeFn = func(run func()) { p.after("node-probe", 360*time.Millisecond, run) }
	if !s.remoteView() && len(s.nodes.snapshots) == 1 {
		return
	}
	s.nodes.fetchRemoteServiceLogs = func(nodeID, serviceID string) (string, *core.ApiError) {
		return "preview logs for " + serviceID + " on " + nodeID + "\nready for requests", nil
	}
	s.nodes.startServiceFn = func(_ context.Context, nodeID string, req core.NodeServiceStartRequest) (core.EngineState, *core.ApiError) {
		service := core.EngineState{
			ServiceID: "preview-started", State: "running", Origin: core.EngineOriginStandalone,
			ModelName: req.Model, EngineName: req.Engine, ServedModel: req.Model, ContextSize: req.ContextSize, Port: req.Port,
		}
		for i := range s.nodes.snapshots {
			if s.nodes.snapshots[i].Record.NodeID == nodeID {
				s.nodes.snapshots[i].Services = append(s.nodes.snapshots[i].Services, service)
			}
		}
		return service, nil
	}
	s.nodes.startTargetServiceFn = func(_ context.Context, nodeID string, req core.StandaloneStartRequest) (core.EngineState, *core.ApiError) {
		port := req.Port
		if port == 0 {
			port = 48859
		}
		service := core.EngineState{
			ServiceID: core.ServiceIDFor(req.Model, req.Engine), State: "running", Origin: core.EngineOriginStandalone,
			ModelName: req.Model, EngineName: req.Engine, ServedModel: req.Model,
			ContextSize: req.ContextSize, Port: port, RequestedPort: req.Port, LANAccess: req.LANAccess,
			Endpoint: "http://127.0.0.1:48859", GPULayers: cloneIntPtrUI(req.GPULayers), Threads: cloneIntPtrUI(req.Threads),
			ExtraArgs: append([]string(nil), req.ExtraArgs...),
		}
		for i := range s.nodes.snapshots {
			if s.nodes.snapshots[i].Record.NodeID == nodeID {
				s.nodes.snapshots[i].Services = append(s.nodes.snapshots[i].Services, service)
			}
		}
		return service, nil
	}
	s.nodes.stopTargetServiceFn = func(_ context.Context, nodeID, serviceID string) (core.EngineState, *core.ApiError) {
		for i := range s.nodes.snapshots {
			if s.nodes.snapshots[i].Record.NodeID != nodeID {
				continue
			}
			s.nodes.snapshots[i].Services = slices.DeleteFunc(s.nodes.snapshots[i].Services, func(svc core.EngineState) bool {
				return svc.ServiceID == serviceID || serviceKey(svc) == serviceID
			})
		}
		return core.EngineState{ServiceID: serviceID, State: "stopped"}, nil
	}
	s.nodes.startBenchmarkFn = func(_ context.Context, _ string, req core.NodeBenchmarkStartRequest) ([]core.RunTask, *core.ApiError) {
		return []core.RunTask{{TaskId: "preview-remote-benchmark", State: "running"}}, nil
	}
	s.nodes.checkEngineUpdatesFn = func(_ context.Context, nodeID string) (core.EngineUpdatesStatus, *core.ApiError) {
		if st, ok := s.nodes.engineUpdates[nodeID]; ok {
			return st, nil
		}
		return core.EngineUpdatesStatus{State: core.EngineUpdateCheckReady, Updates: map[string]core.EngineUpdateInfo{}}, nil
	}
	s.nodes.updateEngineFn = p.updateNodeEngine
	s.nodes.upgradeNodeFn = p.upgradeNode
	s.nodes.startCandidateBenchmarkFn = p.startNodeCandidateBenchmark
	s.nodes.startContextSpeedFn = p.startNodeContextSpeed
	s.nodes.readContextSpeedFn = p.readNodeContextSpeed
	s.nodes.syncReportFn = func(_ context.Context, nodeID, reportID string) (core.UnifiedReportSummary, *core.ApiError) {
		report := core.UnifiedReportSummary{
			ReportSummary: previewReportSummary(reportID), ReportRef: core.RemoteReportReference(nodeID, reportID),
			NodeID: nodeID, NodeName: s.remoteNodeDisplayName(nodeID), IsRemote: true, SourceOnline: true,
		}
		s.nodes.unifiedReports = append(s.nodes.unifiedReports, report)
		s.nodes.reportsLoaded = true
		return report, nil
	}
}

func (p *previewSession) upgradeNode(_ context.Context, nodeID string) (core.NodeRecord, *core.ApiError) {
	node := p.state.previewNodeSnapshot(nodeID)
	if node == nil {
		return core.NodeRecord{}, core.Err("not_found")
	}
	if p.takeFailure() {
		return core.NodeRecord{}, core.Err("node_upgrade_timeout")
	}
	node.Record.CLIVersion = core.Version
	return node.Record, nil
}

func (p *previewSession) renameNode(nodeID, name string) (core.NodeRecord, *core.ApiError) {
	node := p.state.previewNodeSnapshot(nodeID)
	if node == nil {
		return core.NodeRecord{}, core.Err("not_found")
	}
	if p.takeFailure() {
		return core.NodeRecord{}, core.Err("remote_rpc_failed")
	}
	node.Record.DisplayName = name
	return node.Record, nil
}

func (p *previewSession) applyNodeProbe(node *core.NodeSnapshot, fail bool) core.NodeProbeResult {
	now := p.now()
	node.LastChecked = &now
	node.LastProbeErr = nil
	if node.Record.NodeID == core.LocalNodeID {
		if fail {
			node.LastProbeErr = core.Err("remote_rpc_failed")
		} else {
			node.DeviceSnapshot = p.state.device
			node.DeviceSnapshot.CapturedAt = previewValue(now.UTC().Format("2006-01-02 15:04 UTC"))
			p.state.device = node.DeviceSnapshot
		}
	} else if fail {
		node.Online = false
		node.LatencyMS = nil
		node.LastProbeErr = core.Err("node_offline")
	} else {
		node.Online = true
		node.Record.LastSeenAt = &now
		node.DeviceSnapshot.CapturedAt = previewValue(now.UTC().Format("2006-01-02 15:04 UTC"))
		if node.LatencyMS == nil {
			node.LatencyMS = previewValue(18)
		}
	}
	return core.NodeProbeResult{
		NodeID: node.Record.NodeID, Online: node.Online, LatencyMS: node.LatencyMS, CheckedAt: now,
		LastSeenAt: node.Record.LastSeenAt, Error: node.LastProbeErr,
	}
}

func (p *previewSession) probeNode(_ context.Context, nodeID string) (core.NodeProbeResult, *core.ApiError) {
	if node := p.state.previewNodeSnapshot(nodeID); node != nil {
		return p.applyNodeProbe(node, p.takeFailure()), nil
	}
	return core.NodeProbeResult{}, core.Err("not_found")
}

func (p *previewSession) probeAllNodes(context.Context) ([]core.NodeProbeResult, *core.ApiError) {
	fail := p.takeFailure()
	results := make([]core.NodeProbeResult, 0, len(p.state.nodes.snapshots))
	for i := range p.state.nodes.snapshots {
		node := &p.state.nodes.snapshots[i]
		results = append(results, p.applyNodeProbe(node, fail && node.Record.NodeID != core.LocalNodeID))
	}
	return results, nil
}

func (p *previewSession) removeNode(nodeID string, opts core.NodeRemoveOptions) *core.ApiError {
	if p.takeFailure() {
		return core.Err("remote_rpc_failed")
	}
	s := p.state
	if nodeID == core.LocalNodeID || s.previewNodeSnapshot(nodeID) == nil {
		return core.Err("invalid_request")
	}
	s.nodes.snapshots = slices.DeleteFunc(s.nodes.snapshots, func(node core.NodeSnapshot) bool { return node.Record.NodeID == nodeID })
	s.nodes.tunnels = slices.DeleteFunc(s.nodes.tunnels, func(tunnel remote.TunnelInfo) bool { return tunnel.NodeID == nodeID })
	if opts.CleanCachedReports {
		s.nodes.unifiedReports = slices.DeleteFunc(s.nodes.unifiedReports, func(report core.UnifiedReportSummary) bool {
			return report.IsRemote && report.NodeID == nodeID
		})
	}
	s.syncCachedRemoteReportStates()
	return nil
}

func (p *previewSession) addModelRoot(_ context.Context, nodeID, dir string) (core.NodeModelRoots, *core.ApiError) {
	return p.changeModelRoot(nodeID, dir, false)
}

func (p *previewSession) removeModelRoot(_ context.Context, nodeID, dir string) (core.NodeModelRoots, *core.ApiError) {
	return p.changeModelRoot(nodeID, dir, true)
}

func (p *previewSession) changeModelRoot(nodeID, dir string, remove bool) (core.NodeModelRoots, *core.ApiError) {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return core.NodeModelRoots{}, err
	}
	scan := nodeAssetScan(*node)
	extra := node.Record.ExtraModelsRoots
	if remove {
		extra = slices.DeleteFunc(extra, func(value string) bool { return value == dir })
		scan.Roots = slices.DeleteFunc(scan.Roots, func(root inferyard.ScannedRoot) bool { return root.Path == dir })
	} else if !slices.Contains(extra, dir) && dir != node.Record.ModelsRoot {
		extra = append(extra, dir)
		scan.Roots = append(scan.Roots, inferyard.ScannedRoot{Path: dir, Kind: "models"})
	}
	node.Record.ExtraModelsRoots = extra
	updatePreviewAssetSnapshot(node, scan)
	return core.NodeModelRoots{PrimaryRoot: node.Record.ModelsRoot, ExtraRoots: extra}, nil
}

func (p *previewSession) setWorkspace(_ context.Context, nodeID, dir string) (core.NodeModelRoots, *core.ApiError) {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return core.NodeModelRoots{}, err
	}
	sep := "/"
	if nodeUsesWindowsPaths(*node) {
		sep = `\`
	}
	primary := strings.TrimRight(dir, `/\`) + sep + "models"
	if old := node.Record.ModelsRoot; old != "" && old != primary && !slices.Contains(node.Record.ExtraModelsRoots, old) {
		node.Record.ExtraModelsRoots = append(node.Record.ExtraModelsRoots, old)
	}
	node.Record.ModelsRoot, node.Record.WorkspaceRoot = primary, dir
	return core.NodeModelRoots{PrimaryRoot: primary, ExtraRoots: node.Record.ExtraModelsRoots, WorkspaceRoot: dir}, nil
}

func (p *previewSession) refreshNodeAssets(_ context.Context, nodeID string) (core.AssetsState, *core.ApiError) {
	node := p.state.previewNodeSnapshot(nodeID)
	if node == nil || !node.Online {
		return core.AssetsState{}, core.Err("node_offline")
	}
	node.AssetsSnapshot.CapturedAt = previewValue(p.now().UTC().Format("2006-01-02 15:04 UTC"))
	return node.AssetsSnapshot, nil
}

func (p *previewSession) previewOnlineNode(nodeID string) (*core.NodeSnapshot, *core.ApiError) {
	node := p.state.previewNodeSnapshot(nodeID)
	if node == nil || !node.Online {
		return nil, core.Err("node_offline")
	}
	if p.takeFailure() {
		return nil, core.Err("remote_rpc_failed")
	}
	return node, nil
}

func (p *previewSession) startNodeCandidateBenchmark(_ context.Context, nodeID string, req core.RemoteCandidateBenchmarkRequest) (core.RunTask, *core.ApiError) {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return core.RunTask{}, err
	}
	bundle := inferyard.DefaultBundleCore
	if len(req.Bundles) > 0 && req.Bundles[0] != "" {
		bundle = req.Bundles[0]
	}
	total, rss := int64(8), 16.5*float64(1<<30)
	task := core.RunTask{
		TaskId: p.nextID("preview-rem-run"), Kind: "run", State: "running",
		Bundle: &bundle, CreatedAt: p.timestamp(), StartedAt: previewValue(p.timestamp()),
	}
	node.Jobs = append([]core.RemoteNodeJob{{
		Task:      task,
		Progress:  &core.RunProgress{Done: 3, Total: &total},
		Resources: []core.ResourceSample{{Source: core.ResourceSource{Metric: "service_rss", Unit: "bytes"}, Seq: 1, ReadStartedNs: 10, ReadFinishedNs: 11, Value: &rss}},
	}}, node.Jobs...)
	return task, nil
}

func (p *previewSession) startNodeContextSpeed(_ context.Context, nodeID string, req core.StartContextSpeedRequest) (core.RunTask, *core.ApiError) {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return core.RunTask{}, err
	}
	taskID := p.nextID("preview-rem-speed")
	task := core.RunTask{
		TaskId: taskID, Kind: "context_speed", State: "running", CreatedAt: p.timestamp(), StartedAt: previewValue(p.timestamp()),
		ContextSpeed: &core.ContextSpeedTask{
			DisplayModel: req.Model, DisplayEngine: req.Engine,
			Model: req.Model, Engine: req.Engine, Context: req.Context, Stage: "measuring", Completed: 2,
		},
	}
	node.Jobs = append([]core.RemoteNodeJob{{Task: task}}, node.Jobs...)
	p.after("node-speed-"+taskID, time.Second, func() {
		n := p.state.previewNodeSnapshot(nodeID)
		if n == nil {
			return
		}
		for i := range n.Jobs {
			if n.Jobs[i].Task.TaskId == taskID && n.Jobs[i].Task.ContextSpeed != nil {
				n.Jobs[i].Task.State = "done"
				n.Jobs[i].Task.FinishedAt = previewValue(p.timestamp())
				n.Jobs[i].Task.ContextSpeed.Stage, n.Jobs[i].Task.ContextSpeed.Completed = "done", 5
				p.state.syncRemoteSpeedHistory()
			}
		}
	})
	return task, nil
}

func (p *previewSession) readNodeContextSpeed(_ context.Context, nodeID, taskID string) (inferyard.ContextSpeedResult, *core.ApiError) {
	if node := p.state.previewNodeSnapshot(nodeID); node != nil {
		for _, job := range node.Jobs {
			if job.Task.TaskId == taskID && job.Task.ContextSpeed != nil {
				cs := job.Task.ContextSpeed
				return previewSpeedResult(&speedTask{id: taskID, model: cs.DisplayModel, engine: cs.DisplayEngine, context: cs.Context}, cs.Completed, false), nil
			}
		}
	}
	return inferyard.ContextSpeedResult{}, core.Err("not_found")
}
