package core

import (
	"context"
	"inferyard/studio/internal/inferyard"
	"os"
	"sync"
	"time"
)

// Domain state components embedded in Service.
//
// Lock ordering invariants:
//   - Outer serialization locks (settingsMu, cliInstallMu, probeExecMu,
//     serveProbeExecMu, progressExecMu, exclusivityMu, presetsMu) may call into
//     Service methods that acquire mu, checkMu, probeMu, or caches.mu, but must
//     never be acquired while holding mu.
//   - mu is the primary runtime coordination lock guarding serviceLifecycle
//     flags (closing, updateApplying), settingsState.settings, engineRuntime
//     mutable maps/entries, sweepRuntime coordination fields, workspaceRuntime
//     mutable state, and execRuntime.execClosed.
//   - checkMu, probeMu, envMu, execMu, and caches.mu are leaf or narrow-scope
//     locks that guard only their owning domain struct and never acquire
//     settingsMu or outer serialization locks.
//   - sweepIOMu serializes on-disk sweep.json reads/writes independently of mu.

// serviceLifecycle owns Service context cancellation and ordered shutdown coordination.
// closing, updateApplying, and shutdownErr are guarded by Service.mu;
// shutdownOnce/shutdownDone/queueDone coordinate single-execution teardown.
type serviceLifecycle struct {
	ctx            context.Context
	cancel         context.CancelFunc
	closing        bool
	updateApplying bool
	shutdownErr    error
	shutdownOnce   sync.Once
	shutdownDone   chan struct{}
	queueDone      chan struct{}
}

// settingsState owns persisted user settings.
// settingsMu serializes patch/save operations (acquired before Service.mu);
// settings is read/written under Service.mu; settingsPath is immutable after New.
type settingsState struct {
	settingsMu   sync.Mutex
	settings     UserSettings
	settingsPath string
}

// engineRuntime owns local engine, managed standalone services, orphan records,
// port reservations, exit notices, and process lifecycle hooks/timings.
// Mutable runtime maps/entries (orphan, engine, services, orphanedServices,
// reservedPorts, preparingServices, exitNotices, exitNoticesLoaded,
// keepServicesOnShutdown) are guarded by Service.mu.
// Configuration hooks/intervals (identityReader, processSignal, engineTimeout,
// orphanStopTimeout, adoptPollInterval, runtimeMemInterval) are set during New
// or test setup prior to concurrent use.
type engineRuntime struct {
	orphan                 *orphanEngine
	engine                 *engineEntry
	services               map[string]*engineEntry
	orphanedServices       map[string]*orphanEngine
	reservedPorts          map[int]bool
	preparingServices      map[string]preparingService
	startingEngineDone     chan struct{}
	startingServices       map[string]chan struct{}
	exitNotices            []ServiceExitNotice
	exitNoticesLoaded      bool
	keepServicesOnShutdown *bool
	engineTimeout          time.Duration
	orphanStopTimeout      time.Duration
	adoptPollInterval      time.Duration
	runtimeMemInterval     time.Duration
	identityReader         func(int64) (int64, error)
	processSignal          func(int64, os.Signal) error
}

func newEngineRuntime(o Options) engineRuntime {
	return engineRuntime{
		services:          map[string]*engineEntry{},
		orphanedServices:  map[string]*orphanEngine{},
		reservedPorts:     map[int]bool{},
		preparingServices: map[string]preparingService{},
		startingServices:  map[string]chan struct{}{},
		engineTimeout:     o.EngineStartTimeout,
		orphanStopTimeout: o.OrphanStopTimeout,
		identityReader:    o.ProcessStartTicks,
		processSignal:     o.SignalProcess,
	}
}

// engineCheckState owns local engine eligibility verification state.
// All fields except checkSem (bounded concurrency semaphore) and checkRetry
// (retry cooldown) are guarded by checkMu.
type engineCheckState struct {
	checkMu         sync.Mutex
	checks          map[string]engineCheckEntry
	checkInflight   map[string]bool
	checkNames      []engineCheckTarget
	checkCLI        string
	checkGeneration uint64
	checkSupported  bool
	checkSem        chan struct{}
	checkRetry      time.Duration
}

func newEngineCheckState() engineCheckState {
	return engineCheckState{
		checks:         map[string]engineCheckEntry{},
		checkInflight:  map[string]bool{},
		checkSupported: true,
		checkSem:       make(chan struct{}, 2),
		checkRetry:     time.Minute,
	}
}

// cliProbeState owns InferYard CLI version/serve-capability probe caching and
// single-flight probe execution locks.
// Cached metadata (probeGen, probe*, serveProbe*, serveSupported) is guarded by
// probeMu; probeExecMu/serveProbeExecMu/progressExecMu serialize subprocess
// probes; probeCacheDiskMu serializes on-disk probe cache writes.
type cliProbeState struct {
	probeMu           sync.Mutex
	probeExecMu       sync.Mutex
	serveProbeExecMu  sync.Mutex
	probeCacheDiskMu  sync.Mutex
	progressExecMu    sync.Mutex
	probeCachePath    string
	probeGen          uint64
	probePath         string
	probeVersion      string
	lastProbeVersion  string
	probeSize         int64
	probeModTime      int64
	probeCheckedAt    time.Time
	probeResult       InferyardProbe
	serveProbePath    string
	serveProbeVersion string
	serveProbeSize    int64
	serveProbeModTime int64
	serveProbeChecked time.Time
	serveSupported    bool
}

// envSetupState owns local environment provisioning and direct CLI installation state.
// cliInstallMu serializes uv/CLI installation; envMu guards envState, envCancel,
// envDone, envRunID, envWaitHook, and envAutoEnabled; envAutoOnce ensures single
// automatic bootstrap trigger.
type envSetupState struct {
	cliInstallMu   sync.Mutex
	envMu          sync.Mutex
	envState       EnvironmentState
	envCancel      context.CancelFunc
	envDone        chan struct{}
	envRunID       uint64
	envWaitHook    func(uint64)
	envAutoOnce    sync.Once
	envAutoEnabled bool
}

// sweepRuntime owns active Config Sweep execution coordination and sweep store I/O locking.
// activeSweep, activeSweepNode, sweepCancel, sweepUserCancelled, sweepDone, and
// sweepTarget are guarded by Service.mu; sweepIOMu guards sweep.json filesystem I/O.
type sweepRuntime struct {
	sweepIOMu          sync.RWMutex
	activeSweep        string
	activeSweepNode    string
	sweepCancel        context.CancelFunc
	sweepUserCancelled bool
	sweepDone          chan struct{}
	sweepTarget        sweepTarget
}

// workspaceRuntime owns local workspace snapshots, active run/download queues,
// preset/exclusivity persistence locks, and report creation concurrency gating.
// device/deviceGeneration/assets/assetsGen/history/rebuilding/runs/downloads/
// deletingAssets are guarded by Service.mu; wake signals the run queue goroutine;
// reportSem caps concurrent report builds; exclusivityMu and presetsMu serialize
// their respective sidecar files; hostStatePath is immutable after New.
type workspaceRuntime struct {
	device           DeviceResponse
	deviceGeneration uint64
	assets           AssetsState
	assetsGen        uint64
	history          RunHistoryResponse
	rebuilding       bool
	runs             []*runEntry
	downloads        []*downloadEntry
	deletingAssets            int
	batchDeleteRefreshDepth   int
	batchDeleteRefreshPending bool
	batchDeletePublishUpdates bool
	wake             chan struct{}
	hostStatePath    string
	exclusivityMu    sync.Mutex
	reportSem        chan struct{}
	presetsMu        sync.Mutex
}

func newWorkspaceRuntime(hostStatePath string) workspaceRuntime {
	return workspaceRuntime{
		history:       RunHistoryResponse{ScannedAt: now(), Batches: []BatchSummary{}, StandaloneRuns: []RunSummary{}},
		wake:          make(chan struct{}, 1),
		hostStatePath: hostStatePath,
		reportSem:     make(chan struct{}, 1),
	}
}

// execRuntime owns CLI subprocess execution hooks, worker pool, and shutdown waitgroups.
// execFn, execStreamFn, and registryRootsFn are guarded by execMu; execClosed is
// guarded by Service.mu alongside execWG.Add(1); speedPreparing and postSetupWG
// track in-flight async work drained during beginShutdown.
type execRuntime struct {
	execMu          sync.RWMutex
	execFn          Executor
	execStreamFn    func(context.Context, func(string), string, ...string) (inferyard.Execution, error)
	registryRootsFn func(string) []string
	workerPool      *inferyard.WorkerPool
	execClosed      bool
	execWG          sync.WaitGroup
	speedPreparing  sync.WaitGroup
	postSetupWG     sync.WaitGroup
}
