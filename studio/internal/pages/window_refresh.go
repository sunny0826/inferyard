package pages

import (
	"slices"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

type bgRefreshCache struct {
	rootsKey    string
	cleanSeq    uint64
	initialized bool
	history     core.RunHistoryResponse
	reports     []core.ReportSummary
	progress    *inferyard.WorkspaceProgress
}

func refreshRootsKey(eff core.EffectiveSettings) string {
	return emptyText(eff.WorkspaceRoot) + "|" + emptyText(eff.ResultsRoot) + "|" + emptyText(eff.ReportsRoot)
}

func hasUnverifiedLocalEngine(reg core.Registry, checks core.EngineCheckOverview) bool {
	return slices.ContainsFunc(reg.Engines, func(e core.EngineAsset) bool {
		if e.Kind != "local_installation" {
			return false
		}
		chk, ok := checks.Engines[e.Name]
		return !ok || (chk.State != core.EngineCheckEligible && chk.State != core.EngineCheckIneligible)
	})
}

func (s *viewState) applyEngineUpdateStatus(updates map[string]core.EngineUpdateInfo, status core.EngineUpdatesStatus) {
	if updates != nil {
		s.engineUpdates = updates
	}
	if status.State != "" || status.Updates != nil {
		s.engineUpdateStatus = status
	}
}

func (s *viewState) bootstrap() {
	if s.preview != nil || s.service == nil {
		return
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	if s.ctx == nil || s.ctx.Err() != nil {
		return
	}
	settingsEpoch, cliGen, envState := s.settingsSequence(), s.service.CLIGeneration(), s.service.EnvironmentStatus()
	ready, settings := s.service.Readiness(), s.service.Settings()
	device, tasks, downloads := s.service.Device(), s.service.RunTasks(), s.service.Downloads()
	sweeps, sweepsSkipped, sweepsErr := s.service.ListSweepsStatus()
	updateState, engineUpdateStatus := s.service.UpdateStatus(), s.service.EngineUpdateStatus()
	registry, checks, svcSnap := s.service.Registry(), s.service.EngineChecks(), s.captureServiceStateSnapshot()
	selNode, selGen := s.selectionForRead()
	nodeSnap := s.captureNodeStateSnapshotFor(false, selNode, selGen)
	rtSync := s.captureRuntimeReadLocked(selNode, selGen)
	chatSnap := s.service.ChatSnapshot()
	if s.ctx.Err() != nil {
		return
	}
	probingServe := ready.CLI.Status == "ok"
	eagerVerify := probingServe && s.win != nil && hasUnverifiedLocalEngine(registry, checks)
	s.updateView(func() {
		if (s.ctx != nil && s.ctx.Err() != nil) || !s.refreshBatchCurrent(settingsEpoch) || s.loaded {
			return
		}
		s.appliedCLIGen = max(s.appliedCLIGen, cliGen)
		s.ready = ready
		s.applyNodeStateSnapshot(nodeSnap)
		s.ensureNodeSwitchRuntimeHook()
		s.applyRuntimeReadCommit(rtSync)
		s.applySettings(settings)
		s.device, s.tasks, s.downloads = device, tasks, downloads
		s.sweepsError, s.sweepsPartial = sweepsErr, sweepsErr == nil && sweepsSkipped > 0
		s.sweeps = pick[[]core.SweepRecord](sweepsErr == nil, sweeps, nil)
		s.reconcileLocalPIDs(tasks)
		s.registry, s.checks = registry, checks
		s.applyServiceStateSnapshot(svcSnap)
		s.applyChatSnapshot(chatSnap)
		s.applyUpdateState(updateState)
		s.applyEnvironmentState(envState)
		s.applyEngineUpdateStatus(engineUpdateStatus.Updates, engineUpdateStatus)
		if s.initDir == "" {
			s.initDir = emptyText(ready.Workspace.Path)
		}
		if eagerVerify {
			s.lastEngineVerification = time.Now()
		}
		s.serveProbing, s.hydrating, s.refreshing, s.loaded = probingServe, true, true, true
	})
	if probingServe && s.win != nil {
		s.startBootstrapProbes(settingsEpoch, eagerVerify)
	}
}

func (s *viewState) startBootstrapProbes(settingsEpoch uint64, eagerVerify bool) {
	svc, ctx := s.service, s.ctx
	if eagerVerify {
		go svc.VerifyEngines()
	}
	go func() {
		if ctx.Err() != nil {
			return
		}
		supported := svc.ServeSupported(ctx)
		if ctx.Err() != nil {
			return
		}
		s.updateView(func() {
			if s.refreshBatchCurrent(settingsEpoch) {
				s.serveSupported, s.serveProbing = supported, false
			}
		})
	}()
}

func (s *viewState) refresh(full bool) {
	s.refreshMask(pick(full, refreshAll, refreshCore|refreshProgress))
}

func (s *viewState) refreshMask(mask refreshMask) {
	if s.preview != nil || s.service == nil || mask == refreshNone {
		return
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	if s.ctx == nil || s.ctx.Err() != nil {
		return
	}
	selNode, selGen := s.selectionForRead()
	batch := refreshBatch{
		epoch:         s.settingsSequence(),
		cliGen:        s.service.CLIGeneration(),
		mask:          mask,
		hasChecks:     true,
		selectionNode: selNode,
		selectionGen:  selGen,
	}
	s.updateView(func() { s.refreshing = true })
	s.collectRefreshCoreAndDetails(&batch)
	s.collectRefreshSettingsAndStatus(&batch)
	s.collectRefreshHistory(&batch)
	s.collectRefreshReports(&batch)
	s.collectRefreshRegistryEvidence(&batch)
	s.collectRefreshProgressAndRuntime(&batch)
	if s.ctx.Err() != nil {
		return
	}
	svc := s.service
	s.updateView(func() { s.commitRefreshBatch(batch, svc) })
}

func (s *viewState) benchmarkNeedsEngineVerify() bool {
	if s.task.stage == "prepare_candidate" {
		return true
	}
	if s.progress == nil || s.progress.DefaultScopeComplete {
		return false
	}
	return s.progress.NextAction == "prepare_candidate" ||
		(s.progress.NextAction == "device_check" && s.skipsLegacyDevicePreflight())
}

type refreshBatch struct {
	epoch                      uint64
	cliGen                     uint64
	full                       bool
	mask                       refreshMask
	device                     core.DeviceResponse
	tasks                      []core.RunTask
	downloads                  []core.DownloadTask
	sweeps                     []core.SweepRecord
	sweepsPartial              bool
	sweepsError                *core.ApiError
	openedSweepID              string
	openedSweep                core.SweepRecord
	openedSweepErr             *core.ApiError
	openedSweepFetched         bool
	speedTasks                 []core.RunTask
	speedHistoryError          *core.ApiError
	runProgress                *core.RunProgress
	activeRunDetail            *core.RunTaskDetail
	id                         string
	detail                     *core.RunTaskDetail
	detailError                *core.ApiError
	settings                   core.SettingsResponse
	history                    core.RunHistoryResponse
	reports                    []core.ReportSummary
	unifiedReports             []core.UnifiedReportSummary
	historyError, reportsError *core.ApiError
	ready                      core.Readiness
	progress                   core.ProgressResponse
	progressError              *core.ApiError
	dashboard                  dashboardSnapshot
	registry                   core.Registry
	checks                     core.EngineCheckOverview
	hasChecks                  bool
	nodeSnap                   nodeStateSnapshot
	runtimeRead                runtimeReadCommit
	selectionNode              string
	selectionGen               uint64
	updateState                core.UpdateState
	envState                   core.EnvironmentState
	serveSupported             bool
	serviceSnap                serviceStateSnapshot
	hasEvidence                bool
	modelEvidence              map[string]core.ModelEvidenceSummary
	reportExclusivities        map[string]string
	engineUpdates              map[string]core.EngineUpdateInfo
	engineUpdateStatus         core.EngineUpdatesStatus
}

func (s *viewState) reconcileOpenedSweeps(b refreshBatch) {
	prevOpened, hadPrevOpened := core.SweepRecord{}, false
	prevLoadErr := s.sweepResult != nil && s.sweepResult.loadError != nil
	oid := s.openedSweepID()
	if oid != "" {
		prevOpened, hadPrevOpened = s.findSweepRecord(oid)
	}
	s.sweeps = b.sweeps
	if oid == "" || s.service == nil || s.preview != nil {
		return
	}
	applyLoaded := func(loaded core.SweepRecord, loadErr *core.ApiError, setError bool) {
		if loadErr != nil {
			if setError {
				s.sweepResultUI().loadError = loadErr
			}
			return
		}
		if setError {
			s.sweepResultUI().loadError = nil
		}
		s.upsertSweepRecord(loaded)
	}
	loadOpened := func(setError bool) {
		if b.openedSweepFetched && b.openedSweepID == oid {
			applyLoaded(b.openedSweep, b.openedSweepErr, setError)
			return
		}
		if s.win == nil && s.updateWindow == nil {
			loaded, loadErr := s.service.LoadSweep(oid)
			applyLoaded(loaded, loadErr, setError)
			return
		}
		svc, targetID := s.service, oid
		go func() {
			loaded, loadErr := svc.LoadSweep(targetID)
			s.updateViewIfActive(func() {
				if s.openedSweepID() != targetID {
					return
				}
				applyLoaded(loaded, loadErr, setError)
			})
		}()
	}
	rec, found := s.findSweepRecord(oid)
	if !found {
		loadOpened(true)
		return
	}
	s.sweepResultUI().loadError = nil
	if hadPrevOpened {
		preserveSweepQualityBackfill(&rec, prevOpened)
		s.upsertSweepRecord(rec)
	}
	if (prevLoadErr || !hadPrevOpened) && sweepNeedsQualityBackfill(rec) {
		loadOpened(false)
	}
}

func (s *viewState) applyRefreshBatch(b refreshBatch) bool {
	if !s.refreshBatchCurrent(b.epoch) || b.cliGen < s.appliedCLIGen || (s.service != nil && b.cliGen < s.service.CLIGeneration()) {
		return false
	}
	s.appliedCLIGen = max(s.appliedCLIGen, b.cliGen)
	mask := pick(b.full && b.mask == refreshNone, refreshAll, b.mask)
	s.applyRefreshCoreAndDetail(b)
	s.applySettings(b.settings)
	s.applyRefreshHistoryAndReports(b, mask)
	if mask&refreshRegistry != 0 {
		s.applyRefreshRegistry(b)
	}
	s.applyRefreshNodeAndProgress(b, mask)
	if mask&(refreshHistory|refreshReports) == (refreshHistory | refreshReports) {
		s.hydrating = false
	}
	s.loaded = true
	s.syncDiscoveryForReadyCLI(b.ready)
	return true
}
