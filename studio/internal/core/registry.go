package core

import (
	"cmp"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type AssetsState struct {
	Snapshot         json.RawMessage      `json:"snapshot"`
	Parsed           *inferyard.AssetScan `json:"-"`
	CapturedAt       *string              `json:"captured_at"`
	AssetsRefreshing bool                 `json:"refreshing"`
	AssetsError      *ApiError            `json:"last_error"`
}

func (s *Service) Assets() AssetsState { s.mu.Lock(); defer s.mu.Unlock(); return clone(s.assets) }

func (s *Service) RefreshAssets() *ApiError {
	s.mu.Lock()
	if s.assets.AssetsRefreshing {
		s.mu.Unlock()
		return Conflict("refresh_in_progress")
	}
	u := clone(s.settings)
	roots := s.allModelsRoots(u)
	if len(roots) == 0 {
		s.mu.Unlock()
		return Conflict("settings_incomplete")
	}
	s.assets.AssetsRefreshing = true
	gen := s.assetsGen
	s.mu.Unlock()
	go func() {
		p := s.probe(u)
		var failure *ApiError
		var snapshot json.RawMessage
		var parsed *inferyard.AssetScan
		outdated := false
		switch p.Status {
		case "outdated":
			outdated = true
		case "ok":
			out, e := s.exec(s.ctx, *p.Path, append([]string{"assets", "scan"}, modelsRootCLIArgs(roots)...)...)
			if e != nil {
				if errors.Is(e, os.ErrNotExist) || errors.Is(e, exec.ErrNotFound) {
					outdated = true
				} else {
					failure = Err("internal_error")
				}
			} else if out.ExitCode != 0 && out.ExitCode != inferyard.ExitBlocked {
				failure = cmp.Or(exitError(out, nil), Err("cli_error"))
			} else if r, parseErr := inferyard.Parse(out.Stdout); parseErr != nil || r.Command != "assets scan" {
				outdated = true
			} else if scan, scanErr := inferyard.ParseAssetScan(r.Details); scanErr != nil {
				if out.ExitCode == inferyard.ExitBlocked {
					outdated = true
				} else {
					failure = Err("internal_error")
				}
			} else {
				snapshot, parsed = r.Details, &scan
			}
		default:
			failure = Err("cli_unavailable")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if gen != s.assetsGen {
			return
		}
		s.assets.AssetsRefreshing = false
		if outdated {
			s.assets.Snapshot, s.assets.Parsed, s.assets.CapturedAt, s.assets.AssetsError = nil, nil, nil, Err("cli_outdated")
		} else if failure == nil {
			s.assets.Snapshot, s.assets.Parsed, s.assets.CapturedAt, s.assets.AssetsError = snapshot, parsed, ptr(now()), nil
		} else {
			s.assets.AssetsError = failure
		}
		s.Bus.Publish("assets.updated", map[string]any{"snapshot": s.assets.Snapshot, "captured_at": s.assets.CapturedAt, "error": s.assets.AssetsError})
	}()
	return nil
}

type Registry struct {
	ModelError      *ApiError
	Refreshing      bool
	ScanIncomplete  bool
	Models          []ModelAsset
	Engines         []EngineAsset
	DefaultEngine   string
	TotalModelBytes int64
	DiskFreeBytes   *int64
	ModelRoots      []string
}

type ModelAsset struct {
	Name, Format, Architecture, Reason, Path string
	SizeBytes, ResidentBytes, ContextLength  *int64
	SourceURL                                string `json:"source_url,omitempty"`
	DeletePath                               string `json:"delete_path,omitempty"`
	Available, Deletable                     bool
	CoveredPaths                             []string `json:"-"`
}

type EngineAsset struct {
	Name, Family, Kind, Source, InstallMode, Python, Version, Distribution, Path string
	Backend                                                                      string `json:"backend,omitempty"`
	DeletePath                                                                   string `json:"delete_path,omitempty"`
	Managed, LatestDownload, Deletable                                           bool
}

type registryEntry struct {
	path, rawPath, source, installation, family, receipt, displayName string
	assetFiles                                                        []assetFileSize
	model                                                             ModelAsset
	engine                                                            EngineAsset
	modified, downloaded                                              time.Time
}

type registryData struct {
	settings        UserSettings
	modelError      *ApiError
	refreshing      bool
	scanIncomplete  bool
	models, engines []registryEntry
	modelRoots      []string
	resultsRoot     *string
	wsEngines       string
	psScope         polystrataManagedScope
	totalModelBytes int64
	diskFreeBytes   *int64
}

func (s *Service) registry() registryData {
	s.mu.Lock()
	u, device, assets := clone(s.settings), s.device, clone(s.assets)
	device.Snapshot = append(json.RawMessage(nil), device.Snapshot...)
	device.LastError = clone(device.LastError)
	tasks := make([]DownloadTask, len(s.downloads))
	for i, d := range s.downloads {
		tasks[i] = clone(d.Task)
	}
	s.mu.Unlock()
	data := registryData{
		settings: u, refreshing: assets.AssetsRefreshing || device.Refreshing,
		modelRoots: activeModelRoots(u, s.paths), resultsRoot: s.resultsRoot(u), wsEngines: workspaceEnginesRoot(u, s.paths),
	}
	data.psScope = polystrataManagedScopeFor(u, s.paths, data.wsEngines)
	models := map[string]int{}
	var scanned *inferyard.AssetScan
	if assets.Parsed != nil {
		scanned = assets.Parsed
	} else if len(assets.Snapshot) > 0 {
		if parsed, err := inferyard.ParseAssetScan(assets.Snapshot); err == nil {
			scanned = &parsed
		} else {
			data.modelError = &ApiError{Code: "cli_error", Message: l10n.TR("core.registry.err.asset_snapshot_unreadable")}
		}
	}
	if scanned != nil {
		data.modelError, data.scanIncomplete = assets.AssetsError, assets.AssetsError != nil
		for _, model := range scanned.Models {
			path, err := canonical(model.Path)
			if err != nil || !filepath.IsAbs(path) {
				continue
			}
			if _, found := models[path]; found {
				continue
			}
			source := l10n.TR("core.registry.source.local_model")
			if model.Format == "directory" {
				source = l10n.TR("core.registry.source.model_directory")
			}
			models[path] = len(data.models)
			data.models = append(data.models, registryEntry{
				path: path, rawPath: model.Path, source: source,
				model: ModelAsset{
					Name: filepath.Base(path), Format: model.Format, SizeBytes: model.SizeBytes,
					Architecture: str(model.Architecture), ContextLength: model.ContextLength, Available: model.Available, Reason: str(model.Reason),
				},
			})
		}
	} else {
		data.modelError = device.LastError
		if data.modelError == nil && assets.AssetsError != nil && assets.AssetsError.Code != "cli_outdated" {
			data.modelError = assets.AssetsError
		}
		var snapshot struct {
			Models []struct {
				Path                  string
				SizeBytes             *int64 `json:"size_bytes"`
				Architecture          string
				ContextLength         *int64 `json:"context_length"`
				Status, Reason        string
				ChatTemplateAvailable *bool `json:"chat_template_available"`
			}
		}
		parseErr := json.Unmarshal(device.Snapshot, &snapshot)
		data.scanIncomplete = len(device.Snapshot) == 0 || parseErr != nil || device.LastError != nil || assets.AssetsError != nil
		if len(device.Snapshot) > 0 && parseErr != nil {
			data.modelError = &ApiError{Code: "cli_error", Message: l10n.TR("core.registry.err.device_snapshot_unreadable")}
		}
		if parseErr == nil {
			for _, model := range snapshot.Models {
				path, err := canonical(model.Path)
				if err != nil || !filepath.IsAbs(path) {
					continue
				}
				if _, found := models[path]; found {
					continue
				}
				available, reason := model.Status == "available", model.Reason
				if available && model.ChatTemplateAvailable != nil && !*model.ChatTemplateAvailable {
					available, reason = false, "chat_template_unavailable"
				}
				models[path] = len(data.models)
				data.models = append(data.models, registryEntry{
					path: path, rawPath: model.Path, source: l10n.TR("core.registry.source.device_snapshot"),
					model: ModelAsset{
						Name: filepath.Base(path), Format: "gguf", SizeBytes: model.SizeBytes,
						Architecture: model.Architecture, ContextLength: model.ContextLength, Available: available, Reason: reason,
					},
				})
			}
		}
		for i, root := range data.modelRoots {
			local, failure := scanDirectoryModels(root)
			if i == 0 && data.modelError == nil {
				data.modelError = failure
			}
			for _, entry := range local {
				if _, found := models[entry.path]; !found {
					models[entry.path] = len(data.models)
					data.models = append(data.models, entry)
				}
			}
		}
	}
	rootsFor := EngineRoots
	if customRoots := s.getRegistryRoots(); customRoots != nil {
		rootsFor = customRoots
	}
	roots := rootsFor(str(u.WorkspaceRoot))
	data.engines = scanEngineBinaries(roots...)
	engines := map[string]int{}
	for i, e := range data.engines {
		identity := e.path
		if resolved, err := canonical(e.path); err == nil {
			identity = resolved
		}
		data.engines[i].path, engines[identity] = identity, i
		source := l10n.TR("core.registry.source.user_engines_dir")
		if len(roots) > 0 && e.source == roots[0] && str(u.WorkspaceRoot) != "" {
			source = l10n.TR("core.registry.source.workspace_engines_dir")
		}
		data.engines[i].source = source
	}
	for _, task := range tasks {
		if task.State != "done" {
			continue
		}
		if task.Kind == "engine" {
			path, err := canonical(str(task.EnginePath))
			if err != nil || !filepath.IsAbs(path) || str(task.EnginePath) == "" {
				continue
			}
			root := filepath.Join(str(workspaceRoot(u)), "engines")
			if s.paths != nil {
				root = s.paths.Engines
			}
			if _, err := Resolve(root, task.OutDir); err != nil {
				continue
			}
			if _, err := Resolve(task.OutDir, path); err != nil {
				continue
			}
			if instInfo, instErr := os.Lstat(filepath.Join(task.OutDir, "installation.json")); instErr == nil && instInfo.Mode().IsRegular() {
				continue
			}
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode()&0o111 == 0) {
				continue
			}
			completed, _ := time.Parse(time.RFC3339Nano, str(task.FinishedAt))
			entry := registryEntry{
				path: path, rawPath: str(task.EnginePath),
				source:      l10n.TRf("core.registry.source.engine_download", "dir", filepath.Base(task.OutDir)),
				receipt:     engineReceipt(path),
				displayName: engineReadableName(path, filepath.Base(task.OutDir), task.SourceUrl),
				modified:    info.ModTime(), downloaded: completed,
			}
			if i, found := engines[path]; found {
				data.engines[i] = entry
			} else {
				engines[path] = len(data.engines)
				data.engines = append(data.engines, entry)
			}
		} else if task.Kind == "model" {
			appendDownloadedModelEntries(task.OutDir, s.modelsRoot(u), models, &data.models)
		}
	}
	installations := allKnownEngineInstallations(u, data.wsEngines)
	psModels, psScope := scanPolystrataModelConfigs(installations, defaultManagedPolystrataDataDirs(u, s.paths, data.wsEngines))
	for _, entry := range psModels {
		if _, found := models[entry.path]; !found {
			models[entry.path] = len(data.models)
			data.models = append(data.models, entry)
		}
	}
	data.models = deduplicatePolystrataModels(data.models, psScope)
	applyModelSourceReceipts(data.models)
	data.engines = dropInstalledBareBinaries(append(data.engines, installationEntries(installations)...), installations)
	sort.SliceStable(data.engines, func(i, j int) bool {
		a, b := data.engines[i], data.engines[j]
		if !a.downloaded.Equal(b.downloaded) {
			return a.downloaded.After(b.downloaded)
		}
		return a.modified.After(b.modified)
	})
	nameEntries(data.models, false)
	nameEntries(data.engines, true)
	applyManagedEngineMetadata(data.engines, data.wsEngines)
	s.applyVerifiedEngineChecks(data.engines)
	if len(data.engines) > 0 && !data.engines[0].downloaded.IsZero() {
		data.engines[0].engine.LatestDownload = true
	}
	data.totalModelBytes, data.diskFreeBytes = registryStorageMetrics(u, s.paths, data.modelRoots, data.models, scanned)
	return data
}

func applyModelSourceReceipts(entries []registryEntry) {
	for i := range entries {
		if entries[i].model.SourceURL == "" {
			entries[i].model.SourceURL = readModelSourceReceiptURL(entries[i].path, entries[i].model.Format)
		}
	}
}

func readModelSourceReceiptURL(assetPath, format string) string {
	cleaned := strings.TrimSpace(assetPath)
	if cleaned == "" {
		return ""
	}
	dir := filepath.Dir(cleaned)
	if format == "directory" {
		dir = cleaned
	}
	raw, err := os.ReadFile(filepath.Join(dir, "source.json"))
	if err != nil || len(raw) == 0 || len(raw) > 64*1024 {
		return ""
	}
	var doc struct {
		Platform, Repository string
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	repo := strings.Trim(strings.TrimSpace(doc.Repository), "/")
	if repo == "" || strings.Count(repo, "/") != 1 {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(doc.Platform)) {
	case "huggingface":
		return "https://huggingface.co/" + repo
	case "modelscope":
		return "https://modelscope.cn/models/" + repo
	default:
		return ""
	}
}

func applyManagedEngineMetadata(entries []registryEntry, wsEnginesRoot string) {
	insideWorkspace := func(path string) bool {
		root, err := canonical(wsEnginesRoot)
		return wsEnginesRoot != "" && err == nil && withinCanonicalDir(root, path)
	}
	for i := range entries {
		entry := &entries[i]
		entry.engine.InstallMode = "external"
		if entry.installation != "" {
			entry.engine.Version = readInstallationVersion(entry.path)
		} else {
			entry.engine.Version = readLlamaPrepareSourceVersion(*entry)
		}
		var receipt managedEngineReceipt
		var found bool
		for _, dir := range []string{filepath.Dir(entry.path), filepath.Dir(filepath.Dir(entry.path))} {
			if receipt, found = readManagedEngineReceipt(dir); found {
				break
			}
		}
		if found {
			entry.engine.Managed, entry.engine.InstallMode = true, receipt.InstallMode
			if receipt.InstallMode == managedEngineVenvInstallMode {
				if liveVer := readVenvPackageVersion(*entry, receipt.Family); liveVer != "" {
					entry.engine.Version = liveVer
					continue
				}
			}
			entry.engine.Version = cmp.Or(receipt.Version, entry.engine.Version)
			continue
		}
		if entry.installation != "" && hasPolystrataRuntimeReceipt(filepath.Dir(entry.path)) {
			entry.engine.Managed, entry.engine.InstallMode = true, "polystrata"
			continue
		}
		if entry.installation != "" && hasStrataRuntimeReceipt(filepath.Dir(entry.path)) {
			entry.engine.Managed, entry.engine.InstallMode = true, ManagedStrataInstallMode
			if r, ok := readStrataRuntimeReceipt(filepath.Dir(entry.path)); ok && strings.TrimSpace(r.ReleaseVersion) != "" {
				entry.engine.Version = strings.TrimSpace(r.ReleaseVersion)
			}
			continue
		}
		if entry.engine.Kind != "local_installation" && insideWorkspace(entry.path) {
			entry.engine.Managed, entry.engine.InstallMode = true, "binary"
		}
	}
}

func (s *Service) Registry() Registry { return s.buildRegistryFromData(s.registry()) }

func (e registryEntry) publicModel() ModelAsset { m := e.model; m.Path = e.path; return m }

func (e registryEntry) publicEngine() EngineAsset {
	eng := e.engine
	eng.Path = e.path
	if eng.Family == "llama-cpp" || (eng.Family == "" && strings.Contains(strings.ToLower(eng.Name), "llama")) {
		eng.Distribution = detectLlamaDistribution(e, eng.Version, "")
	}
	if eng.Backend == "" && inferyard.IsStrataServerFamily(eng.Family) {
		if e.installation != "" {
			eng.Backend = NormalizeComputeBackend(readPolystrataBackend(filepath.Dir(e.installation)))
		}
		if eng.Backend == "" && eng.Path != "" {
			eng.Backend = NormalizeComputeBackend(readPolystrataBackend(filepath.Dir(eng.Path)))
		}
	}
	if eng.Backend == "" {
		eng.Backend = DetectEngineBackend(eng.Family, eng.Path, eng.Name, eng.Distribution, "", "", true)
	}
	return eng
}

func (s *Service) buildRegistryFromData(data registryData) Registry {
	result := Registry{
		Models: []ModelAsset{}, Engines: []EngineAsset{}, ModelError: data.modelError,
		Refreshing: data.refreshing, ScanIncomplete: data.scanIncomplete,
		TotalModelBytes: data.totalModelBytes, DiskFreeBytes: data.diskFreeBytes, ModelRoots: data.modelRoots,
	}
	protectedDataDirs := protectedPolystrataDataDirs(data.settings, s.paths, data.wsEngines)
	prot := collectOtherPolystrataProtectedRefs(data.settings, s.paths, data.wsEngines, "")
	for _, e := range data.models {
		m := e.publicModel()
		if m.Format == "strata_pack" {
			m.Deletable = isManagedPolystrataModelDeletable(e.rawPath, e.path, data.psScope, data.resultsRoot)
		} else {
			m.Deletable = isModelDeletable(e.rawPath, e.path, data.modelRoots, data.resultsRoot)
			if m.Deletable {
				if _, protected := resolveModelDeleteTargetProtected(e.path, m.Format, data.modelRoots, protectedDataDirs, prot); protected {
					m.Deletable = false
				}
			}
		}
		result.Models = append(result.Models, m)
	}
	for _, e := range data.engines {
		eng := e.publicEngine()
		eng.Deletable = isEngineAssetDeletable(data.settings, s.paths, e.rawPath, e.path, eng.Kind, eng.Family, data.wsEngines, data.resultsRoot, data.engines)
		result.Engines = append(result.Engines, eng)
	}
	if len(result.Engines) > 0 {
		result.DefaultEngine = result.Engines[0].Name
	}
	return result
}

func (s *Service) resourcePath(name string, engine bool) (string, *ApiError) {
	data := s.registry()
	entries := data.models
	if engine {
		entries = data.engines
	}
	for _, entry := range entries {
		if (engine && entry.engine.Name == name) || (!engine && entry.model.Name == name && entry.model.Available) {
			return entry.path, nil
		}
	}
	return "", Err("not_found")
}
