package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/localnode"
	"inferyard/studio/internal/remote"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

var Version = "dev"

type Executor func(context.Context, string, ...string) (inferyard.Execution, error)

type Options struct {
	Paths              *BoundPaths
	ProcessStartTicks  func(int64) (int64, error)
	SignalProcess      func(int64, os.Signal) error
	OrphanStopTimeout  time.Duration
	SettingsPath       string
	Execute            Executor
	ExecStream         func(context.Context, func(string), string, ...string) (inferyard.Execution, error)
	HostStatePath      string
	EngineStartTimeout time.Duration
	Update             UpdateOptions
	EngineUpdate       EngineUpdateOptions
	RemoteHub          remote.Hub
	LocalNode          *localnode.DialConfig
}

type preparingService struct {
	estimatedMemoryGB float64
	gpuLayers         *int
}

// Service coordinates Studio's local and remote runtime state.
// Mutable domain state and lock discipline are partitioned into single-owner
// components defined in service_state.go.
type Service struct {
	paths            *BoundPaths
	Bus              *EventBus
	mu               sync.Mutex
	serviceLifecycle // Lifecycle context, closing flag, shutdown/queue coordination.
	settingsState    // User settings, settingsMu, and settings file path.
	engineRuntime    // Local primary engine, managed services, orphans, and process hooks.
	engineCheckState // Engine eligibility verification cache and concurrency gate.
	cliProbeState    // InferYard CLI version and serve-capability probe cache.
	envSetupState    // Environment provisioning and CLI installation orchestration.
	sweepRuntime     // Active Config Sweep coordination and sweep store I/O lock.
	workspaceRuntime // Local device, assets, history, runs, downloads, presets, exclusivity.
	execRuntime      // CLI executor hooks, worker pool, and shutdown waitgroups.
	caches           serviceCaches
	updater          *updateManager
	engineUpdater    *engineUpdateManager
	nodes            *NodeManager
	localOwner       *localOwnerBridge
	chat             *chatStore
}

func prepareServiceOptions(o *Options) (*inferyard.WorkerPool, string, error) {
	if o.Paths != nil {
		o.Paths = o.Paths.clone()
		if err := o.Paths.validate(); err != nil {
			return nil, "", err
		}
		o.SettingsPath = o.Paths.Settings
	}
	if o.SettingsPath == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return nil, "", err
		}
		o.SettingsPath = filepath.Join(d, "InferYard Studio", "settings.json")
	}
	var workerPool *inferyard.WorkerPool
	var probeCachePath string
	if o.Execute == nil {
		workerPool = inferyard.NewWorkerPool()
		probeCachePath = filepath.Join(filepath.Dir(o.SettingsPath), "cli-probe-cache.json")
		o.Execute = func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
			return workerPool.Exec(ctx, path, args...)
		}
		if o.ExecStream == nil {
			o.ExecStream = func(ctx context.Context, onLine func(string), path string, args ...string) (inferyard.Execution, error) {
				return workerPool.ExecStream(ctx, onLine, path, args...)
			}
		}
	}
	if o.ExecStream == nil {
		o.ExecStream = fallbackExecStream(o.Execute)
	}
	return workerPool, probeCachePath, nil
}

func fallbackExecStream(execFn Executor) func(context.Context, func(string), string, ...string) (inferyard.Execution, error) {
	return func(ctx context.Context, onLine func(string), path string, args ...string) (inferyard.Execution, error) {
		out, err := execFn(ctx, path, args...)
		if onLine != nil && len(out.Stderr) > 0 {
			for _, line := range strings.Split(strings.TrimRight(string(out.Stderr), "\r\n"), "\n") {
				onLine(strings.TrimRight(line, "\r"))
			}
		}
		return out, err
	}
}

func loadInitialUserSettings(path string) (UserSettings, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return UserSettings{}, nil
	}
	if err != nil {
		return UserSettings{}, err
	}
	var settings UserSettings
	if json.Unmarshal(raw, &settings) != nil {
		log.Print("settings: invalid JSON or field types; using defaults")
		return UserSettings{}, nil
	}
	return settings, nil
}

func New(ctx context.Context, o Options) (*Service, error) {
	workerPool, probeCachePath, err := prepareServiceOptions(&o)
	if err != nil {
		return nil, err
	}
	cleanupOnErr := func(cancel context.CancelFunc) {
		cancel()
		if workerPool != nil {
			workerPool.Close()
		}
	}
	serviceCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	settings, err := loadInitialUserSettings(o.SettingsPath)
	if err != nil {
		cleanupOnErr(cancel)
		return nil, err
	}
	localOwner, err := connectLocalOwner(ctx, o.LocalNode)
	if err != nil {
		cleanupOnErr(cancel)
		return nil, err
	}
	s := &Service{
		Bus:              NewEventBus(),
		serviceLifecycle: serviceLifecycle{ctx: serviceCtx, cancel: cancel, shutdownDone: make(chan struct{}), queueDone: make(chan struct{})},
		settingsState:    settingsState{settings: settings, settingsPath: o.SettingsPath},
		engineRuntime:    newEngineRuntime(o),
		engineCheckState: newEngineCheckState(),
		cliProbeState:    cliProbeState{probeCachePath: probeCachePath},
		workspaceRuntime: newWorkspaceRuntime(o.HostStatePath),
		execRuntime:      execRuntime{execFn: o.Execute, execStreamFn: o.ExecStream, workerPool: workerPool},
		paths:            o.Paths,
		localOwner:       localOwner,
	}
	s.updater, s.engineUpdater = newUpdateManager(s, o.Update), newEngineUpdateManager(s, o.EngineUpdate)
	s.chat = newChatStore(s, o.SettingsPath)
	if s.paths != nil {
		s.settings = s.paths.bind(s.settings)
		s.registryRootsFn = func(string) []string { return allEngineScanRoots(s.paths) }
	}
	nodes, err := newNodeManager(s, o.RemoteHub)
	if err != nil {
		_ = localOwner.disconnect(ctx, false)
		cleanupOnErr(cancel)
		return nil, err
	}
	s.nodes = nodes
	s.loadPersistedProbeCache()
	s.detectEngineOwner()
	go s.runQueue()
	go func() {
		select {
		case <-ctx.Done():
			s.beginShutdown()
		case <-s.shutdownDone:
		}
	}()
	if s.modelsRoot(s.settings) != nil {
		s.RefreshAssets()
		s.RefreshDevice()
	}
	return s, nil
}

func (s *Service) withCLIEnv(execCtx context.Context) context.Context {
	if s.UseHFMirror() {
		return inferyard.WithEnvOverrides(execCtx, "HF_ENDPOINT="+HFMirrorEndpoint)
	}
	return execCtx
}

func (s *Service) exec(execCtx context.Context, path string, args ...string) (inferyard.Execution, error) {
	if !s.beginExec() {
		return inferyard.Execution{}, context.Canceled
	}
	defer s.execWG.Done()
	if execCtx == nil {
		execCtx = s.ctx
	}
	execCtx = s.withCLIEnv(execCtx)
	s.execMu.RLock()
	fn := s.execFn
	s.execMu.RUnlock()
	return fn(execCtx, path, args...)
}

func (s *Service) execStream(execCtx context.Context, onLine func(string), path string, args ...string) (inferyard.Execution, error) {
	if !s.beginExec() {
		return inferyard.Execution{}, context.Canceled
	}
	defer s.execWG.Done()
	if execCtx == nil {
		execCtx = s.ctx
	}
	execCtx = s.withCLIEnv(execCtx)
	s.execMu.RLock()
	fn := s.execStreamFn
	s.execMu.RUnlock()
	return fn(execCtx, onLine, path, args...)
}

func (s *Service) setExec(fn Executor) Executor {
	s.execMu.Lock()
	prev := s.execFn
	s.execFn = fn
	s.execMu.Unlock()
	return prev
}

func (s *Service) wrapExec(wrap func(Executor) Executor) {
	s.execMu.Lock()
	s.execFn = wrap(s.execFn)
	s.execMu.Unlock()
}

func (s *Service) getRegistryRoots() func(string) []string {
	s.execMu.RLock()
	fn := s.registryRootsFn
	s.execMu.RUnlock()
	return fn
}

func (s *Service) setRegistryRoots(fn func(string) []string) {
	s.execMu.Lock()
	s.registryRootsFn = fn
	s.execMu.Unlock()
}

func (s *Service) goPostSetup(fn func(context.Context)) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	if s.closing || (s.ctx != nil && s.ctx.Err() != nil) {
		s.mu.Unlock()
		return
	}
	s.postSetupWG.Add(1)
	ctx := s.ctx
	s.mu.Unlock()
	go func() {
		defer s.postSetupWG.Done()
		fn(ctx)
	}()
}

func (s *Service) userSettings() UserSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(s.settings)
}

func (s *Service) Settings() SettingsResponse {
	u := s.userSettings()
	p := s.probe(u)
	return SettingsResponse{u, EffectiveSettings{
		WorkspaceRoot: workspaceRoot(u), InferyardPath: p.Path, InferyardVersion: p.Version, InferyardStatus: p.Status,
		ResultsRoot: s.resultsRoot(u), ModelsRoot: s.modelsRoot(u), ExtraModelsRoots: append([]string(nil), u.ExtraModelsRoots...),
		DownloadSource: NormalizeDownloadSource(u.DownloadSource), DownloadProxy: u.DownloadProxy, UseHFMirror: u.UseHFMirror,
		Theme: NormalizeTheme(u.Theme), Accent: NormalizeAccent(u.Accent), FontSize: NormalizeFontSize(u.FontSize),
		Language: NormalizeLanguage(u.Language), ReasoningMode: NormalizeReasoningMode(u.ReasoningMode),
		MinimizeToTray: u.MinimizeToTray, KeepServicesOnQuit: EffectiveKeepServicesOnQuitValue(u), ReportsRoot: s.reportsRoot(u),
	}}
}

func (s *Service) validateSettingsPatchKeys(patch map[string]json.RawMessage) *ApiError {
	for k := range patch {
		if !isAllowedSettingKey(k, false) {
			return Err("invalid_request")
		}
		if s.paths != nil && !isAllowedSettingKey(k, true) {
			return Conflict("paths_bound")
		}
	}
	return nil
}

func patchPathSettings(u *UserSettings, patch map[string]json.RawMessage) *ApiError {
	for _, k := range []string{"workspace_root", "inferyard_path"} {
		v, ok := patch[k]
		if !ok {
			continue
		}
		var p *string
		if json.Unmarshal(v, &p) != nil || (p == nil && k != "inferyard_path") || (p != nil && (!filepath.IsAbs(*p) || strings.ContainsRune(*p, 0))) {
			return Err("invalid_request")
		}
		if k == "workspace_root" {
			u.WorkspaceRoot = p
		} else {
			u.InferyardPath = p
		}
	}
	return nil
}

func (s *Service) UpdateSettings(patch map[string]json.RawMessage) (SettingsResponse, *ApiError) {
	s.settingsMu.Lock()
	if apiErr := s.validateSettingsPatchKeys(patch); apiErr != nil {
		s.settingsMu.Unlock()
		return SettingsResponse{}, apiErr
	}
	u := s.userSettings()
	prevWorkspace, prevCLI := str(workspaceRoot(u)), str(u.InferyardPath)
	prevSource, prevProxy, prevHFMirror := NormalizeDownloadSource(u.DownloadSource), str(u.DownloadProxy), u.UseHFMirror
	if apiErr := patchPathSettings(&u, patch); apiErr != nil {
		s.settingsMu.Unlock()
		return SettingsResponse{}, apiErr
	}
	for _, k := range []string{"extra_models_roots", "download_source", "download_proxy", "use_hf_mirror", "theme", "accent", "font_size", "language", "reasoning_mode", "minimize_to_tray", "keep_services_on_quit"} {
		if v, ok := patch[k]; ok {
			if _, apiErr := s.applySettingsPatchExtra(&u, k, v); apiErr != nil {
				s.settingsMu.Unlock()
				return SettingsResponse{}, apiErr
			}
		}
	}
	res, apiErr := s.saveSettings(u)
	wsChanged := str(workspaceRoot(u)) != prevWorkspace
	cliChanged := str(u.InferyardPath) != prevCLI
	netChanged := NormalizeDownloadSource(u.DownloadSource) != prevSource || str(u.DownloadProxy) != prevProxy || u.UseHFMirror != prevHFMirror
	s.settingsMu.Unlock()
	if apiErr == nil {
		s.onEnvironmentSettingsChanged(wsChanged, cliChanged, netChanged)
	}
	return res, apiErr
}

func (s *Service) saveSettings(u UserSettings) (SettingsResponse, *ApiError) {
	return s.persistSettings(u, false)
}

func (s *Service) persistSettings(u UserSettings, forceCLIRefresh bool) (SettingsResponse, *ApiError) {
	if s.paths != nil && !s.paths.matches(u) {
		return SettingsResponse{}, Conflict("paths_bound")
	}
	s.mu.Lock()
	workspaceChanged := str(workspaceRoot(u)) != str(workspaceRoot(s.settings))
	if workspaceChanged && (s.orphan != nil || len(s.orphanedServices) > 0 || len(s.preparingServices) > 0 || s.runsActiveLocked() || s.hasActiveManagedServicesLocked() || (s.engine != nil && isActiveServiceState(s.engine.state.State))) {
		s.mu.Unlock()
		return SettingsResponse{}, Err("workspace_busy")
	}
	s.mu.Unlock()
	settingsDir := filepath.Dir(s.settingsPath)
	if err := os.MkdirAll(settingsDir, 0o700); err != nil {
		return SettingsResponse{}, Err("internal_error")
	}
	if err := os.Chmod(settingsDir, 0o700); err != nil {
		return SettingsResponse{}, Err("internal_error")
	}
	data, _ := json.Marshal(u)
	if err := writeFileAtomic(settingsDir, s.settingsPath, data, 0); err != nil {
		return SettingsResponse{}, Err("internal_error")
	}
	s.mu.Lock()
	cliChanged := forceCLIRefresh || str(u.InferyardPath) != str(s.settings.InferyardPath)
	changed := str(s.resultsRoot(u)) != str(s.resultsRoot(s.settings))
	modelsChanged := str(s.modelsRoot(u)) != str(s.modelsRoot(s.settings)) || !slices.Equal(u.ExtraModelsRoots, s.settings.ExtraModelsRoots)
	if modelsChanged || cliChanged {
		s.deviceGeneration++
		s.device = DeviceResponse{}
		s.assetsGen++
		s.assets = AssetsState{}
	}
	if workspaceChanged {
		s.engine, s.services, s.orphanedServices = nil, map[string]*engineEntry{}, map[string]*orphanEngine{}
		s.exitNotices, s.exitNoticesLoaded = nil, false
	}
	s.settings = u
	if changed {
		s.rebuilding = true
		s.history = RunHistoryResponse{ResultsRoot: s.resultsRoot(u), ScannedAt: now(), Batches: []BatchSummary{}, StandaloneRuns: []RunSummary{}}
	}
	s.mu.Unlock()
	if workspaceChanged || changed {
		s.caches.clearAll()
	}
	if cliChanged {
		s.clearProbeCache()
		s.evictProgressCache()
		if !forceCLIRefresh && s.probe(u).Status == "ok" {
			s.warmCompatibleCLI(s.ctx)
			if s.Bus != nil {
				_ = s.Bus.Publish("sync.reset", map[string]string{"reason": "cli_upgraded"})
			}
		}
	}
	if workspaceChanged {
		s.detectEngineOwner()
	}
	if changed {
		go s.rebuild(u)
	}
	if (modelsChanged || cliChanged) && len(s.allModelsRoots(u)) > 0 {
		s.RefreshAssets()
		s.RefreshDevice()
	}
	res := s.Settings()
	_ = s.Bus.Publish("settings.updated", res)
	return res, nil
}
