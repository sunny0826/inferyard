package pages

import (
	"net/url"
	"path"
	"strconv"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func parseRemoteServiceRequest(model, engine, contextRaw, portRaw string) (core.NodeServiceStartRequest, bool) {
	req := core.NodeServiceStartRequest{Model: strings.TrimSpace(model), Engine: strings.TrimSpace(engine)}
	contextSize, err := strconv.ParseInt(strings.TrimSpace(contextRaw), 10, 64)
	if req.Model == "" || req.Engine == "" || err != nil || contextSize <= 0 {
		return core.NodeServiceStartRequest{}, false
	}
	req.ContextSize = contextSize
	if strings.TrimSpace(portRaw) != "" {
		port, err := strconv.Atoi(strings.TrimSpace(portRaw))
		if err != nil || port < 0 || port > 65535 {
			return core.NodeServiceStartRequest{}, false
		}
		req.Port = port
	}
	return req, true
}

func splitRemoteConfigPaths(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' })
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if path := strings.TrimSpace(part); path != "" {
			out = append(out, path)
		}
	}
	return out
}

func (s *viewState) performRemoteAction(action string, fn func() (string, *core.ApiError)) {
	if s.preview != nil {
		message, err := fn()
		s.finishWork(message, err)
		return
	}
	s.workAs(action, fn)
}

func (s *viewState) startRemoteService(node core.NodeSnapshot) {
	req, ok := parseRemoteServiceRequest(s.nodes.serviceModel, s.nodes.serviceEngine, s.nodes.serviceContext, s.nodes.servicePort)
	if !ok || !node.Online || s.busy {
		return
	}
	s.performRemoteAction("start-remote-service", func() (string, *core.ApiError) {
		start := s.nodes.startServiceFn
		if start == nil && s.service != nil {
			start = s.service.StartNodeService
		}
		if start == nil {
			return "", core.Err("not_found")
		}
		if _, err := start(s.nodeContext(), node.Record.NodeID, req); err != nil {
			return "", err
		}
		s.updateView(func() {
			s.nodes.serviceFormOpen = false
			s.syncNodeState()
		})
		return l10n.TR("nodes.remote.service_started"), nil
	})
}

func (s *viewState) startRemoteBenchmark(node core.NodeSnapshot) {
	paths := splitRemoteConfigPaths(s.nodes.benchmarkConfigs)
	if len(paths) == 0 || !node.Online || s.busy {
		return
	}
	req := core.NodeBenchmarkStartRequest{ConfigPaths: paths}
	s.performRemoteAction("start-remote-benchmark", func() (string, *core.ApiError) {
		start := s.nodes.startBenchmarkFn
		if start == nil && s.service != nil {
			start = s.service.StartNodeBenchmark
		}
		if start == nil {
			return "", core.Err("not_found")
		}
		if _, err := start(s.nodeContext(), node.Record.NodeID, req); err != nil {
			return "", err
		}
		s.updateView(func() {
			s.nodes.benchmarkFormOpen = false
			s.nodes.benchmarkConfigs = ""
			s.syncNodeState()
		})
		return l10n.TR("nodes.remote.benchmark_started"), nil
	})
}

func (s *viewState) installRemoteEngine(node core.NodeSnapshot, family core.EngineFamilyCatalog, release core.EngineRelease, build core.EnginePlatformBuild) {
	platform := nodeTargetPlatform(node)
	if !node.Online || s.busy || (!build.CanManagedVenvInstallOn(platform) && !build.CanDirectDownloadOn(platform)) {
		return
	}
	req := core.ManagedEngineInstallRequest{
		Family: family.ID, ReleaseID: release.ID, BuildID: build.ID, TargetPlatform: platform,
	}
	s.performRemoteAction("install-remote-engine", func() (string, *core.ApiError) {
		install := s.nodes.installEngineFn
		if install == nil && s.service != nil {
			install = s.service.InstallNodeManagedEngine
		}
		if install == nil {
			return "", core.Err("not_found")
		}
		if _, err := install(s.nodeContext(), node.Record.NodeID, req); err != nil {
			return "", err
		}
		s.updateView(s.syncNodeState)
		return l10n.TR("nodes.remote.engine_install_started"), nil
	})
}

func (s *viewState) syncRemoteReport() {
	nodeID, reportID := s.nodes.reportSyncNodeID, strings.TrimSpace(s.nodes.reportSyncID)
	if nodeID == "" || reportID == "" || s.busy {
		return
	}
	online := false
	for _, node := range s.onlineRemoteNodes() {
		online = online || node.Record.NodeID == nodeID
	}
	if !online {
		return
	}
	s.performRemoteAction("sync-remote-report", func() (string, *core.ApiError) {
		sync := s.nodes.syncReportFn
		if sync == nil && s.service != nil {
			sync = s.service.SyncNodeReport
		}
		if sync == nil {
			return "", core.Err("not_found")
		}
		if _, err := sync(s.nodeContext(), nodeID, reportID); err != nil {
			return "", err
		}
		s.updateView(func() {
			s.nodes.reportSyncOpen = false
			s.nodes.reportSyncID = ""
			s.refreshUnifiedReports()
		})
		return l10n.TR("nodes.reports.synced"), nil
	})
}

func (s *viewState) changeNodeModelRoot(node core.NodeSnapshot, dir string, remove bool) {
	dir = strings.TrimSpace(dir)
	if !node.Online || s.busy || !nodeModelDirAbsolute(node, dir) {
		return
	}
	change := s.nodes.addModelRootFn
	toast := "nodes.lib.toast.dir_added"
	if remove {
		change = s.nodes.removeModelRootFn
		toast = "nodes.lib.toast.dir_removed"
	}
	if change == nil && s.service != nil {
		change = s.service.AddNodeModelRoot
		if remove {
			change = s.service.RemoveNodeModelRoot
		}
	}
	if change == nil {
		return
	}
	nodeID := node.Record.NodeID
	s.performRemoteAction("change-remote-model-root", func() (string, *core.ApiError) {
		roots, err := change(s.nodeContext(), nodeID, dir)
		if err != nil {
			return "", err
		}
		s.updateView(func() {
			s.syncNodeState()
			for i := range s.nodes.snapshots {
				record := &s.nodes.snapshots[i].Record
				if record.NodeID == nodeID {
					record.ModelsRoot, record.ExtraModelsRoots = roots.PrimaryRoot, roots.ExtraRoots
				}
			}
			if !remove && s.nodes.addDirNodeID == nodeID {
				s.nodes.addDirOpen = false
				s.nodes.addDirDraft = ""
			}
		})
		return l10n.TRf(toast, "node", nodeDisplayName(node), "path", dir), nil
	})
}

func (s *viewState) requestNodeDownload(node core.NodeSnapshot, req core.NodeDownloadStartRequest, done func()) {
	s.requestNodeDownloadWithTarget(node, req, "", done)
}

func (s *viewState) requestNodeDownloadWithTarget(node core.NodeSnapshot, req core.NodeDownloadStartRequest, updateEngineName string, done func()) {
	if !node.Online || s.busy {
		return
	}
	start := s.nodes.startDownloadFn
	if start == nil && s.service != nil {
		start = s.service.StartNodeDownload
	}
	if start == nil {
		return
	}
	nodeID := node.Record.NodeID
	s.performRemoteAction("start-remote-download", func() (string, *core.ApiError) {
		task, err := start(s.nodeContext(), nodeID, req)
		if err != nil {
			return "", err
		}
		s.updateView(func() {
			if task.TaskID != "" {
				if s.nodes.downloadRequests == nil {
					s.nodes.downloadRequests = make(map[string]map[string]core.NodeDownloadStartRequest)
				}
				if s.nodes.downloadRequests[nodeID] == nil {
					s.nodes.downloadRequests[nodeID] = make(map[string]core.NodeDownloadStartRequest)
				}
				s.nodes.downloadRequests[nodeID][task.TaskID] = req
				if strings.TrimSpace(updateEngineName) != "" {
					if s.nodes.engineUpdateTargets == nil {
						s.nodes.engineUpdateTargets = map[string]map[string]string{}
					}
					if s.nodes.engineUpdateTargets[nodeID] == nil {
						s.nodes.engineUpdateTargets[nodeID] = map[string]string{}
					}
					s.nodes.engineUpdateTargets[nodeID][task.TaskID] = updateEngineName
				}
			}
			if done != nil && task.State != "failed" {
				done()
			}
			s.syncNodeState()
		})
		if task.State == "failed" {
			return "", nil
		}
		if strings.TrimSpace(updateEngineName) != "" {
			return l10n.TRf("models.engine.toast.update_started", "name", updateEngineName), nil
		}
		return l10n.TRf("nodes.lib.toast.dl_started", "node", nodeDisplayName(node), "name", req.Title), nil
	})
}

func (s *viewState) nodeDownloadRetryRequest(node core.NodeSnapshot, task core.RemoteDownloadTask) (core.NodeDownloadStartRequest, bool) {
	if req, ok := s.nodes.downloadRequests[node.Record.NodeID][task.TaskID]; ok {
		req.Resume = req.InstallMode != "managed_venv"
		return req, true
	}
	if task.Kind == "model" && task.SourceURL != "" {
		if entry, ok := core.CatalogEntryByURL(task.SourceURL); ok {
			req := remoteCatalogModelRequest(entry, remoteModelSourceFromURL(task.SourceURL, task.Source))
			req.Resume = true
			return req, true
		}
		return core.NodeDownloadStartRequest{
			Kind: task.Kind, Title: task.Title, Format: task.Format, Source: task.Source,
			SourceURL: task.SourceURL, TotalBytes: task.TotalBytes, Resume: true,
		}, true
	}

	platform := nodeTargetPlatform(node)
	for _, family := range s.remoteEngineFamilies(node) {
		for _, release := range family.ReleasesForPlatform(platform, false) {
			for _, build := range release.Builds {
				req := remoteEngineRequest(node, family, release, build)
				if task.SourceURL != "" && task.Title == req.Title &&
					(task.SourceURL == req.SourceURL || (req.SourceURL == "" && task.SourceURL == release.ReleaseURL)) {
					req.Resume = true
					return req, true
				}
			}
		}
	}
	return core.NodeDownloadStartRequest{}, false
}

func (s *viewState) cancelRemoteDownload(node core.NodeSnapshot, taskID string) {
	if !node.Online || s.busy {
		return
	}
	cancel := s.nodes.cancelDownloadFn
	if cancel == nil && s.service != nil {
		cancel = s.service.CancelNodeDownload
	}
	if cancel == nil {
		return
	}
	s.performRemoteAction("cancel-remote-download", func() (string, *core.ApiError) {
		if _, err := cancel(s.nodeContext(), node.Record.NodeID, taskID); err != nil {
			return "", err
		}
		s.updateView(s.syncNodeState)
		return l10n.TRf("nodes.lib.toast.dl_cancelled", "node", nodeDisplayName(node)), nil
	})
}

func (s *viewState) deleteRemoteAsset(node core.NodeSnapshot, target, kind, name string) {
	if !node.Online || s.busy {
		return
	}
	remove := s.nodes.deleteAssetFn
	if remove == nil && s.service != nil {
		remove = s.service.DeleteNodeAsset
	}
	if remove == nil {
		return
	}
	s.performRemoteAction("delete-remote-asset", func() (string, *core.ApiError) {
		if err := remove(s.nodeContext(), node.Record.NodeID, target, kind); err != nil {
			return "", err
		}
		s.updateView(s.syncNodeState)
		return l10n.TRf("nodes.lib.toast.asset_deleted", "node", nodeDisplayName(node), "name", name), nil
	})
}

func remoteCatalogModelRequest(entry core.CatalogEntry, source string) core.NodeDownloadStartRequest {
	sourceURL, _ := modelCatalogSource(entry, source)
	request := core.NodeDownloadStartRequest{
		Kind: "model", Title: modelCatalogTitle(entry), Format: modelCatalogFormat(entry),
		Source: remoteModelSourceFromURL(sourceURL, source), SourceURL: sourceURL, TotalBytes: entry.Bytes,
	}
	if sourceURL == entry.URL {
		request.ExpectedSHA256 = entry.SHA256
	}
	return request
}

func remoteCatalogModelInstalled(assets inferyard.AssetScan, entry core.CatalogEntry) bool {
	return remoteModelInstalled(assets, modelCatalogTitle(entry)) ||
		remoteModelInstalled(assets, remoteModelURLTitle(entry.URL))
}

func remoteModelURLTitle(raw string) string {
	if parsed, err := url.Parse(raw); err == nil {
		return path.Base(parsed.Path)
	}
	return ""
}

func remoteModelSourceFromURL(raw, fallback string) string {
	if parsed, err := url.Parse(raw); err == nil {
		switch strings.ToLower(parsed.Hostname()) {
		case "huggingface.co":
			return core.DownloadSourceHuggingFace
		case "modelscope.cn":
			return core.DownloadSourceModelScope
		}
	}
	return fallback
}

func remoteCustomModelRequest(raw, source string) (core.NodeDownloadStartRequest, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return core.NodeDownloadStartRequest{}, false
	}
	kind := "gguf"
	title := path.Base(parsed.Path)
	if !strings.HasSuffix(strings.ToLower(title), ".gguf") {
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		host, ref := strings.ToLower(parsed.Hostname()), "main"
		switch host {
		case "modelscope.cn":
			ref = "master"
			if len(parts) > 0 && parts[0] == "models" {
				parts = parts[1:]
			}
		case "huggingface.co":
		default:
			return core.NodeDownloadStartRequest{}, false
		}
		if len(parts) == 2 {
			parsed.Path = "/" + strings.Join(parts, "/") + "/tree/" + ref
			parsed.RawPath = ""
			raw = parsed.String()
		}
		if !core.IsSupportedModelURL(raw) || len(parts) < 2 {
			return core.NodeDownloadStartRequest{}, false
		}
		kind, title = "directory", parts[1]
	}
	return core.NodeDownloadStartRequest{
		Kind: "model", Title: title, Format: kind,
		Source: remoteModelSourceFromURL(raw, source), SourceURL: raw,
	}, true
}

func remoteStarterRequest(opt starterOption, source, platform string) core.NodeDownloadStartRequest {
	if entry, ok := core.CatalogEntryByID(opt.ModelID); ok && entry.Downloadable() &&
		(entry.Platform == "any" || entry.Platform == platform) {
		req := remoteCatalogModelRequest(entry, source)
		req.Title = starterOptionTitle(opt)
		return req
	}
	req := core.NodeDownloadStartRequest{
		Kind: "model", Title: starterOptionTitle(opt), Format: opt.ModelFormat,
		Source: source, TotalBytes: opt.EstimatedDownloadBytes,
	}
	if opt.ModelFormat != "gguf" || opt.Engine != "polystrata" || opt.Size == "" {
		return req
	}
	// These GGUF presets use the same repository and filename on both providers.
	var repo, filename string
	switch opt.Family {
	case "qwen36":
		repo, filename = "Qwen3.6-35B-A3B-MTP-GGUF", "Qwen3.6-35B-A3B"
	case "lfm25":
		repo, filename = "LFM2.5-24B-A2B-GGUF", "LFM2.5-24B-A2B"
	case "gemma4":
		repo, filename = "gemma-4-26B-A4B-it-GGUF", "gemma-4-26B-A4B-it"
	case "flint":
		repo, filename = "flint-GGUF", "flint"
	default:
		return req
	}
	host, ref := "huggingface.co", "main"
	if source == core.DownloadSourceModelScope {
		host, ref = "modelscope.cn", "master"
	}
	req.SourceURL = "https://" + host + "/unsloth/" + repo + "/resolve/" + ref + "/" + filename + "-" + url.PathEscape(opt.Size) + ".gguf"
	return req
}

func remoteEngineRequest(node core.NodeSnapshot, family core.EngineFamilyCatalog, release core.EngineRelease, build core.EnginePlatformBuild) core.NodeDownloadStartRequest {
	platform := nodeTargetPlatform(node)
	req := core.NodeDownloadStartRequest{
		Kind: "engine", Title: family.Name + " · " + release.Version, Format: family.ModelFormat,
		Source: "github", SourceURL: build.PrimaryURL(), TotalBytes: build.TotalBytes(),
		Family: family.ID, ReleaseID: release.ID, BuildID: build.ID, TargetPlatform: platform,
		InstallMode: string(build.AcquireMode),
	}
	if family.ID == "llama-cpp" && release.ID != "" {
		wantCUDA := strings.Contains(strings.ToLower(build.Variant), "cuda") || strings.Contains(strings.ToLower(build.Profile), "cuda")
		if wantCUDA {
			req.OutName = sanitizeRemoteOutName(family.ID + "-" + release.ID + "-cuda")
		} else if platform == "windows/amd64" || platform == "linux/amd64" {
			req.OutName = sanitizeRemoteOutName(family.ID + "-" + release.ID + "-cpu")
		}
	}
	return req
}
