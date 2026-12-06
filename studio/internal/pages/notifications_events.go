package pages

import (
	"encoding/json"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func decodeEventData[T any](raw json.RawMessage) (T, bool) {
	var v T
	return v, json.Unmarshal(raw, &v) == nil
}

func (s *viewState) pushActionNotification(key, title, body string, kind stateKind, needsDecision bool, actionLabel string, onClick func()) {
	n := studioNotification{Key: key, Title: title, Body: body, Kind: kind, NeedsDecision: needsDecision}
	if actionLabel != "" && onClick != nil {
		n.Primary = &notificationAction{Label: actionLabel, OnClick: onClick}
	}
	s.pushNotification(n)
}

func (s *viewState) pushNavNotification(key, title, body string, kind stateKind, needsDecision bool, actionLabel, page string) {
	s.pushActionNotification(key, title, body, kind, needsDecision, actionLabel, func() { s.navigateTo(page, "") })
}

func (s *viewState) ingestCoreEvents(events []core.Event) {
	syncRuns, syncDownloads, syncChecks := false, false, false
	for _, event := range events {
		switch event.Type {
		case "run.progress", "run.resources", "run.state":
			syncRuns = true
		case "download.progress", "download.state":
			syncDownloads = true
		case "engine.check":
			syncChecks = true
		}
		s.ingestCoreEvent(event)
	}
	if syncRuns {
		s.syncLiveRunState()
	}
	if syncDownloads && s.preview == nil && s.service != nil {
		s.downloads = s.service.Downloads()
	}
	if syncChecks && s.preview == nil && s.service != nil {
		s.checks = s.service.EngineChecks()
	}
}

func (s *viewState) syncLiveRunState() {
	if s.preview != nil || s.service == nil {
		return
	}
	tasks := s.service.RunTasks()
	s.tasks = tasks
	s.syncLiveSpeedCurrent(tasks)
	s.reconcileLocalPIDs(tasks)
	prevID := ""
	if s.activeRunDetail != nil {
		prevID = s.activeRunDetail.Task.TaskId
	}
	if active := activeRunTask(tasks); active != nil {
		if d, e := s.service.RunDetail(active.TaskId); e == nil {
			s.runProgress, s.activeRunDetail = d.Progress, &d
			if d.Task.TaskId != prevID && s.detailID == "" {
				s.resetDetailViewState()
				s.viewedDetailTaskID = d.Task.TaskId
			}
			if s.detailID == active.TaskId {
				s.detail, s.detailError = &d, nil
				return
			}
		}
	} else {
		s.runProgress, s.activeRunDetail = nil, nil
		if prevID != "" && s.detailID == "" {
			s.resetDetailViewState()
			s.viewedDetailTaskID = ""
		}
	}
	if s.detailID != "" {
		if d, e := s.service.RunDetail(s.detailID); e == nil {
			s.detail, s.detailError = &d, nil
		} else {
			s.detailError = e
		}
	}
}

func (s *viewState) ingestCoreEvent(event core.Event) {
	switch event.Type {
	case "services.state", "services.memory":
		if p, ok := decodeEventData[struct {
			Services []core.EngineState `json:"services"`
		}](event.Data); ok {
			s.applyServicesStateEvent(p.Services)
		}
	case "service.exited":
		if p, ok := decodeEventData[struct {
			Notice *core.ServiceExitNotice `json:"notice"`
		}](event.Data); ok && p.Notice != nil {
			s.appendExitedNotice(*p.Notice)
		}
	case "service.exit_notice_cleared":
		if p, ok := decodeEventData[struct {
			ID string `json:"id"`
		}](event.Data); ok && strings.TrimSpace(p.ID) != "" {
			s.removeExitedNotice(strings.TrimSpace(p.ID))
		} else {
			s.syncExitedNotices(nil)
		}
	case "report.created":
		p, ok := decodeEventData[struct {
			Report struct {
				ReportId string `json:"report_id"`
			} `json:"report"`
		}](event.Data)
		if !ok {
			return
		}
		reportID := strings.TrimSpace(p.Report.ReportId)
		if reportID != "" && s.lastManualReportID == reportID {
			s.lastManualReportID = ""
			return
		}
		body := l10n.TR("notif.report_created.body")
		if reportID != "" {
			body = l10n.TRf("notif.report_created.body_id", "id", reportID)
		}
		s.pushActionNotification("report:"+reportID, l10n.TR("common.report_ready"), body, stateSuccess, false, l10n.TR("common.action.view_report"), func() {
			if reportID != "" {
				s.openReport(reportID)
			} else {
				s.navigateTo("reports", "")
			}
		})
	case "run.state":
		p, ok := decodeEventData[struct {
			Task struct {
				TaskId string  `json:"task_id"`
				Kind   string  `json:"kind"`
				State  string  `json:"state"`
				Bundle *string `json:"bundle"`
			} `json:"task"`
		}](event.Data)
		if !ok || !terminal(p.Task.State) {
			return
		}
		task := p.Task
		name := l10n.TR("desktop.notif.run.name_default")
		if task.Kind == "context_speed" {
			name = l10n.TR("common.context_speed")
		} else if task.Bundle != nil && strings.TrimSpace(*task.Bundle) != "" {
			name = l10n.TRf("desktop.notif.run.name_bundle", "bundle", *task.Bundle)
		}
		switch task.State {
		case "done":
			s.pushActionNotification("run:"+task.TaskId+":done", l10n.TRf("desktop.notif.run.done.title", "name", name), l10n.TR("notif.run.done.body"), stateSuccess, false, l10n.TR("notif.action.view_details"), func() {
				if task.Kind == "context_speed" {
					s.openSpeed(task.TaskId)
				} else {
					s.navigateTo("benchmarks", "")
					s.selectTask(task.TaskId)
				}
			})
		case "failed":
			s.pushActionNotification("run:"+task.TaskId+":failed", l10n.TRf("desktop.notif.run.failed.title", "name", name), l10n.TR("notif.run.failed.body"), stateDanger, true, l10n.TR("notif.action.troubleshoot"), func() {
				s.navigateTo("benchmarks", "")
				if task.Kind != "context_speed" {
					s.selectTask(task.TaskId)
				}
			})
		case "cancelled":
			s.pushActionNotification("run:"+task.TaskId+":cancelled", l10n.TRf("desktop.notif.run.cancelled.title", "name", name), l10n.TR("notif.run.cancelled.body"), stateInfo, false, "", nil)
		}
	case "download.state":
		if p, ok := decodeEventData[struct {
			Task core.DownloadTask `json:"task"`
		}](event.Data); ok {
			s.ingestDownloadStateEvent(p.Task)
		}
	case "engine.state":
		p, ok := decodeEventData[struct {
			Engine struct {
				State  string `json:"state"`
				Origin string `json:"origin"`
			} `json:"engine"`
		}](event.Data)
		if !ok {
			return
		}
		switch p.Engine.State {
		case "running":
			if s.engineStartToastID != "" {
				s.resolveProgressToast(s.engineStartToastID, l10n.TR("common.engine_ready"), "", nil)
				s.engineStartToastID = ""
			}
		case "failed":
			if s.engineStartToastID != "" {
				s.failProgressToast(s.engineStartToastID, l10n.TR("engine.toast.start_failed"))
				s.engineStartToastID = ""
			}
			label, target := l10n.TR("sidebar.status.open_services"), "services"
			if p.Engine.Origin == core.EngineOriginStandalone && s.engineState.State != "failed" && len(s.exitedNotices) == 0 && len(s.standalone.lastErrors) > 0 {
				label, target = l10n.TR("common.action.open_models"), "models"
			}
			s.pushNavNotification("engine:failed", l10n.TR("desktop.notif.engine.failed.title"), l10n.TR("notif.engine.failed.body"), stateDanger, true, label, target)
		case "orphaned":
			s.pushNavNotification("engine:orphaned", l10n.TR("desktop.notif.engine.orphaned.title"), l10n.TR("notif.engine.orphaned.body"), stateWarning, true, l10n.TR("notif.action.resolve"), "services")
		}
	case "update.state":
		if p, ok := decodeEventData[struct {
			Update core.UpdateState `json:"update"`
		}](event.Data); ok {
			s.applyUpdateState(p.Update)
		}
	case "cli.upgrade":
		if p, ok := decodeEventData[struct {
			CLIUpgrade core.CLIUpgradeState `json:"cli_upgrade"`
		}](event.Data); ok {
			s.applyCLIUpgradeState(p.CLIUpgrade)
		}
	case "engine.updates":
		if p, ok := decodeEventData[struct {
			Status core.EngineUpdatesStatus `json:"status"`
			Manual bool                     `json:"manual"`
		}](event.Data); ok {
			s.applyEngineUpdatesStatus(p.Status, p.Manual)
		}
	case "engine.check":
		p, ok := decodeEventData[struct {
			Engine      string                 `json:"engine"`
			Eligibility core.EngineEligibility `json:"eligibility"`
		}](event.Data)
		if ok && p.Engine != "" && p.Engine == s.engine && p.Eligibility.State == core.EngineCheckIneligible {
			s.pushNavNotification("engine-check:"+p.Engine, l10n.TR("notif.engine_check.ineligible.title"), l10n.TRf("notif.engine_check.ineligible.body", "engine", p.Engine, "reason", human(p.Eligibility.Reason)), stateWarning, true, l10n.TR("notif.action.view_engines"), "engines")
		}
	}
}

func (s *viewState) ingestDownloadStateEvent(task core.DownloadTask) {
	if task.State != "done" && task.State != "failed" {
		return
	}
	failed := task.State == "failed"
	kind, key := stateSuccess, "dl:"+task.TaskId+":"+task.State
	if failed {
		kind = stateDanger
	}
	switch task.Kind {
	case "engine_update":
		target := strings.TrimSpace(task.DisplayName)
		if target == "" {
			target = strings.TrimSpace(task.OutName)
		}
		if failed {
			s.pushNavNotification(key, l10n.TR("notif.engine_update.failed.title"), l10n.TRf("notif.engine_update.failed.body", "target", target), kind, true, l10n.TR("notif.action.view_engines"), "engines")
		} else {
			s.pushNavNotification(key, l10n.TR("notif.engine_update.done.title"), l10n.TRf("notif.engine_update.done.body", "target", target), kind, false, l10n.TR("notif.action.view_engines"), "engines")
		}
	case "polystrata":
		label := strings.TrimSpace(task.DisplayName)
		if label == "" {
			label = "PolyStrata"
		}
		if failed {
			s.pushNavNotification(key, l10n.TR("desktop.notif.download.polystrata.failed.title"), l10n.TRf("notif.download.polystrata.failed.body", "label", label), kind, true, l10n.TR("notif.action.view_and_retry"), "engines")
		} else {
			s.pushActionNotification(key, l10n.TR("desktop.notif.download.polystrata.done.title"), l10n.TRf("notif.download.polystrata.done.body", "label", label), kind, false, l10n.TR("notif.action.go_benchmark"), func() { s.startBenchmarkFromPolystrataTask(task) })
		}
	default:
		kindLabel, targetPage := l10n.TR("common.model"), "models"
		if task.Kind == "engine" || task.Kind == "engine_install" {
			kindLabel, targetPage = l10n.TR("common.engine"), "engines"
		}
		target := kindLabel
		if strings.TrimSpace(task.OutName) != "" {
			target = l10n.TRf("desktop.notif.download.target", "kind", kindLabel, "name", task.OutName)
		}
		if failed {
			s.pushNavNotification(key, l10n.TRf("desktop.notif.download.failed.title", "kind", kindLabel), l10n.TRf("notif.download.failed.body", "target", target), kind, true, l10n.TR("notif.action.view_and_retry"), targetPage)
		} else {
			s.pushNavNotification(key, l10n.TRf("desktop.notif.download.done.title", "kind", kindLabel), l10n.TRf("notif.download.done.body", "target", target), kind, false, l10n.TR("common.action.open_models"), targetPage)
		}
	}
}
