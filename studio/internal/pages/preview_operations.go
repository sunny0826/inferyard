//go:build ui_debug && !release

package pages

import (
	"encoding/json"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func (p *previewSession) dispatch(intent previewIntent) {
	intent.previewIntent()
	s := p.state
	s.failure, p.noticeKey = nil, ""
	switch op := intent.(type) {
	case previewManagedEngine:
		p.startService(false, op.candidate)
	case previewStandaloneStart:
		p.startPreviewStandalone(op)
	case previewSaveServicePreset:
		p.savePreviewServicePreset(op.preset)
	case previewDeleteServicePreset:
		s.removeRecentPresetsForNodeLocal(op.nodeID, []core.ServicePresetKey{op.key})
	case previewPruneServicePresets:
		s.removeRecentPresetsForNodeLocal(op.nodeID, op.keys)
	case previewDismissExitNotice:
		s.removeExitedNotice(op.id)
	case previewStopManagedService:
		p.stopPreviewServices(op.serviceID, false, op.after)
	case previewTestServiceEndpoint:
		p.testPreviewServiceEndpoint(op)
	case previewStopEngineThen:
		p.stopPreviewServices("", true, op.after)
	case previewSpeedStart:
		p.startSpeed(op)
	case previewSpeedCancel:
		p.cancelSpeed(nil)
	case previewSpeedRead:
		p.readSpeed(op.id)
	case previewBenchmark:
		p.beginBenchmark(op)
	case previewDownload:
		p.startDownload(op)
	case previewPolystrataSetup:
		p.startPolystrataSetup(op.req)
	case previewStrataSetup:
		p.startStrataSetup(op.req)
	case previewPolystrataModel:
		p.startPolystrataModel(op.req)
	case previewCancelDownload:
		p.cancelDownload(op.id)
	case previewRetryDownload:
		p.retryDownload(op.id)
	case previewBrowsePath:
		p.browse(op.key)
	case previewSettings:
		p.saveSettings(op.patch)
	case previewCleanWorkspaceArtifacts:
		s.clearCleanedWorkspaceState()
		s.enqueueStatusToast(l10n.TR("settings.workspace.cleanup.done"))
	case previewInstallation:
		p.installation(op)
	case previewLocalBinding:
		p.bindLocal(op)
	case previewCreateReport:
		p.createReportLater(op.paths)
	case previewStartRun:
		s.resumeSource = nil
		p.beginBenchmark(previewBenchmark{model: s.model, engine: s.engine, bundles: []string{op.bundle}, resumePath: op.resumePath})
	case previewCancelRun:
		p.cancelRun(op.id)
	case previewUpdateCheck:
		p.checkUpdate()
	case previewUpdateStart:
		p.startUpdateDownload(true)
	case previewUpdateCancel:
		p.cancelUpdate()
	case previewUpdateApply:
		p.applyUpdate(op.confirmStopWorkloads)
	case previewUpdateRetry:
		p.retryUpdate()
	case previewStep:
		p.dispatchStep(op)
	default:
		p.showNotice()
	}
}

func (p *previewSession) retryDownload(id string) {
	for _, task := range p.state.downloads {
		if task.TaskId != id || (task.State != "failed" && task.State != "cancelled") {
			continue
		}
		if p.state.downloadRetryActive(task) {
			return
		}
		if task.Kind == "polystrata" {
			if saved, ok := p.polystrataReqs[task.TaskId]; ok {
				p.startPolystrataSetup(saved)
			} else {
				p.startPolystrataSetup(previewPolystrataRequestFromTask(task, core.PolystrataSetupRequest{ModelSource: p.state.ensureDownloadsUI().polystrataModelSource}))
			}
			return
		}
		if task.Kind == "polystrata_model" {
			if saved, ok := p.polystrataModelReqs[task.TaskId]; ok {
				p.startPolystrataModel(saved)
			} else {
				p.startPolystrataModel(previewPolystrataModelRequestFromTask(task, p.state.ensureDownloadsUI().modelSource))
			}
			return
		}
		op := previewDownload{kind: task.Kind, source: task.SourceUrl, name: task.OutName}
		if task.RequestedSourceUrl != "" {
			op.kind = "engine_install"
			if fam, ver, ok := strings.Cut(task.DisplayName, " · "); ok {
				op.family, op.version = fam, ver
			}
			if ids := strings.Split(task.RequestedSourceUrl, ":"); len(ids) == 3 {
				op.releaseID, op.buildID = ids[1], ids[2]
			}
		}
		p.startDownload(op)
		return
	}
}

func (p *previewSession) createReportLater(paths []string) {
	s, fail := p.state, p.takeFailure()
	s.busy = true
	p.after("report", 600*time.Millisecond, func() {
		s.busy = false
		if fail {
			s.failure = core.Err("report_unreadable")
			return
		}
		p.createReport(paths)
		p.noticeKey = "preview.notice.report_created"
	})
}

func (p *previewSession) dispatchStep(op previewStep) {
	s := p.state
	switch op {
	case previewPrepareEnvironment:
		p.prepareEnvironment()
	case previewCancelEnvironment:
		p.cancelEnvironment()
	case previewCheckDevice:
		p.checkDevice()
	case previewStartEngine, previewRetryBenchmark:
		if op == previewRetryBenchmark && p.local != nil {
			p.retryLocalBenchmark()
			return
		}
		if s.task.stage == "bind" {
			names := s.task.bundles
			if len(names) == 0 {
				names = s.checkedBundles()
			}
			p.beginBenchmark(previewBenchmark{model: s.model, engine: s.engine, bundles: names})
		} else {
			p.startService(true, s.candidate)
		}
	case previewBind:
		p.startService(true, s.candidate)
	case previewStopEngine:
		p.stopPreviewServices("", false, nil)
	case previewRefreshDevice:
		fail := p.takeFailure()
		s.device.Refreshing, s.device.LastError = true, nil
		p.after("device", 600*time.Millisecond, func() {
			s.device.Refreshing = false
			if fail {
				s.device.LastError = core.Err("device_preflight_blocked")
				return
			}
			s.device.Snapshot, s.device.CapturedAt = previewSnapshotMac48, previewValue(p.timestamp())
			if s.progress != nil && s.progress.DevicePreflight.Status == "blocked" {
				s.progress.DevicePreflight.Status, s.progress.NextAction = "ok", "prepare_candidate"
			}
			p.noticeKey = "preview.notice.device_refreshed"
		})
	case previewRefreshDiscovery:
		fail := p.takeFailure()
		s.discovering = true
		p.after("discovery", 500*time.Millisecond, func() {
			s.discovering, s.discoveryLoaded, s.discoveryError = false, true, nil
			if fail {
				s.discoveryError = core.Err("service_discovery_error")
			}
		})
	case previewReload:
		fail := p.takeFailure()
		s.loaded, s.refreshing, s.registry.Refreshing = true, true, true
		p.after("reload", 400*time.Millisecond, func() {
			s.refreshing, s.registry.Refreshing, s.refreshFailure = false, false, ""
			if fail {
				s.refreshFailure = l10n.TR("preview.error.refresh_failed")
				return
			}
			s.historyError, s.reportsError, p.noticeKey = nil, nil, "preview.notice.page_refreshed"
		})
	default:
		p.showNotice()
	}
}

func (p *previewSession) activateScene() {
	s := p.state
	if s.detail != nil {
		p.details[s.detailID] = s.detail
	}
	if task := s.running(); task != nil {
		task.Kind, task.RunId = "run", previewValue(task.TaskId)
		detail := previewDetailFixture(task.TaskId)
		detail.Task, detail.Progress = *task, s.runProgress
		for i := int64(0); i < detail.Progress.Done; i++ {
			detail.Progress.Cases = append(detail.Progress.Cases, previewSimulatedCase(emptyText(task.Bundle), i+1))
		}
		p.details[task.TaskId], s.activeRunDetail = detail, detail
		if s.detailID == task.TaskId {
			s.detail = detail
		}
		if run := p.historyRun(task.TaskId); run != nil {
			run.Status, run.Sealed, run.Completeness = "partial", false, nil
			p.scoreHistoryRun(task.TaskId)
		}
		s.task.bundles, s.busy = []string{emptyText(task.Bundle)}, true
		p.tickRun(task.TaskId, 0, previewBenchmark{model: s.model, engine: s.engine, bundles: s.task.bundles}, []string{task.TaskId})
	}
	for _, task := range s.downloads {
		if task.State != "downloading" {
			continue
		}
		switch task.Kind {
		case "polystrata_model":
			p.tickPolystrataModel(task.TaskId, false, 1)
		case "polystrata":
			p.tickPolystrataSetup(task.TaskId, false, 1)
		default:
			p.tickDownload(task.TaskId, false, 0)
		}
	}
}

func (p *previewSession) recordPreviewEvent(eventType string, payload any) {
	if p == nil || p.state == nil {
		return
	}
	if raw, err := json.Marshal(payload); err == nil {
		p.state.ingestCoreEvent(core.Event{Type: eventType, Data: raw})
		if nc := p.state.notifs; nc != nil && len(nc.items) > 0 {
			nc.items[0].VisibleOnScreen = false
		}
	}
}

func previewMatchKey(val string, keys []string) string {
	for _, k := range keys {
		if val == l10n.T(l10n.LanguageZhHans, k) || val == l10n.T(l10n.LanguageEn, k) {
			return k
		}
	}
	return ""
}

func (p *previewSession) reapplyPreviewLocale(locale string) {
	if p == nil || p.state == nil || locale == "" {
		return
	}
	s := p.state
	s.windowTitle = l10n.T(locale, "app.title.preview")
	srcKeys := []string{"preview.source.engine_dir", "preview.source.local_manifest", "preview.source.guided_install", "preview.source.download"}
	stageKeys := []string{"preview.polystrata.stage.preflight", "preview.polystrata.stage.build_metal", "preview.polystrata.stage.download_model"}
	renames := map[string]string{}
	for i := range s.registry.Engines {
		eng := &s.registry.Engines[i]
		if k := previewMatchKey(eng.Source, srcKeys); k != "" {
			eng.Source = l10n.T(locale, k)
		}
		if eng.Family != "" && (eng.Name == l10n.Tf(l10n.LanguageZhHans, "preview.engine.local_name", "family", eng.Family) || eng.Name == l10n.Tf(l10n.LanguageEn, "preview.engine.local_name", "family", eng.Family)) {
			if next := l10n.Tf(locale, "preview.engine.local_name", "family", eng.Family); next != eng.Name {
				renames[eng.Name], eng.Name = next, next
			}
		}
	}
	if next, ok := renames[s.engine]; ok {
		s.engine = next
	}
	if next, ok := renames[s.registry.DefaultEngine]; ok {
		s.registry.DefaultEngine = next
	}
	for oldName, nextName := range renames {
		if elig, ok := s.checks.Engines[oldName]; ok {
			delete(s.checks.Engines, oldName)
			s.checks.Engines[nextName] = elig
		}
	}
	for i := range s.downloads {
		if dl := &s.downloads[i]; dl.Detail != nil {
			if k := previewMatchKey(*dl.Detail, stageKeys); k != "" {
				*dl.Detail = l10n.T(locale, k)
			}
		}
	}
	if s.updateState.State == core.UpdateError {
		errMap := map[string]string{"update_path_unwritable": "preview.update.error.install_dir_unwritable", "update_checksum_mismatch": "preview.update.error.checksum_mismatch", "update_network_error": "preview.update.error.network"}
		if k, ok := errMap[s.updateState.ErrorCode]; ok {
			s.updateState.ErrorMessage = l10n.T(locale, k)
		}
	}
	if s.engineState.State == "orphaned" && s.engineState.Error != nil {
		msg := l10n.T(locale, "engine.notice.orphan_unconfirmed")
		s.engineState.Error.Message = msg
		for i := range s.managedServices {
			if s.managedServices[i].State == "orphaned" && s.managedServices[i].Error != nil {
				s.managedServices[i].Error.Message = msg
			}
		}
	}
	if s.speed != nil {
		for _, item := range s.speed.history {
			if item.stage == speedCancelled {
				item.reason = l10n.T(locale, "speed.result.cancelled_notice")
			}
			for j := range item.samples {
				if item.samples[j].reason != "" {
					item.samples[j].reason = l10n.T(locale, "preview.speed.missing_timing_reason")
				}
			}
		}
	}
	if s.openedReport != nil && s.openedReport.index != nil {
		for i := range s.openedReport.index.Runs {
			localizePreviewReportRun(&s.openedReport.index.Runs[i], locale)
		}
	}
	for _, idx := range p.indexes {
		if idx != nil {
			for i := range idx.Runs {
				localizePreviewReportRun(&idx.Runs[i], locale)
			}
		}
	}
	for _, detail := range p.details {
		if detail != nil && detail.Progress != nil {
			for i := range detail.Progress.Cases {
				if c := &detail.Progress.Cases[i]; c.Category != nil && previewMatchKey(*c.Category, []string{"preview.fixture.category"}) != "" {
					*c.Category = l10n.T(locale, "preview.fixture.category")
				}
			}
		}
	}
	if p.scene >= 0 && p.scene < len(previewScenes) && strings.HasSuffix(previewScenes[p.scene].labelKey, "notifications_center") && s.notifs != nil {
		wasOpen := s.notifs.bellOpen
		previewNotificationsScene(s)
		s.notifs.bellOpen = wasOpen
	}
}

var _ previewMode = (*previewSession)(nil)
