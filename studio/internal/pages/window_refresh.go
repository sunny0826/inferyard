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
	nodeSnap := s.captureNodeStateSnapshot(false)
	rtSync := s.captureRuntimeReadLocked(nodeSnap.activeID)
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
	settingsEpoch, cliGen := s.settingsSequence(), s.service.CLIGeneration()
	s.updateView(func() { s.refreshing = true })

	device, tasks, downloads := s.service.Device(), s.service.RunTasks(), s.service.Downloads()
	sweeps, sweepsSkipped, sweepsErr := s.service.ListSweepsStatus()
	s.detailMu.Lock()
	id, oid := s.requestedDetail, s.requestedSweepID
	s.detailMu.Unlock()
	var openedSweep core.SweepRecord
	var openedSweepErr *core.ApiError
	openedSweepFetched := false
	if sweepsErr == nil && oid != "" {
		foundIdx := slices.IndexFunc(sweeps, func(rec core.SweepRecord) bool { return rec.ID == oid })
		if foundIdx < 0 || sweepNeedsQualityBackfill(sweeps[foundIdx]) {
			openedSweep, openedSweepErr = s.service.LoadSweep(oid)
			openedSweepFetched = true
		}
	}
	var detail *core.RunTaskDetail
	var de *core.ApiError
	if id != "" {
		if d, e := s.service.RunDetail(id); e == nil {
			detail = &d
		} else {
			de = e
		}
	}
	var runProgress *core.RunProgress
	var activeRunDetail *core.RunTaskDetail
	if active := activeRunTask(tasks); active != nil {
		if active.TaskId == id && detail != nil {
			activeRunDetail, runProgress = detail, detail.Progress
		} else if d, e := s.service.RunDetail(active.TaskId); e == nil {
			activeRunDetail, runProgress = &d, d.Progress
		}
	}

	settings := s.service.Settings()
	rootsKey, cleanSeq := refreshRootsKey(settings.Effective), s.cleanArtifactsSeq.Load()
	if !s.bgRefresh.initialized || s.bgRefresh.rootsKey != rootsKey || s.bgRefresh.cleanSeq != cleanSeq {
		s.bgRefresh = bgRefreshCache{rootsKey: rootsKey, cleanSeq: cleanSeq, initialized: true}
	}
	updateState, envState := s.service.UpdateStatus(), s.service.EnvironmentStatus()
	engineUpdateStatus, ready := s.service.EngineUpdateStatus(), s.service.Readiness()

	var speedTasks []core.RunTask
	var speedHistoryError, he *core.ApiError
	var history core.RunHistoryResponse
	if mask&refreshHistory != 0 {
		speedTasks, speedHistoryError = s.service.ContextSpeedHistory()
		history, he = s.service.History()
		s.bgRefresh.history = pick(he == nil, history, core.RunHistoryResponse{})
	}

	var reports []core.ReportSummary
	var unifiedReports []core.UnifiedReportSummary
	var re *core.ApiError
	var reportExclusivities map[string]string
	if mask&refreshReports != 0 {
		unifiedReports, re = s.service.AllReports()
		reports = localReportSummaries(unifiedReports)
		if re == nil {
			s.bgRefresh.reports = reports
			reportExclusivities = s.service.ReportExclusivities(reports)
		} else {
			s.bgRefresh.reports = nil
		}
	}

	effHistory, effReports := s.bgRefresh.history, s.bgRefresh.reports
	var registry core.Registry
	var modelEvidence map[string]core.ModelEvidenceSummary
	hasEvidence := false
	if mask&refreshRegistry != 0 {
		registry, modelEvidence = s.service.RegistryAndEvidence(effReports, effHistory)
		hasEvidence = true
	} else if (mask&refreshReports != 0 && re == nil) || (mask&refreshHistory != 0 && he == nil) {
		modelEvidence, hasEvidence = s.service.ModelBenchmarkEvidenceWith(effReports, effHistory), true
	}

	var progress core.ProgressResponse
	var pe *core.ApiError
	if mask&refreshProgress != 0 && (activeRunTask(tasks) == nil || s.bgRefresh.progress == nil) {
		if ready.CLI.Status == "ok" && ready.Workspace.Initialized {
			progress, pe = s.service.ProgressCached(s.ctx)
		}
		s.bgRefresh.progress = pick[*inferyard.WorkspaceProgress](pe == nil, progress.Progress, nil)
	} else {
		progress.Progress = s.bgRefresh.progress
	}
	dashboard := s.readDashboard(progress.Progress)

	serveSupported, svcSnap := s.service.ServeSupported(s.ctx), s.captureServiceStateSnapshot()
	nodeSnap, checks := s.captureNodeStateSnapshot(false), s.service.EngineChecks()
	rtSync := s.captureRuntimeReadLocked(nodeSnap.activeID)
	if s.ctx.Err() != nil {
		return
	}
	svc := s.service
	s.updateView(func() {
		if s.ctx != nil && s.ctx.Err() != nil {
			return
		}
		s.refreshing = false
		batch := refreshBatch{
			epoch: settingsEpoch, cliGen: cliGen, mask: mask, device: device, tasks: tasks, downloads: downloads,
			sweeps: sweeps, sweepsPartial: sweepsErr == nil && sweepsSkipped > 0, sweepsError: sweepsErr,
			openedSweepID: oid, openedSweep: openedSweep, openedSweepErr: openedSweepErr, openedSweepFetched: openedSweepFetched,
			speedTasks: speedTasks, speedHistoryError: speedHistoryError, runProgress: runProgress, activeRunDetail: activeRunDetail,
			id: id, detail: detail, detailError: de, settings: settings,
			history: history, reports: reports, unifiedReports: unifiedReports, historyError: he, reportsError: re,
			ready: ready, progress: progress, progressError: pe, dashboard: dashboard, registry: registry,
			checks: checks, hasChecks: true, nodeSnap: nodeSnap, runtimeRead: rtSync,
			updateState: updateState, envState: envState, serveSupported: serveSupported,
			serviceSnap: svcSnap, hasEvidence: hasEvidence, modelEvidence: modelEvidence,
			reportExclusivities: reportExclusivities, engineUpdates: engineUpdateStatus.Updates, engineUpdateStatus: engineUpdateStatus,
		}
		if !s.applyRefreshBatch(batch) || mask&refreshEngineVfy == 0 || svc == nil {
			return
		}
		curPage := canonicalPageID(s.selected)
		verifyVisible := curPage == "overview" || curPage == "models" || curPage == "engines" ||
			(curPage == "services" && (s.serviceParams.open || s.standalone.drawerOpen || hasUnverifiedLocalEngine(s.registry, s.checks))) ||
			(curPage == "benchmarks" && s.benchmarkNeedsEngineVerify())
		if s.shouldVerifyEngines(mask == refreshAll, verifyVisible, time.Now()) {
			go svc.VerifyEngines()
		}
	})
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
	s.device, s.tasks, s.downloads = b.device, b.tasks, b.downloads
	s.sweepsError, s.sweepsPartial = b.sweepsError, b.sweepsPartial
	if b.sweepsError == nil {
		s.reconcileOpenedSweeps(b)
	} else {
		s.sweeps = nil
	}
	s.reconcileLocalPIDs(b.tasks)
	prevActiveID := ""
	if s.activeRunDetail != nil {
		prevActiveID = s.activeRunDetail.Task.TaskId
	}
	s.runProgress, s.activeRunDetail = b.runProgress, b.activeRunDetail
	if s.detailID == "" {
		nextActiveID := ""
		if b.activeRunDetail != nil {
			nextActiveID = b.activeRunDetail.Task.TaskId
		}
		if nextActiveID != prevActiveID {
			s.resetDetailViewState()
			s.viewedDetailTaskID = nextActiveID
		}
	}
	if s.detailID == b.id {
		if b.detailError == nil {
			s.detail = b.detail
		}
		s.detailError = b.detailError
	}
	s.applySettings(b.settings)
	if mask&refreshHistory != 0 {
		if b.speedHistoryError == nil {
			s.syncSpeedTasks(b.speedTasks)
		}
		if b.historyError == nil {
			s.history = b.history
		}
		s.historyError = b.historyError
	} else {
		s.syncLiveSpeedCurrent(b.tasks)
	}
	if mask&refreshReports != 0 {
		if b.reportsError == nil {
			s.reports, s.nodes.unifiedReports, s.nodes.reportsLoaded = b.reports, b.unifiedReports, true
		}
		s.reportsError = b.reportsError
		if b.reportExclusivities != nil {
			s.reportExclusivities = b.reportExclusivities
		}
	}
	if (b.hasEvidence || b.full) && b.modelEvidence != nil {
		s.modelEvidence = b.modelEvidence
	}
	if mask&refreshRegistry != 0 {
		prevEngineName, prevModelName := s.engine, s.model
		prevEnginePath, prevModelPath := s.selectedEnginePath(), s.selectedModelPath()
		s.registry = b.registry
		if !s.applyPendingPolystrataSelection(prevEngineName, prevModelName) {
			s.reconcileSelectedEngine(prevEnginePath)
			s.reconcileSelectedModel(prevModelPath)
			if s.engine == "" {
				s.model = ""
			}
		}
	}
	s.applyEngineUpdateStatus(b.engineUpdates, b.engineUpdateStatus)
	s.ready = b.ready
	if b.nodeSnap.valid {
		s.applyNodeStateSnapshot(b.nodeSnap)
	} else if s.win == nil && s.updateWindow == nil {
		s.syncNodeState()
	}
	s.ensureNodeSwitchRuntimeHook()
	s.applyRuntimeReadCommit(b.runtimeRead)
	if mask&refreshProgress != 0 {
		s.progress = b.progress.Progress
		s.applyDashboard(b.dashboard, b.progressError)
	} else if s.progress != nil && b.dashboard.failure == nil {
		s.startup, s.bindingStale = b.dashboard.startup, b.dashboard.stale
	}
	if b.hasChecks {
		s.checks = b.checks
	} else if s.service != nil && s.win == nil && s.updateWindow == nil {
		s.checks = s.service.EngineChecks()
	}
	s.serveSupported, s.serveProbing = b.serveSupported, false
	s.applyServiceStateSnapshot(b.serviceSnap)
	s.applyUpdateState(b.updateState)
	s.applyEnvironmentState(b.envState)
	if mask&(refreshHistory|refreshReports) == (refreshHistory | refreshReports) {
		s.hydrating = false
	}
	s.loaded = true
	if cliKey := emptyText(b.ready.CLI.Path) + "|" + emptyText(b.ready.CLI.Version) + "|" + b.ready.CLI.Status; cliKey != s.discoveryCLI {
		s.discoveryCLI, s.discoveryLoaded = cliKey, false
	}
	if s.service != nil && !s.discoveryLoaded && !s.discovering {
		s.refreshDiscovery()
	}
	return true
}
