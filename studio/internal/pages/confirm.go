package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

type destructiveKind string

const (
	destructiveCancelRun          destructiveKind = "cancel_run"
	destructiveStopEngine         destructiveKind = "stop_engine"
	destructiveStopService        destructiveKind = "stop_service"
	destructiveStopStandalone     destructiveKind = "stop_standalone"
	destructiveStopOrphan         destructiveKind = "stop_orphan"
	destructiveDiscardOrphan      destructiveKind = "discard_orphan"
	destructiveCancelDownload     destructiveKind = "cancel_download"
	destructiveRemoveInstallation destructiveKind = "remove_installation"
	destructiveDeletePreset       destructiveKind = "delete_preset"
)

type destructiveRequest struct {
	kind, id        string
	pid, startTicks int64
}

type engineSnapshot struct {
	pid, startTicks int64
}

func (s *viewState) currentEngine() engineSnapshot {
	return engineSnapshot{pid: s.engineState.Pid, startTicks: s.engineState.StartTicks}
}

func (r destructiveRequest) matchesEngine(current engineSnapshot) bool {
	return r.pid == current.pid && r.startTicks == current.startTicks
}

type destructiveOption struct {
	kind         destructiveKind
	id           string
	label        string
	confirmLabel string
	dismissLabel string
	prompt       string
	disabled     bool
}

func destructiveDismissLabel(c *ui.Context, option destructiveOption) string {
	if option.dismissLabel != "" {
		return option.dismissLabel
	}
	return tr(c, "common.confirm.dismiss")
}

func (s *viewState) destructiveAction(c *ui.Context, option destructiveOption) bool {
	return s.destructiveActionWithTrigger(c, option, false, func(bool) ui.Element {
		return dangerButton(c, option.label).AlignSelf(ui.Start).Disabled(option.disabled)
	})
}

func (s *viewState) quietDestructiveAction(c *ui.Context, option destructiveOption) bool {
	return s.destructiveActionWithTrigger(c, option, false, func(bool) ui.Element {
		return quietDangerButton(c, option.label).AlignSelf(ui.Start).Disabled(option.disabled)
	})
}

func (s *viewState) destructiveActionWithTrigger(c *ui.Context, option destructiveOption, alignRight bool, renderTrigger func(open bool) ui.Element) bool {
	t := tokens(c)
	request := destructiveRequest{kind: string(option.kind), id: option.id}
	if option.kind == destructiveStopEngine {
		request.pid, request.startTicks = s.engineState.Pid, s.engineState.StartTicks
		s.dropStaleStopPrompt()
	}
	c.Key("popconfirm-" + string(option.kind) + "-" + option.id)
	open := s.pendingDestructive == request
	trigger := renderTrigger(open)
	if trigger.Clicked() {
		if s.pendingDestructive == request {
			s.pendingDestructive = destructiveRequest{}
		} else {
			s.pendingDestructive = request
		}
		open = s.pendingDestructive == request
	}
	confirmed := false
	studioPopover(c, trigger, &open, popoverMotion{kind: motionMenu, width: c.Theme().Space(78)}, func(panel ui.Element) {
		if alignRight {
			panel.AttachTo(trigger, ui.AnchorBottomRight, ui.AnchorTopRight)
		}
		panel.Width(c.Theme().Space(78)).MaxWidthPercent(100).Label(option.prompt)
		popoverBody(c, panel, func() {
			ui.Column(c).Gap(t.Density.Row).Children(func() {
				ui.Text(c, option.prompt)
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(t.Density.Row).Children(func() {
					if button(c, destructiveDismissLabel(c, option)).AlignSelf(ui.Start).Clicked() {
						open = false
					}
					if dangerButton(c, option.confirmLabel).AlignSelf(ui.Start).Clicked() {
						confirmed = true
						open = false
					}
				})
			})
		})
	})
	if !open && s.pendingDestructive == request {
		s.pendingDestructive = destructiveRequest{}
	}
	if confirmed && (option.disabled || !s.destructiveTargetValid(request)) {
		s.pendingDestructive = destructiveRequest{}
		return false
	}
	if confirmed {
		s.pendingDestructive = destructiveRequest{}
	}
	return confirmed
}

func (s *viewState) destructiveDialog(c *ui.Context, option destructiveOption) bool {
	request := s.destructiveRequestFor(option)
	c.Key("alertdialog-" + string(option.kind) + "-" + option.id)
	if dangerButton(c, option.label).AlignSelf(ui.Start).Disabled(option.disabled).Clicked() {
		s.pendingDestructive = request
	}
	return s.destructiveDialogModal(c, option)
}

func (s *viewState) quietDestructiveDialog(c *ui.Context, option destructiveOption) bool {
	request := s.destructiveRequestFor(option)
	c.Key("alertdialog-" + string(option.kind) + "-" + option.id)
	if quietDangerButton(c, option.label).AlignSelf(ui.Start).Disabled(option.disabled).Clicked() {
		s.pendingDestructive = request
	}
	return s.destructiveDialogModal(c, option)
}

func (s *viewState) dangerIconDestructiveAction(c *ui.Context, icon func() *ui.SVG, option destructiveOption) bool {
	return s.destructiveActionWithTrigger(c, option, true, func(open bool) ui.Element {
		tip := option.label
		if open {
			tip = ""
		}
		return dangerIconButton(c, icon, tip).Label(option.label).Disabled(option.disabled)
	})
}

func (s *viewState) dangerIconDestructiveDialog(c *ui.Context, icon func() *ui.SVG, option destructiveOption) bool {
	request := s.destructiveRequestFor(option)
	c.Key("alertdialog-" + string(option.kind) + "-" + option.id)
	if dangerIconButton(c, icon, option.label).Disabled(option.disabled).Clicked() {
		s.pendingDestructive = request
	}
	return s.destructiveDialogModal(c, option)
}

func (s *viewState) destructiveRequestFor(option destructiveOption) destructiveRequest {
	request := destructiveRequest{kind: string(option.kind), id: option.id}
	if option.kind == destructiveStopEngine {
		request.pid, request.startTicks = s.engineState.Pid, s.engineState.StartTicks
		s.dropStaleStopPrompt()
	}
	return request
}

func (s *viewState) destructiveDialogModal(c *ui.Context, option destructiveOption) bool {
	request := s.destructiveRequestFor(option)
	open := s.pendingDestructive == request
	result := studioDestructiveAlertDialog(c, &open, components.AlertDialogOptions{
		DialogOptions: components.DialogOptions{Label: option.label},
		Title:         option.label,
		Message:       option.prompt,
		ConfirmLabel:  option.confirmLabel,
		CancelLabel:   destructiveDismissLabel(c, option),
	})
	if !open && s.pendingDestructive == request {
		s.pendingDestructive = destructiveRequest{}
	}
	if result != components.DialogConfirmed {
		return false
	}
	if option.disabled || !s.destructiveTargetValid(request) {
		s.pendingDestructive = destructiveRequest{}
		return false
	}
	s.pendingDestructive = destructiveRequest{}
	return true
}

func (s *viewState) dropStaleStopPrompt() {
	pending := s.pendingDestructive
	switch destructiveKind(pending.kind) {
	case destructiveStopEngine:
		if live := s.engineState.State == "starting" || s.engineState.State == "running"; live && pending.matchesEngine(s.currentEngine()) {
			return
		}
		s.pendingDestructive = destructiveRequest{}
	case destructiveStopService:
		if svc, ok := s.findManagedServiceByID(pending.id); ok && (svc.State == "starting" || svc.State == "running") {
			return
		}
		s.pendingDestructive = destructiveRequest{}
	}
}

func (s *viewState) destructiveTargetValid(request destructiveRequest) bool {
	switch destructiveKind(request.kind) {
	case destructiveCancelRun:
		return s.cancelTargetActive(request.id)
	case destructiveStopEngine:
		if !s.engineStoppable() {
			return false
		}
		return request.matchesEngine(s.currentEngine())
	case destructiveStopService:
		svc, ok := s.findManagedServiceByID(request.id)
		return ok && s.serviceStopEnabled(svc, s.activeQueueActivity().active())
	case destructiveStopStandalone:
		m, ok := s.findModelAsset(request.id)
		if !ok {
			return false
		}
		rowState, _, _, _, _ := s.standaloneRowState(m)
		return s.serviceStopEnabled(core.EngineState{State: rowState}, s.activeQueueActivity().active())
	case destructiveStopOrphan, destructiveDiscardOrphan:
		return (s.engineState.State == "orphaned" || s.hasOrphanService(request.id)) && s.idleForEngineStop()
	case destructiveCancelDownload:
		if nodeID, taskID, ok := strings.Cut(request.id, ":"); ok && nodeID != "" && taskID != "" {
			if node, found := s.findNode(nodeID); found && node.Online && !s.busy {
				for _, dl := range node.Downloads {
					if dl.TaskID == taskID && !terminal(dl.State) {
						return true
					}
				}
			}
			return false
		}
		return s.downloadDownloading(request.id) && !s.busy
	case destructiveDeletePreset:
		return s.pendingDeletePreset != nil && recentPresetUniqueID(*s.pendingDeletePreset) == request.id
	}
	return true
}

func (s *viewState) hasOrphanService(id string) bool {
	for _, st := range s.effectiveManagedServices() {
		if st.State == "orphaned" && (id == "" || st.ServiceID == id || serviceKey(st) == id) {
			return true
		}
	}
	return false
}

func (s *viewState) cancelTargetActive(id string) bool {
	if s.taskStillRunning(id) {
		return true
	}
	speed := s.speed
	return speed != nil && speed.current != nil && speed.current.id == id && speed.current.active()
}

func (s *viewState) idleForEngineStop() bool {
	return !s.busy && !s.newTaskPending && s.running() == nil
}

func (s *viewState) engineStoppable() bool {
	state := s.engineState.State
	return (state == "starting" || state == "running") && s.idleForEngineStop()
}

func cancelRunPrompt(lastRound bool) string {
	return cancelRunPromptFor("", lastRound)
}

func cancelRunPromptFor(locale string, lastRound bool) string {
	if lastRound {
		return l10n.T(locale, "common.confirm.cancel_run.round_prompt")
	}
	return l10n.T(locale, "common.confirm.cancel_run.bundle_prompt")
}

func (w *viewState) cancelRunGate(c *ui.Context, id, state string) bool {
	wholeRound := w.task.stage != ""
	option := destructiveOption{
		kind: destructiveCancelRun, id: id, label: tr(c, "common.confirm.cancel_run.label"), confirmLabel: tr(c, "common.confirm.cancel_run.confirm"),
		dismissLabel: tr(c, "common.confirm.cancel_run.dismiss"),
		prompt:       cancelRunPromptFor(contextLocale(c), wholeRound),
		disabled:     (w.busy && w.task.stage == "") || state == "cancelling",
	}
	if wholeRound {
		return w.dangerIconDestructiveDialog(c, remixicon.Square, option)
	}
	return w.dangerIconDestructiveAction(c, remixicon.Square, option)
}

func (w *viewState) stopEngineGate(c *ui.Context) bool {
	return w.dangerIconDestructiveDialog(c, remixicon.Square, destructiveOption{
		kind: destructiveStopEngine, label: tr(c, "common.confirm.stop_engine.label"), confirmLabel: tr(c, "common.confirm.stop_engine.confirm"),
		dismissLabel: tr(c, "common.confirm.stop_engine.dismiss"),
		prompt:       tr(c, "common.confirm.stop_engine.prompt"),
		disabled:     w.busy || w.running() != nil,
	})
}

func (s *viewState) stopEngineCall() (core.EngineState, *core.ApiError) {
	if s.stopEngineAPI != nil {
		return s.stopEngineAPI()
	}
	if s.service == nil {
		return core.EngineState{}, core.Err("internal_error")
	}
	return s.service.StopEngine()
}

func (s *viewState) cancelRunTask(id string) (core.RunTask, *core.ApiError) {
	if s.cancelRun != nil {
		return s.cancelRun(id)
	}
	if s.service == nil {
		return core.RunTask{}, core.Err("internal_error")
	}
	return s.service.CancelRun(id)
}

func (s *viewState) taskStillRunning(id string) bool {
	if s.remoteView() && !s.activeNodeOnline() {
		return false
	}
	for _, task := range s.activeBenchmarkTasks() {
		if task.TaskId == id {
			return !terminal(task.State) && task.State != "cancelling"
		}
	}
	return false
}

func (s *viewState) downloadDownloading(id string) bool {
	for _, task := range s.downloads {
		if task.TaskId == id {
			return task.State == "downloading"
		}
	}
	return false
}

func (s *viewState) clearPromptOnNavigation() {
	page := canonicalPageID(s.selected)
	if page == "benchmarks" && s.detailID != "" {
		page += "/" + s.detailID
	}
	if page == s.promptPage {
		return
	}
	s.promptPage = page
	s.pendingDestructive = destructiveRequest{}
}
