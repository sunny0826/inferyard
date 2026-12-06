//go:build ui_debug && !release

package pages

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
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
	s.nodes.renameNodeFn, s.nodes.probeNodeFn, s.nodes.probeAllNodesFn = p.renameNode, p.probeNode, p.probeAllNodes
	s.nodes.removeNodeFn, s.nodes.setWorkspaceFn = p.removeNode, p.setWorkspace
	s.nodes.addModelRootFn = func(_ context.Context, nodeID, dir string) (core.NodeModelRoots, *core.ApiError) {
		return p.changeModelRoot(nodeID, dir, false)
	}
	s.nodes.removeModelRootFn = func(_ context.Context, nodeID, dir string) (core.NodeModelRoots, *core.ApiError) {
		return p.changeModelRoot(nodeID, dir, true)
	}
	s.nodes.startDownloadFn, s.nodes.cancelDownloadFn = p.startNodeDownload, p.cancelNodeDownload
	s.nodes.deleteAssetFn, s.nodes.refreshNodeAssetsFn = p.deleteNodeAsset, p.refreshNodeAssets
	s.nodes.scheduleNodeProbeFn = func(run func()) { p.after("node-probe", 360*time.Millisecond, run) }
	if !s.remoteView() && len(s.nodes.snapshots) == 1 {
		return
	}
	s.nodes.fetchRemoteServiceLogs = func(nodeID, serviceID string) (string, *core.ApiError) {
		return "preview logs for " + serviceID + " on " + nodeID + "\nready for requests", nil
	}
	s.nodes.startServiceFn = func(_ context.Context, nodeID string, req core.NodeServiceStartRequest) (core.EngineState, *core.ApiError) {
		svc := core.EngineState{
			ServiceID: "preview-started", State: "running", Origin: core.EngineOriginStandalone,
			ModelName: req.Model, EngineName: req.Engine, ServedModel: req.Model, ContextSize: req.ContextSize, Port: req.Port,
		}
		if n := s.previewNodeSnapshot(nodeID); n != nil {
			n.Services = append(n.Services, svc)
		}
		return svc, nil
	}
	s.nodes.startTargetServiceFn = func(_ context.Context, nodeID string, req core.StandaloneStartRequest) (core.EngineState, *core.ApiError) {
		port := req.Port
		if port == 0 {
			port = 48859
		}
		svc := core.EngineState{
			ServiceID: core.ServiceIDFor(req.Model, req.Engine), State: "running", Origin: core.EngineOriginStandalone,
			ModelName: req.Model, EngineName: req.Engine, ServedModel: req.Model, ContextSize: req.ContextSize,
			Port: port, RequestedPort: req.Port, LANAccess: req.LANAccess, Endpoint: "http://127.0.0.1:48859",
			GPULayers: cloneIntPtrUI(req.GPULayers), Threads: cloneIntPtrUI(req.Threads), ExtraArgs: slices.Clone(req.ExtraArgs),
		}
		if n := s.previewNodeSnapshot(nodeID); n != nil {
			n.Services = append(n.Services, svc)
		}
		return svc, nil
	}
	s.nodes.stopTargetServiceFn = func(_ context.Context, nodeID, serviceID string) (core.EngineState, *core.ApiError) {
		if n := s.previewNodeSnapshot(nodeID); n != nil {
			n.Services = slices.DeleteFunc(n.Services, func(svc core.EngineState) bool {
				return svc.ServiceID == serviceID || serviceKey(svc) == serviceID
			})
		}
		return core.EngineState{ServiceID: serviceID, State: "stopped"}, nil
	}
	s.nodes.startBenchmarkFn = func(context.Context, string, core.NodeBenchmarkStartRequest) ([]core.RunTask, *core.ApiError) {
		return []core.RunTask{{TaskId: "preview-remote-benchmark", State: "running"}}, nil
	}
	s.nodes.checkEngineUpdatesFn = func(_ context.Context, nodeID string) (core.EngineUpdatesStatus, *core.ApiError) {
		if st, ok := s.nodes.engineUpdates[nodeID]; ok {
			return st, nil
		}
		return core.EngineUpdatesStatus{State: core.EngineUpdateCheckReady, Updates: map[string]core.EngineUpdateInfo{}}, nil
	}
	s.nodes.updateEngineFn, s.nodes.upgradeNodeFn = p.updateNodeEngine, p.upgradeNode
	s.nodes.startCandidateBenchmarkFn, s.nodes.startContextSpeedFn, s.nodes.readContextSpeedFn = p.startNodeCandidateBenchmark, p.startNodeContextSpeed, p.readNodeContextSpeed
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
	node.LastChecked, node.LastProbeErr = &now, nil
	captured := now.UTC().Format("2006-01-02 15:04 UTC")
	switch {
	case node.Record.NodeID == core.LocalNodeID && fail:
		node.LastProbeErr = core.Err("remote_rpc_failed")
	case node.Record.NodeID == core.LocalNodeID:
		node.DeviceSnapshot = p.state.device
		node.DeviceSnapshot.CapturedAt = previewValue(captured)
		p.state.device = node.DeviceSnapshot
	case fail:
		node.Online, node.LatencyMS, node.LastProbeErr = false, nil, core.Err("node_offline")
	default:
		node.Online, node.Record.LastSeenAt, node.DeviceSnapshot.CapturedAt = true, &now, previewValue(captured)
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
	s.nodes.snapshots = slices.DeleteFunc(s.nodes.snapshots, func(n core.NodeSnapshot) bool { return n.Record.NodeID == nodeID })
	s.nodes.tunnels = slices.DeleteFunc(s.nodes.tunnels, func(t remote.TunnelInfo) bool { return t.NodeID == nodeID })
	if opts.CleanCachedReports {
		s.nodes.unifiedReports = slices.DeleteFunc(s.nodes.unifiedReports, func(r core.UnifiedReportSummary) bool { return r.IsRemote && r.NodeID == nodeID })
	}
	s.syncCachedRemoteReportStates()
	return nil
}

func (p *previewSession) changeModelRoot(nodeID, dir string, remove bool) (core.NodeModelRoots, *core.ApiError) {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return core.NodeModelRoots{}, err
	}
	scan, extra := nodeAssetScan(*node), node.Record.ExtraModelsRoots
	if remove {
		extra = slices.DeleteFunc(extra, func(v string) bool { return v == dir })
		scan.Roots = slices.DeleteFunc(scan.Roots, func(r inferyard.ScannedRoot) bool { return r.Path == dir })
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
	primary := previewRemoteAssetPath(node, dir, "models")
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
	task := core.RunTask{TaskId: p.nextID("preview-rem-run"), Kind: "run", State: "running", Bundle: &bundle, CreatedAt: p.timestamp(), StartedAt: previewValue(p.timestamp())}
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
		ContextSpeed: &core.ContextSpeedTask{DisplayModel: req.Model, DisplayEngine: req.Engine, Model: req.Model, Engine: req.Engine, Context: req.Context, Stage: "measuring", Completed: 2},
	}
	node.Jobs = append([]core.RemoteNodeJob{{Task: task}}, node.Jobs...)
	p.after("node-speed-"+taskID, time.Second, func() {
		n := p.state.previewNodeSnapshot(nodeID)
		if n == nil {
			return
		}
		for i := range n.Jobs {
			if n.Jobs[i].Task.TaskId == taskID && n.Jobs[i].Task.ContextSpeed != nil {
				n.Jobs[i].Task.State, n.Jobs[i].Task.FinishedAt = "done", previewValue(p.timestamp())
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

func (p *previewSession) startNodeDownload(_ context.Context, nodeID string, req core.NodeDownloadStartRequest) (core.RemoteDownloadTask, *core.ApiError) {
	node := p.state.previewNodeSnapshot(nodeID)
	if node == nil || !node.Online {
		return core.RemoteDownloadTask{}, core.Err("node_offline")
	}
	task := core.RemoteDownloadTask{
		TaskID: p.nextID("remote-dl"), Title: req.Title, Kind: req.Kind, Format: req.Format, Source: req.Source, SourceURL: req.SourceURL,
		State: "downloading", TotalBytes: max(req.TotalBytes, int64(128<<20)), BytesPerSecond: 72.5 * 1048576, StartedAt: p.timestamp(),
	}
	if p.takeFailure() {
		task.State, task.Error, task.FinishedAt = "failed", core.Err("remote_rpc_failed"), previewValue(p.timestamp())
	} else {
		p.scheduleRemoteDownloadTick(nodeID, task.TaskID)
	}
	node.Downloads = append(node.Downloads, task)
	return task, nil
}

func (p *previewSession) cancelNodeDownload(_ context.Context, nodeID, taskID string) (core.RemoteDownloadTask, *core.ApiError) {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return core.RemoteDownloadTask{}, err
	}
	for i := range node.Downloads {
		if task := &node.Downloads[i]; task.TaskID == taskID {
			task.State, task.BytesPerSecond, task.FinishedAt = "cancelled", 0, previewValue(p.timestamp())
			p.cancelEvents("node-download-" + taskID)
			return *task, nil
		}
	}
	return core.RemoteDownloadTask{}, core.Err("not_found")
}

func (p *previewSession) scheduleRemoteDownloadTick(nodeID, taskID string) {
	p.after("node-download-"+taskID, 700*time.Millisecond, func() {
		node := p.state.previewNodeSnapshot(nodeID)
		if node == nil {
			return
		}
		for i := range node.Downloads {
			task := &node.Downloads[i]
			if task.TaskID != taskID || task.State != "downloading" {
				continue
			}
			task.DownloadedBytes = min(task.TotalBytes, task.DownloadedBytes+max(int64(512<<20), task.TotalBytes/5))
			if task.DownloadedBytes < task.TotalBytes {
				p.scheduleRemoteDownloadTick(nodeID, taskID)
			} else {
				p.completeNodeDownload(node, task)
			}
			return
		}
	})
}

func (p *previewSession) completeNodeDownload(node *core.NodeSnapshot, task *core.RemoteDownloadTask) {
	task.State, task.BytesPerSecond, task.FinishedAt = "done", 0, previewValue(p.timestamp())
	scan := nodeAssetScan(*node)
	if task.Kind == "engine" {
		root := path.Dir(strings.ReplaceAll(node.Record.ModelsRoot, `\`, "/"))
		if nodeUsesWindowsPaths(*node) {
			root = strings.ReplaceAll(root, "/", `\`)
		}
		req := p.state.nodes.downloadRequests[node.Record.NodeID][task.TaskID]
		dirName := req.OutName
		if dirName == "" {
			dirName = req.BuildID
		}
		if dirName == "" {
			dirName = sanitizeRemoteOutName(task.Title)
		}
		exeName := "llama-server"
		if nodeUsesWindowsPaths(*node) {
			exeName = "llama-server.exe"
		}
		task.OutPath = previewRemoteAssetPath(node, previewRemoteAssetPath(node, previewRemoteAssetPath(node, root, "engines"), dirName), exeName)
		if req.Upgrade && req.ReplacePath != "" {
			scan.Engines = slices.DeleteFunc(scan.Engines, func(e inferyard.ScannedEngine) bool { return e.Path == req.ReplacePath })
		}
		scan.Engines = append(scan.Engines, inferyard.ScannedEngine{Path: task.OutPath, Family: req.Family, Version: req.ReleaseID, Distribution: req.BuildID, InstallMode: "binary", Managed: previewValue(true), Deletable: previewValue(true)})
		if st, ok := p.state.nodes.engineUpdates[node.Record.NodeID]; ok {
			for k, u := range st.Updates {
				if strings.EqualFold(u.Family, req.Family) && u.LatestVersion == req.ReleaseID {
					delete(st.Updates, k)
					st.UpdatableCount = max(0, st.UpdatableCount-1)
				}
			}
			p.state.nodes.engineUpdates[node.Record.NodeID] = st
		}
	} else {
		format, name := "directory", task.Title
		if task.Format == "gguf" {
			format = "gguf"
			if src := remoteModelURLTitle(task.SourceURL); strings.HasSuffix(strings.ToLower(src), ".gguf") {
				name = src
			} else if !strings.HasSuffix(strings.ToLower(name), ".gguf") {
				name += ".gguf"
			}
		}
		task.OutPath = previewRemoteAssetPath(node, node.Record.ModelsRoot, name)
		scan.Models = append(scan.Models, inferyard.ScannedModel{Name: name, Path: task.OutPath, Format: format, Available: true, SizeBytes: previewValue(task.TotalBytes)})
		updatePreviewNodeStorage(&scan, node.Record.ModelsRoot, task.TotalBytes)
	}
	updatePreviewAssetSnapshot(node, scan)
	p.state.enqueueStatusToast(l10n.TRf("nodes.lib.toast.dl_done", "node", nodeDisplayName(*node), "name", task.Title))
}

func updatePreviewNodeStorage(scan *inferyard.AssetScan, rootPath string, delta int64) {
	if scan.TotalModelBytes != nil {
		scan.TotalModelBytes = previewValue(max(0, *scan.TotalModelBytes+delta))
	}
	for i := range scan.Roots {
		if root := &scan.Roots[i]; root.Kind == "models" && root.Path == rootPath {
			root.DiskUsageBytes = max(0, root.DiskUsageBytes+delta)
			if root.DiskFreeBytes != nil {
				root.DiskFreeBytes = previewValue(max(0, *root.DiskFreeBytes-delta))
			}
		}
	}
}

func (p *previewSession) deleteNodeAsset(_ context.Context, nodeID, target, kind string) *core.ApiError {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return err
	}
	scan := nodeAssetScan(*node)
	if kind == "engine" {
		scan.Engines = slices.DeleteFunc(scan.Engines, func(e inferyard.ScannedEngine) bool { return e.Path == target })
	} else {
		scan.Models = slices.DeleteFunc(scan.Models, func(m inferyard.ScannedModel) bool {
			if m.Path != target {
				return false
			}
			if m.SizeBytes != nil {
				updatePreviewNodeStorage(&scan, node.Record.ModelsRoot, -*m.SizeBytes)
			}
			return true
		})
	}
	updatePreviewAssetSnapshot(node, scan)
	return nil
}

func (p *previewSession) updateNodeEngine(ctx context.Context, nodeID, engName string) (core.RemoteDownloadTask, *core.ApiError) {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return core.RemoteDownloadTask{}, err
	}
	upd, ok := p.state.nodes.engineUpdates[nodeID].Updates[engName]
	if !ok || !upd.HasUpdate {
		return core.RemoteDownloadTask{}, core.Err("not_found")
	}
	var replacePath string
	for _, eng := range core.ProjectNodeRegistry(*node).Engines {
		if eng.Name == engName {
			replacePath = eng.Path
			break
		}
	}
	req := core.NodeDownloadStartRequest{
		Kind: "engine", Title: upd.Family + " " + upd.LatestVersion, Source: upd.Source, SourceURL: upd.DownloadURL,
		Family: upd.Family, ReleaseID: upd.LatestVersion, BuildID: upd.Distribution,
		OutName: upd.Family + "-" + upd.Distribution, TotalBytes: 128 << 20, Upgrade: true, ReplacePath: replacePath,
	}
	task, err := p.startNodeDownload(ctx, nodeID, req)
	if err == nil {
		if p.state.nodes.downloadRequests == nil {
			p.state.nodes.downloadRequests = map[string]map[string]core.NodeDownloadStartRequest{}
		}
		if p.state.nodes.downloadRequests[nodeID] == nil {
			p.state.nodes.downloadRequests[nodeID] = map[string]core.NodeDownloadStartRequest{}
		}
		p.state.nodes.downloadRequests[nodeID][task.TaskID] = req
	}
	return task, err
}
