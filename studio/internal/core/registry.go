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
	u, roots, ok, apiErr := s.beginRefreshLocked(&s.assets.AssetsRefreshing)
	if !ok {
		s.mu.Unlock()
		return apiErr
	}
	gen := s.assetsGen
	s.mu.Unlock()
	go func() {
		defer s.postSetupWG.Done()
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
	Name, Format, Architecture, Reason, Path        string
	SizeBytes, ResidentBytes, ContextLength, FileType *int64
	QuantFormat                                     string   `json:"quant_format,omitempty"`
	PackFamily                                      string   `json:"pack_family,omitempty"`
	SourceURL                                       string   `json:"source_url,omitempty"`
	DeletePath                                      string   `json:"delete_path,omitempty"`
	Available, Deletable                            bool
	CoveredPaths                                    []string `json:"-"`
}

type EngineAsset struct {
	Name, Family, Kind, Source, InstallMode, Python, Version, Distribution, Path string
	Backend                                                                      string `json:"backend,omitempty"`
	DeletePath                                                                   string `json:"delete_path,omitempty"`
	TrackKey                                                                     string `json:"track_key,omitempty"`
	Managed, LatestDownload, Deletable, IsDefault                                bool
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

func (s *Service) snapshotRegistryInputs() (UserSettings, DeviceResponse, AssetsState, []DownloadTask) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, device, assets := clone(s.settings), s.device, clone(s.assets)
	device.Snapshot = append(json.RawMessage(nil), device.Snapshot...)
	device.LastError = clone(device.LastError)
	tasks := make([]DownloadTask, len(s.downloads))
	for i, d := range s.downloads {
		tasks[i] = clone(d.Task)
	}
	return u, device, assets, tasks
}

func (s *Service) registry() registryData {
	u, device, assets, tasks := s.snapshotRegistryInputs()
	data := registryData{
		settings: u, refreshing: assets.AssetsRefreshing || device.Refreshing,
		modelRoots: activeModelRoots(u, s.paths), resultsRoot: s.resultsRoot(u), wsEngines: workspaceEnginesRoot(u, s.paths),
	}
	data.psScope = polystrataManagedScopeFor(u, s.paths, data.wsEngines)
	models := map[string]int{}
	scanned, snapErr := parseAssetsSnapshot(assets)
	if snapErr != nil {
		data.modelError = snapErr
	}
	if scanned != nil {
		data.modelError, data.scanIncomplete = assets.AssetsError, assets.AssetsError != nil
		appendScannedRegistryModels(scanned, models, &data)
	} else {
		populateFallbackRegistryModels(device, assets, models, &data)
	}
	rootsFor := s.getRegistryRoots()
	if rootsFor == nil {
		rootsFor = EngineRoots
	}
	roots := rootsFor(str(u.WorkspaceRoot))
	data.engines = scanEngineBinaries(roots...)
	engines := indexScannedEngines(data.engines, roots, u)
	s.mergeCompletedDownloadTasks(tasks, u, models, engines, &data)

	installations := allKnownEngineInstallations(u, data.wsEngines, readOnlyEngineRoots(s.paths)...)
	psModels, psScope := scanPolystrataModelConfigs(installations, polystrataScanDataDirs(u, s.paths, data.wsEngines))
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
	wsSource := l10n.TR("core.registry.source.workspace_engines_dir")
	userSource := l10n.TR("core.registry.source.user_engines_dir")
	for i := range entries {
		inWS := insideWorkspace(entries[i].path)
		applyManagedEntryMetadata(&entries[i], inWS)
		if entries[i].engine.Managed && entries[i].installation != "" {
			src := userSource
			if inWS {
				src = wsSource
			}
			entries[i].source = src
			entries[i].engine.Source = src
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
	if eng.Backend == "" && eng.Family == "vllm" {
		eng.Backend = detectVLLMVenvBackendForPlatform(cmp.Or(e.installation, eng.Path), runtime.GOOS+"/"+runtime.GOARCH)
	}
	if eng.Backend == "" {
		eng.Backend = DetectEngineBackend(EngineBackendQuery{Family: eng.Family, EnginePath: eng.Path, Name: eng.Name, Distribution: eng.Distribution, CheckLocalFS: true})
	}
	eng.TrackKey = EngineDefaultTrackKey(eng)
	return eng
}

func firstDefaultEngineName(engines []EngineAsset) string {
	if len(engines) == 0 {
		return ""
	}
	for _, eng := range engines {
		if eng.IsDefault {
			return eng.Name
		}
	}
	return engines[0].Name
}

func (s *Service) buildRegistryFromData(data registryData) Registry {
	result := Registry{
		Models: []ModelAsset{}, Engines: []EngineAsset{}, ModelError: data.modelError,
		Refreshing: data.refreshing, ScanIncomplete: data.scanIncomplete,
		TotalModelBytes: data.totalModelBytes, DiskFreeBytes: data.diskFreeBytes, ModelRoots: data.modelRoots,
	}
	protectedDataDirs := protectedPolystrataDataDirs(data.settings, s.paths, data.wsEngines)
	prot := collectOtherPolystrataProtectedRefs(data.settings, s.paths, data.wsEngines, "")
	deletableModels := deletableModelRoots(data.settings, s.paths)
	for _, e := range data.models {
		result.Models = append(result.Models, s.publicModelWithDeletable(e, data, deletableModels, protectedDataDirs, prot))
	}
	for _, e := range data.engines {
		eng := e.publicEngine()
		eng.Deletable = isEngineAssetDeletable(data.settings, s.paths, e.rawPath, e.path, eng.Kind, eng.Family, data.wsEngines, data.resultsRoot, data.engines) &&
			!isReadOnlyEnginePath(e.rawPath, e.path, s.paths)
		result.Engines = append(result.Engines, eng)
	}
	ApplyDefaultEngineFlags(result.Engines, data.settings.DefaultEngines, s.engineCheckStatesByPath())
	result.DefaultEngine = firstDefaultEngineName(result.Engines)
	return result
}

func (s *Service) publicModelWithDeletable(
	e registryEntry, data registryData, deletableModels, protectedDataDirs []string, prot protectedPolystrataRefs,
) ModelAsset {
	m := e.publicModel()
	if m.Format == "strata_pack" {
		m.Deletable = isManagedPolystrataModelDeletable(e.rawPath, e.path, data.psScope, data.resultsRoot) &&
			!isReadOnlyModelPath(e.rawPath, e.path, s.paths) && !isReadOnlyEnginePath(e.rawPath, e.path, s.paths)
		return m
	}
	m.Deletable = isModelDeletable(e.rawPath, e.path, deletableModels, data.resultsRoot) &&
		!isReadOnlyModelPath(e.rawPath, e.path, s.paths)
	if m.Deletable {
		if _, protected := resolveModelDeleteTargetProtected(e.path, m.Format, deletableModels, protectedDataDirs, prot); protected {
			m.Deletable = false
		}
	}
	return m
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
