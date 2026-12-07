package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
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
}

type preparingService struct {
	estimatedMemoryGB float64
	gpuLayers         *int
}

type Service struct {
	paths                                                                    *BoundPaths
	orphan                                                                   *orphanEngine
	identityReader                                                           func(int64) (int64, error)
	processSignal                                                            func(int64, os.Signal) error
	orphanStopTimeout                                                        time.Duration
	execMu                                                                   sync.RWMutex
	registryRootsFn                                                          func(string) []string
	ctx                                                                      context.Context
	cancel                                                                   context.CancelFunc
	closing, execClosed, updateApplying                                      bool
	shutdownOnce                                                             sync.Once
	shutdownDone, queueDone                                                  chan struct{}
	speedPreparing, execWG, postSetupWG                                      sync.WaitGroup
	activeSweep, activeSweepNode                                             string
	sweepCancel                                                              context.CancelFunc
	sweepUserCancelled                                                       bool
	sweepDone                                                                chan struct{}
	sweepTarget                                                              sweepTarget
	mu, settingsMu, presetsMu, exclusivityMu                                 sync.Mutex
	reportSem                                                                chan struct{}
	sweepIOMu                                                                sync.RWMutex
	settings                                                                 UserSettings
	keepServicesOnShutdown                                                   *bool
	exitNotices                                                              []ServiceExitNotice
	exitNoticesLoaded                                                        bool
	adoptPollInterval, runtimeMemInterval                                    time.Duration
	settingsPath                                                             string
	execFn                                                                   Executor
	execStreamFn                                                             func(context.Context, func(string), string, ...string) (inferyard.Execution, error)
	Bus                                                                      *EventBus
	device                                                                   DeviceResponse
	deviceGeneration                                                         uint64
	assets                                                                   AssetsState
	assetsGen                                                                uint64
	history                                                                  RunHistoryResponse
	rebuilding                                                               bool
	runs                                                                     []*runEntry
	downloads                                                                []*downloadEntry
	deletingAssets                                                           int
	engine                                                                   *engineEntry
	services                                                                 map[string]*engineEntry
	orphanedServices                                                         map[string]*orphanEngine
	reservedPorts                                                            map[int]bool
	preparingServices                                                        map[string]preparingService
	engineTimeout                                                            time.Duration
	wake                                                                     chan struct{}
	hostStatePath                                                            string
	checkMu                                                                  sync.Mutex
	checks                                                                   map[string]engineCheckEntry
	checkInflight                                                            map[string]bool
	checkNames                                                               []engineCheckTarget
	checkCLI                                                                 string
	checkGeneration                                                          uint64
	checkSupported                                                           bool
	checkSem                                                                 chan struct{}
	checkRetry                                                               time.Duration
	probeMu, probeExecMu, serveProbeExecMu, probeCacheDiskMu, progressExecMu sync.Mutex
	workerPool                                                               *inferyard.WorkerPool
	probeCachePath                                                           string
	probeGen                                                                 uint64
	probePath, probeVersion, lastProbeVersion                                string
	probeSize, probeModTime                                                  int64
	probeCheckedAt                                                           time.Time
	probeResult                                                              InferyardProbe
	serveProbePath, serveProbeVersion                                        string
	serveProbeSize, serveProbeModTime                                        int64
	serveProbeChecked                                                        time.Time
	serveSupported                                                           bool
	updater                                                                  *updateManager
	engineUpdater                                                            *engineUpdateManager
	cliInstallMu, envMu                                                      sync.Mutex
	envState                                                                 EnvironmentState
	envCancel                                                                context.CancelFunc
	envDone                                                                  chan struct{}
	envRunID                                                                 uint64
	envWaitHook                                                              func(uint64)
	envAutoOnce                                                              sync.Once
	envAutoEnabled                                                           bool
	caches                                                                   serviceCaches
	nodes                                                                    *NodeManager
}

func New(ctx context.Context, o Options) (*Service, error) {
	if o.Paths != nil {
		cp := *o.Paths
		o.Paths = &cp
		if err := o.Paths.validate(); err != nil {
			return nil, err
		}
		o.SettingsPath = o.Paths.Settings
	}
	if o.SettingsPath == "" {
		d, e := os.UserConfigDir()
		if e != nil {
			return nil, e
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
		execFn := o.Execute
		o.ExecStream = func(ctx context.Context, onLine func(string), path string, args ...string) (inferyard.Execution, error) {
			out, err := execFn(ctx, path, args...)
			if onLine != nil && len(out.Stderr) > 0 {
				for _, line := range strings.Split(strings.TrimRight(string(out.Stderr), "\r\n"), "\n") {
					onLine(strings.TrimRight(line, "\r"))
				}
			}
			return out, err
		}
	}
	execBase, execStreamBase := o.Execute, o.ExecStream
	serviceCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s := &Service{
		ctx: serviceCtx, cancel: cancel, shutdownDone: make(chan struct{}), queueDone: make(chan struct{}),
		reportSem: make(chan struct{}, 1), settingsPath: o.SettingsPath, workerPool: workerPool,
		execFn: execBase, execStreamFn: execStreamBase,
		probeCachePath: probeCachePath, Bus: NewEventBus(), wake: make(chan struct{}, 1), hostStatePath: o.HostStatePath,
		engineTimeout: o.EngineStartTimeout, services: map[string]*engineEntry{}, orphanedServices: map[string]*orphanEngine{},
		reservedPorts: map[int]bool{}, preparingServices: map[string]preparingService{},
		checks: map[string]engineCheckEntry{}, checkInflight: map[string]bool{}, checkSupported: true,
		checkSem: make(chan struct{}, 2), checkRetry: time.Minute,
	}
	s.updater, s.engineUpdater = newUpdateManager(s, o.Update), newEngineUpdateManager(s, o.EngineUpdate)
	if raw, err := os.ReadFile(o.SettingsPath); err == nil {
		if json.Unmarshal(raw, &s.settings) != nil {
			s.settings = UserSettings{}
			log.Print("settings: invalid JSON or field types; using defaults")
		}
	} else if !os.IsNotExist(err) {
		cancel()
		if workerPool != nil {
			workerPool.Close()
		}
		return nil, err
	}
	s.paths = o.Paths
	if s.paths != nil {
		s.settings = s.paths.bind(s.settings)
		s.registryRootsFn = func(string) []string { return []string{s.paths.Engines} }
	}
	s.identityReader, s.processSignal, s.orphanStopTimeout = o.ProcessStartTicks, o.SignalProcess, o.OrphanStopTimeout
	nodes, err := newNodeManager(s, o.RemoteHub)
	if err != nil {
		cancel()
		if workerPool != nil {
			workerPool.Close()
		}
		return nil, err
	}
	s.nodes = nodes
	s.loadPersistedProbeCache()
	s.detectEngineOwner()
	s.history = RunHistoryResponse{ScannedAt: now(), Batches: []BatchSummary{}, StandaloneRuns: []RunSummary{}}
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

func (s *Service) exec(execCtx context.Context, path string, args ...string) (inferyard.Execution, error) {
	if !s.beginExec() {
		return inferyard.Execution{}, context.Canceled
	}
	defer s.execWG.Done()
	if execCtx == nil {
		execCtx = s.ctx
	}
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
		DownloadSource: NormalizeDownloadSource(u.DownloadSource), DownloadProxy: u.DownloadProxy,
		Theme: NormalizeTheme(u.Theme), Accent: NormalizeAccent(u.Accent), FontSize: NormalizeFontSize(u.FontSize),
		Language: NormalizeLanguage(u.Language), ReasoningMode: NormalizeReasoningMode(u.ReasoningMode),
		MinimizeToTray: u.MinimizeToTray, KeepServicesOnQuit: EffectiveKeepServicesOnQuitValue(u), ReportsRoot: s.reportsRoot(u),
	}}
}

func (s *Service) UpdateSettings(patch map[string]json.RawMessage) (SettingsResponse, *ApiError) {
	s.settingsMu.Lock()
	for k := range patch {
		if !isAllowedSettingKey(k, false) {
			s.settingsMu.Unlock()
			return SettingsResponse{}, Err("invalid_request")
		}
		if s.paths != nil && !isAllowedSettingKey(k, true) {
			s.settingsMu.Unlock()
			return SettingsResponse{}, Conflict("paths_bound")
		}
	}
	u := s.userSettings()
	prevWorkspace := str(workspaceRoot(u))
	prevCLI := str(u.InferyardPath)
	prevSource := NormalizeDownloadSource(u.DownloadSource)
	prevProxy := str(u.DownloadProxy)
	for _, k := range []string{"workspace_root", "inferyard_path"} {
		v, ok := patch[k]
		if !ok {
			continue
		}
		var p *string
		if json.Unmarshal(v, &p) != nil || (p == nil && k != "inferyard_path") || (p != nil && (!filepath.IsAbs(*p) || strings.ContainsRune(*p, 0))) {
			s.settingsMu.Unlock()
			return SettingsResponse{}, Err("invalid_request")
		}
		if k == "workspace_root" {
			u.WorkspaceRoot = p
		} else {
			u.InferyardPath = p
		}
	}
	for _, k := range []string{"extra_models_roots", "download_source", "download_proxy", "theme", "accent", "font_size", "language", "reasoning_mode", "minimize_to_tray", "keep_services_on_quit"} {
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
	netChanged := NormalizeDownloadSource(u.DownloadSource) != prevSource || str(u.DownloadProxy) != prevProxy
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
