package pages

import (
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
	for _, e := range reg.Engines {
		if e.Kind != "local_installation" {
			continue
		}
		chk, ok := checks.Engines[e.Name]
		if !ok || (chk.State != core.EngineCheckEligible && chk.State != core.EngineCheckIneligible) {
			return true
		}
	}
	return false
}

func (s *viewState) runRefreshUI(fn func()) {
	if s.win != nil {
		s.win.Update(fn)
		return
	}
	if s.updateWindow != nil {
		s.updateWindow(fn)
		return
	}
	fn()
}

// bootstrap hydrates fast local state (Readiness, Settings, service snapshot,
// in-memory tasks/downloads/device, and local Registry) so primary views like
// Services, Library, and Settings paint immediately without waiting on
// History/Reports disk scans or progress subprocesses.
func (s *viewState) bootstrap() {
	if s.preview != nil || s.service == nil {
		return
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	if s.ctx == nil || s.ctx.Err() != nil {
		return
	}
	settingsEpoch := s.settingsSequence()
	cliGen := s.service.CLIGeneration()
	cliUpgrade := s.service.CLIUpgradeStatus()
	ready := s.service.Readiness()
	settings := s.service.Settings()
	device, tasks, downloads := s.service.Device(), s.service.RunTasks(), s.service.Downloads()
	sweeps, sweepsSkipped, sweepsErr := s.service.ListSweepsStatus()
	updateState := s.service.UpdateStatus()
	engineUpdateStatus := s.service.EngineUpdateStatus()
	registry := s.service.Registry()
	checks := s.service.EngineChecks()
	svcSnap := s.captureServiceStateSnapshot()
	if s.ctx.Err() != nil {
		return
	}
	probingServe := ready.CLI.Status == "ok"
	eagerVerify := probingServe && s.win != nil && hasUnverifiedLocalEngine(registry, checks)
	svc, ctx := s.service, s.ctx
	s.runRefreshUI(func() {
		if s.ctx != nil && s.ctx.Err() != nil {
			return
		}
		if !s.refreshBatchCurrent(settingsEpoch) || s.loaded {
			return
		}
		if cliGen > s.appliedCLIGen {
			s.appliedCLIGen = cliGen
		}
		s.ready = ready
		s.syncNodeState()
		s.applySettings(settings)
		s.device, s.tasks, s.downloads = device, tasks, downloads
		s.sweepsError = sweepsErr
		s.sweepsPartial = sweepsErr == nil && sweepsSkipped > 0
		if sweepsErr == nil {
			s.sweeps = sweeps
		} else {
			s.sweeps = nil
		}
		s.reconcileLocalPIDs(tasks)
		s.registry = registry
		s.checks = checks
		s.applyServiceStateSnapshot(svcSnap)
		s.applyUpdateState(updateState)
		s.applyCLIUpgradeState(cliUpgrade)
		if engineUpdateStatus.Updates != nil {
			s.engineUpdates = engineUpdateStatus.Updates
		}
		if engineUpdateStatus.State != "" || engineUpdateStatus.Updates != nil {
			s.engineUpdateStatus = engineUpdateStatus
		}
		if s.initDir == "" {
			s.initDir = emptyText(ready.Workspace.Path)
		}
		if eagerVerify {
			s.lastEngineVerification = time.Now()
		}
		s.serveProbing = probingServe
		s.hydrating = true
		s.refreshing = true
		s.loaded = true
	})
	if probingServe && s.win != nil {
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
			s.runRefreshUI(func() {
				if !s.refreshBatchCurrent(settingsEpoch) {
					return
				}
				s.serveSupported = supported
				s.serveProbing = false
			})
		}()
	}
}

func (s *viewState) refresh(full bool) {
	if full {
		s.refreshMask(refreshAll)
		return
	}
	s.refreshMask(refreshCore | refreshProgress)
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
	settingsEpoch := s.settingsSequence()
	cliGen := s.service.CLIGeneration()
	s.runRefreshUI(func() { s.refreshing = true })

	device, tasks, downloads := s.service.Device(), s.service.RunTasks(), s.service.Downloads()
	sweeps, sweepsSkipped, sweepsErr := s.service.ListSweepsStatus()
	s.detailMu.Lock()
	id := s.requestedDetail
	s.detailMu.Unlock()
	var detail *core.RunTaskDetail
	var de *core.ApiError
	if id != "" {
		d, e := s.service.RunDetail(id)
		de = e
		if e == nil {
			detail = &d
		}
	}
	var runProgress *core.RunProgress
	var activeRunDetail *core.RunTaskDetail
	if active := activeRunTask(tasks); active != nil {
		if active.TaskId == id && detail != nil {
			activeRunDetail = detail
			runProgress = detail.Progress
		} else if d, e := s.service.RunDetail(active.TaskId); e == nil {
			activeRunDetail = &d
			runProgress = d.Progress
		}
	}

	settings := s.service.Settings()
	rootsKey := refreshRootsKey(settings.Effective)
	cleanSeq := s.cleanArtifactsSeq.Load()
	if !s.bgRefresh.initialized || s.bgRefresh.rootsKey != rootsKey || s.bgRefresh.cleanSeq != cleanSeq {
		s.bgRefresh = bgRefreshCache{rootsKey: rootsKey, cleanSeq: cleanSeq, initialized: true}
	}
	updateState := s.service.UpdateStatus()
	cliUpgrade := s.service.CLIUpgradeStatus()
	engineUpdateStatus := s.service.EngineUpdateStatus()
	engineUpdates := engineUpdateStatus.Updates
	ready := s.service.Readiness()

	var speedTasks []core.RunTask
	var speedHistoryError *core.ApiError
	var history core.RunHistoryResponse
	var he *core.ApiError
	if mask&refreshHistory != 0 {
		speedTasks, speedHistoryError = s.service.ContextSpeedHistory()
		history, he = s.service.History()
		if he == nil {
			s.bgRefresh.history = history
		} else {
			s.bgRefresh.history = core.RunHistoryResponse{}
		}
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

	effHistory := s.bgRefresh.history
	effReports := s.bgRefresh.reports

	var registry core.Registry
	var modelEvidence map[string]core.ModelEvidenceSummary
	hasEvidence := false
	if mask&refreshRegistry != 0 {
		registry, modelEvidence = s.service.RegistryAndEvidence(effReports, effHistory)
		hasEvidence = true
	} else if (mask&refreshReports != 0 && re == nil) || (mask&refreshHistory != 0 && he == nil) {
		modelEvidence = s.service.ModelBenchmarkEvidenceWith(effReports, effHistory)
		hasEvidence = true
	}

	var progress core.ProgressResponse
	var pe *core.ApiError
	var dashboard dashboardSnapshot
	runActive := activeRunTask(tasks) != nil
	if mask&refreshProgress != 0 && (!runActive || s.bgRefresh.progress == nil) {
		if ready.CLI.Status == "ok" && ready.Workspace.Initialized {
			progress, pe = s.service.ProgressCached(s.ctx)
		}
		if pe == nil {
			s.bgRefresh.progress = progress.Progress
		} else {
			s.bgRefresh.progress = nil
		}
		dashboard = s.readDashboard(progress.Progress)
	} else {
		progress.Progress = s.bgRefresh.progress
		dashboard = s.readDashboard(s.bgRefresh.progress)
	}

	serveSupported := s.service.ServeSupported(s.ctx)
	svcSnap := s.captureServiceStateSnapshot()
	if s.ctx.Err() != nil {
		return
	}
	svc := s.service
	s.runRefreshUI(func() {
		if s.ctx != nil && s.ctx.Err() != nil {
			return
		}
		s.refreshing = false
		batch := refreshBatch{
			epoch: settingsEpoch, cliGen: cliGen, mask: mask, device: device, tasks: tasks, downloads: downloads,
			sweeps: sweeps, sweepsPartial: sweepsErr == nil && sweepsSkipped > 0, sweepsError: sweepsErr,
			speedTasks: speedTasks, speedHistoryError: speedHistoryError, runProgress: runProgress, activeRunDetail: activeRunDetail,
			id: id, detail: detail, detailError: de, settings: settings,
			history: history, reports: reports, unifiedReports: unifiedReports, historyError: he, reportsError: re,
			ready: ready, progress: progress, progressError: pe, dashboard: dashboard, registry: registry,
			updateState: updateState, cliUpgrade: cliUpgrade, serveSupported: serveSupported,
			serviceSnap: svcSnap, hasEvidence: hasEvidence,
			modelEvidence: modelEvidence, reportExclusivities: reportExclusivities,
			engineUpdates: engineUpdates, engineUpdateStatus: engineUpdateStatus,
		}
		if !s.applyRefreshBatch(batch) {
			return
		}
		if mask&refreshEngineVfy == 0 || svc == nil {
			return
		}
		curPage := canonicalPageID(s.selected)
		verifyVisible := curPage == "library" ||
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
	updateState                core.UpdateState
	cliUpgrade                 core.CLIUpgradeState
	serveSupported             bool
	serviceSnap                serviceStateSnapshot
	hasEvidence                bool
	modelEvidence              map[string]core.ModelEvidenceSummary
	reportExclusivities        map[string]string
	engineUpdates              map[string]core.EngineUpdateInfo
	engineUpdateStatus         core.EngineUpdatesStatus
}

func (s *viewState) applyRefreshBatch(b refreshBatch) bool {
	if !s.refreshBatchCurrent(b.epoch) || b.cliGen < s.appliedCLIGen || (s.service != nil && b.cliGen < s.service.CLIGeneration()) {
		return false
	}
	if b.cliGen > s.appliedCLIGen {
		s.appliedCLIGen = b.cliGen
	}
	mask := b.mask
	if b.full && mask == refreshNone {
		mask = refreshAll
	}
	s.device, s.tasks, s.downloads = b.device, b.tasks, b.downloads
	s.sweepsError = b.sweepsError
	s.sweepsPartial = b.sweepsPartial
	if b.sweepsError == nil {
		prevOpened, hadPrevOpened := core.SweepRecord{}, false
		prevLoadErr := s.sweepResult != nil && s.sweepResult.loadError != nil
		if oid := s.openedSweepID(); oid != "" {
			prevOpened, hadPrevOpened = s.findSweepRecord(oid)
		}
		s.sweeps = b.sweeps
		if oid := s.openedSweepID(); oid != "" && s.service != nil && s.preview == nil {
			if rec, found := s.findSweepRecord(oid); !found {
				if loaded, loadErr := s.service.LoadSweep(oid); loadErr != nil {
					s.sweepResultUI().loadError = loadErr
				} else {
					s.sweepResultUI().loadError = nil
					s.upsertSweepRecord(loaded)
				}
			} else {
				s.sweepResultUI().loadError = nil
				if hadPrevOpened {
					preserveSweepQualityBackfill(&rec, prevOpened)
					s.upsertSweepRecord(rec)
				}
				if (prevLoadErr || !hadPrevOpened) && sweepNeedsQualityBackfill(rec) {
					if loaded, loadErr := s.service.LoadSweep(oid); loadErr == nil {
						s.upsertSweepRecord(loaded)
					}
				}
			}
		}
	} else {
		s.sweeps = nil
	}
	s.reconcileLocalPIDs(b.tasks)
	prevActiveID := ""
	if s.activeRunDetail != nil {
		prevActiveID = s.activeRunDetail.Task.TaskId
	}
	s.runProgress = b.runProgress
	s.activeRunDetail = b.activeRunDetail
	if s.detailID == "" {
		if b.activeRunDetail != nil && b.activeRunDetail.Task.TaskId != prevActiveID {
			s.resetDetailViewState()
			s.viewedDetailTaskID = b.activeRunDetail.Task.TaskId
		} else if b.activeRunDetail == nil && prevActiveID != "" {
			s.resetDetailViewState()
			s.viewedDetailTaskID = ""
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
			s.reports = b.reports
			s.nodes.unifiedReports = b.unifiedReports
			s.nodes.reportsLoaded = true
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
		prevEnginePath := s.selectedEnginePath()
		prevModelPath := s.selectedModelPath()
		s.registry = b.registry
		if !s.applyPendingPolystrataSelection(prevEngineName, prevModelName) {
			s.reconcileSelectedEngine(prevEnginePath)
			s.reconcileSelectedModel(prevModelPath)
			if s.engine == "" {
				s.model = ""
			}
		}
	}
	if b.engineUpdates != nil {
		s.engineUpdates = b.engineUpdates
	}
	if b.engineUpdateStatus.State != "" || b.engineUpdateStatus.Updates != nil {
		s.engineUpdateStatus = b.engineUpdateStatus
	}
	s.ready = b.ready
	s.syncNodeState()
	if mask&refreshProgress != 0 {
		s.progress = b.progress.Progress
		s.applyDashboard(b.dashboard, b.progressError)
	} else if s.progress != nil && b.dashboard.failure == nil {
		s.startup, s.bindingStale = b.dashboard.startup, b.dashboard.stale
	}
	if s.service != nil {
		s.checks = s.service.EngineChecks()
	}
	s.serveSupported = b.serveSupported
	s.serveProbing = false
	s.applyServiceStateSnapshot(b.serviceSnap)
	s.applyUpdateState(b.updateState)
	s.applyCLIUpgradeState(b.cliUpgrade)
	if mask&(refreshHistory|refreshReports) == (refreshHistory | refreshReports) {
		s.hydrating = false
	}
	s.loaded = true
	cliKey := emptyText(b.ready.CLI.Path) + "|" + emptyText(b.ready.CLI.Version) + "|" + b.ready.CLI.Status
	if cliKey != s.discoveryCLI {
		s.discoveryCLI, s.discoveryLoaded = cliKey, false
	}
	if s.service != nil && !s.discoveryLoaded && !s.discovering {
		s.refreshDiscovery()
	}
	return true
}
