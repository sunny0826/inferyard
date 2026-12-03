package pages

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) activeQueueActivity() queueActivity {
	if !s.remoteView() {
		return s.queueActivity()
	}
	q := queueActivity{}
	for _, job := range s.activeNode().Jobs {
		task := job.Task
		if terminal(task.State) {
			continue
		}
		if task.Queued || task.State == "queued" {
			q.waiting++
		} else {
			q.running++
		}
	}
	return q
}

func (s *viewState) activeCanLaunchService() bool {
	if s.busy {
		return false
	}
	if s.remoteView() {
		return s.activeNodeOnline()
	}
	return s.serveSupported || s.preview != nil
}

func (s *viewState) activeLauncherStatus() (canOpen bool, blockedTipKey string) {
	if s.remoteView() {
		return s.activeNodeOnline(), ""
	}
	canOpen = s.serveSupported || s.preview != nil
	if !canOpen && !s.serveProbing {
		blockedTipKey = "models.serve.blocked.cli_outdated"
	}
	return canOpen, blockedTipKey
}

func (s *viewState) activeRecentServices() []core.ServicePreset {
	if !s.remoteView() {
		return s.recentServices
	}
	nodeID := s.activeNodeID()
	if s.nodes.recentServices != nil {
		if cached, ok := s.nodes.recentServices[nodeID]; ok {
			return cached
		}
	}
	if s.service != nil && s.preview == nil {
		loaded := s.service.RecentNodeServices(nodeID)
		if s.nodes.recentServices == nil {
			s.nodes.recentServices = map[string][]core.ServicePreset{}
		}
		s.nodes.recentServices[nodeID] = loaded
		return loaded
	}
	return nil
}

func (s *viewState) refreshActiveRecentServicesCache() {
	if s.service == nil || s.preview != nil {
		return
	}
	if !s.remoteView() {
		s.recentServices = s.service.RecentServices()
		return
	}
	nodeID := s.activeNodeID()
	if s.nodes.recentServices == nil {
		s.nodes.recentServices = map[string][]core.ServicePreset{}
	}
	s.nodes.recentServices[nodeID] = s.service.RecentNodeServices(nodeID)
}

func removeMatchingServicePresets(existing []core.ServicePreset, keys []core.ServicePresetKey) ([]core.ServicePreset, int) {
	if len(existing) == 0 || len(keys) == 0 {
		return existing, 0
	}
	targets := make(map[core.ServicePresetKey]bool, len(keys))
	for _, k := range keys {
		targets[core.ServicePresetKey{
			Model:      strings.TrimSpace(k.Model),
			Engine:     strings.TrimSpace(k.Engine),
			PresetName: strings.TrimSpace(k.PresetName),
		}] = true
	}
	kept := make([]core.ServicePreset, 0, len(existing))
	removed := 0
	for _, item := range existing {
		if targets[recentPresetKey(item)] {
			removed++
			continue
		}
		kept = append(kept, item)
	}
	return kept, removed
}

func (s *viewState) removeRecentPresetsForNodeLocal(nodeID string, keys []core.ServicePresetKey) int {
	if nodeID == "" || nodeID == core.LocalNodeID {
		kept, removed := removeMatchingServicePresets(s.recentServices, keys)
		s.recentServices = kept
		return removed
	}
	if s.nodes.recentServices == nil {
		return 0
	}
	kept, removed := removeMatchingServicePresets(s.nodes.recentServices[nodeID], keys)
	s.nodes.recentServices[nodeID] = kept
	return removed
}

func (s *viewState) removeActiveRecentPresetsLocal(keys []core.ServicePresetKey) int {
	return s.removeRecentPresetsForNodeLocal(s.activeNodeID(), keys)
}

func (s *viewState) upsertActiveRecentServiceLocal(preset core.ServicePreset) {
	if !s.remoteView() {
		s.upsertRecentServiceLocal(preset)
		return
	}
	nodeID := s.activeNodeID()
	preset.NodeID = nodeID
	preset.PresetName = strings.TrimSpace(preset.PresetName)
	if s.nodes.recentServices == nil {
		s.nodes.recentServices = map[string][]core.ServicePreset{}
	}
	existing := s.nodes.recentServices[nodeID]
	out := make([]core.ServicePreset, 0, len(existing)+1)
	out = append(out, preset)
	for _, item := range existing {
		if item.Model == preset.Model && item.Engine == preset.Engine && strings.TrimSpace(item.PresetName) == preset.PresetName {
			continue
		}
		out = append(out, item)
	}
	s.nodes.recentServices[nodeID] = out
}

func (s *viewState) openServiceParamsDrawerForModel(model core.ModelAsset) {
	if !s.remoteView() {
		s.verifyTaskEngines()
	}
	modelName := model.Name
	if modelName == "" {
		modelName = remotePathBase(model.Path)
	}
	engineName := s.defaultServiceEngineForModel(modelName)
	s.serviceParams = serviceParamsDrawerState{
		open:   true,
		mode:   serviceParamsModeNew,
		engine: engineName,
		model:  modelName,
	}
	s.applyPresetForSelection(modelName, engineName)
}

func (s *viewState) remoteEffectiveManagedServices() []core.EngineState {
	node := s.activeNode()
	if len(node.Services) == 0 {
		return nil
	}
	out := make([]core.EngineState, 0, len(node.Services))
	for _, svc := range node.Services {
		switch svc.State {
		case "starting", "running", "stopping", "orphaned":
			if svc.Origin == "" {
				svc.Origin = core.EngineOriginStandalone
			}
			out = append(out, svc)
		}
	}
	return out
}

func (s *viewState) remoteEffectiveExitedNotices() []core.ServiceExitNotice {
	node := s.activeNode()
	if len(node.ExitNotices) == 0 {
		return nil
	}
	out := make([]core.ServiceExitNotice, 0, len(node.ExitNotices))
	for _, n := range node.ExitNotices {
		if n.Dismissed || s.dismissingAllNotices || (n.ID != "" && s.dismissingNoticeIDs[n.ID]) {
			continue
		}
		out = append(out, n)
	}
	return out
}

func (s *viewState) launchRemoteStandaloneRequestOnPage(originPage, nodeID string, req core.StandaloneStartRequest) {
	if nodeID == "" {
		return
	}
	s.markStandalonePreparing(req)
	startFn := s.nodes.startTargetServiceFn
	if startFn == nil && s.service != nil {
		startFn = s.service.StartTargetService
	}
	if startFn == nil {
		s.standalone.setPreparing(req.Model, false)
		return
	}
	if s.preview != nil {
		state, apiErr := startFn(s.nodeContext(), nodeID, req)
		s.standalone.setPreparing(req.Model, false)
		if apiErr != nil {
			s.standalone.setLastError(req.Model, apiErr)
			s.finishWorkOnPage(originPage, "", apiErr)
			return
		}
		s.upsertActiveRecentServiceLocal(core.ServicePreset{
			NodeID:      nodeID,
			PresetName:  strings.TrimSpace(req.PresetName),
			Model:       req.Model,
			Engine:      req.Engine,
			Port:        req.Port,
			LANAccess:   req.LANAccess,
			ContextSize: req.ContextSize,
			GPULayers:   cloneIntPtrUI(req.GPULayers),
			Threads:     cloneIntPtrUI(req.Threads),
			ExtraArgs:   append([]string(nil), req.ExtraArgs...),
		})
		s.markServiceExpanded(serviceKey(state))
		s.finishWorkOnPage(originPage, l10n.TR("models.serve.toast.started"), nil)
		return
	}
	go func() {
		state, apiErr := startFn(s.nodeContext(), nodeID, req)
		s.updateView(func() {
			s.standalone.setPreparing(req.Model, false)
			s.syncNodeState()
			if apiErr != nil {
				s.standalone.setLastError(req.Model, apiErr)
				s.failure = apiErr
				s.failurePage = originPage
				return
			}
			s.standalone.setLastError(req.Model, nil)
			s.markServiceExpanded(serviceKey(state))
			s.enqueueStatusToast(l10n.TR("models.serve.toast.started"))
		})
	}()
}

func (s *viewState) stopRemoteManagedServiceByID(serviceID string) {
	nodeID := s.activeNodeID()
	if nodeID == "" || strings.TrimSpace(serviceID) == "" {
		return
	}
	stopFn := s.nodes.stopTargetServiceFn
	if stopFn == nil && s.service != nil {
		stopFn = s.service.StopTargetService
	}
	if stopFn == nil {
		return
	}
	s.performRemoteAction("stop-remote-service", func() (string, *core.ApiError) {
		if _, err := stopFn(s.nodeContext(), nodeID, serviceID); err != nil {
			return "", err
		}
		s.updateView(s.syncNodeState)
		return l10n.TR("models.serve.toast.stopping"), nil
	})
}

func (s *viewState) stopRemoteServiceOnPageThen(originPage, nodeID, serviceID string, after func()) {
	stopFn := s.nodes.stopTargetServiceFn
	if stopFn == nil && s.service != nil {
		stopFn = s.service.StopTargetService
	}
	if stopFn == nil {
		if after != nil {
			after()
		}
		return
	}
	if s.preview != nil {
		_, apiErr := stopFn(s.nodeContext(), nodeID, serviceID)
		if apiErr != nil {
			s.standalone.preparing = nil
			s.finishWorkOnPage(originPage, "", apiErr)
			return
		}
		if after != nil {
			after()
		}
		return
	}
	go func() {
		stopCtx, cancel := context.WithTimeout(s.nodeContext(), 15*time.Second)
		defer cancel()
		_, apiErr := stopFn(stopCtx, nodeID, serviceID)
		s.updateView(func() {
			s.syncNodeState()
			if apiErr != nil {
				s.standalone.preparing = nil
				s.failure = apiErr
				s.failurePage = originPage
				return
			}
			if after != nil {
				after()
			}
		})
	}()
}

func (s *viewState) dismissRemoteExitNotice(nodeID, noticeID string) {
	if s.preview != nil || s.service == nil {
		for i := range s.nodes.snapshots {
			if s.nodes.snapshots[i].Record.NodeID != nodeID {
				continue
			}
			if noticeID == "" {
				s.nodes.snapshots[i].ExitNotices = nil
				break
			}
			kept := s.nodes.snapshots[i].ExitNotices[:0]
			for _, n := range s.nodes.snapshots[i].ExitNotices {
				if n.ID != noticeID {
					kept = append(kept, n)
				}
			}
			s.nodes.snapshots[i].ExitNotices = kept
			break
		}
		return
	}
	go func() {
		_ = s.service.DismissTargetExitedServiceNotice(nodeID, noticeID)
		s.updateView(s.syncNodeState)
	}()
}

func (s *viewState) renderServiceCardActionsAndTunnel(c *ui.Context, state core.EngineState, modelName, engineTitle string, multi bool) {
	t := tokens(c)
	isRemote := s.remoteView()
	node := s.activeNode()
	nodeID := node.Record.NodeID
	q := s.activeQueueActivity()
	tunnel := s.tunnelForService(nodeID, state.ServiceID)

	uiURL, canOpen, webDisabledReason := serviceWebUIInfo(state)
	localURL, hasLocal := serviceLocalURL(state)
	if isRemote {
		hasLocal = tunnel != nil
		canOpen = false
		webDisabledReason = ""
		if tunnel != nil {
			localURL = tunnel.LocalURL
			uiURL = strings.TrimSuffix(tunnel.LocalURL, "/v1")
			canOpen = !state.WebUIDisabled && state.Family != "mlx-lm" && state.State == "running"
			if !canOpen && state.State == "running" {
				if state.WebUIDisabled {
					webDisabledReason = tr(c, "engine.webui.disabled")
				} else if state.Family == "mlx-lm" {
					webDisabledReason = tr(c, "engine.webui.api_only")
				}
			}
		} else {
			webDisabledReason = tr(c, "nodes.remote.usage_requires_tunnel")
		}
	}

	studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
		actionAria := func(base string) string {
			if multi {
				return base + " · " + modelName
			}
			return base
		}
		if tactileLabeledButton(c, labeledActionPrimary, remixicon.Gauge, tr(c, "services.card.action.benchmark_short")).
			Label(actionAria(tr(c, "services.card.action.benchmark"))).
			Disabled((isRemote && !node.Online) || s.probingReuse || s.busy).Clicked() {
			s.startBenchmarkForManagedService(state)
		}
		webLabel := tr(c, "services.card.action.open_web")
		renderWeb := func() ui.Element {
			return tactileLabeledButton(c, labeledActionSecondary, remixicon.ExternalLink, tr(c, "services.card.action.open_web_short")).
				Label(actionAria(webLabel)).Disabled(!canOpen)
		}
		var webBtn ui.Element
		if !canOpen && webDisabledReason != "" {
			webBtn = iconButtonWithTooltip(c, webDisabledReason, renderWeb)
		} else {
			webBtn = renderWeb()
		}
		if canOpen && webBtn.Clicked() {
			s.openEngineWebUI(c, uiURL)
		}
		usageLabel := tr(c, "services.card.action.usage")
		usageShort := tr(c, "services.card.action.usage_short")
		if isRemote && tunnel == nil {
			iconButtonWithTooltip(c, tr(c, "nodes.remote.usage_requires_tunnel"), func() ui.Element {
				return tactileLabeledButton(c, labeledActionSecondary, remixicon.Code, usageShort).
					Label(actionAria(usageLabel)).Disabled(true)
			})
		} else {
			usageBtn := tactileLabeledButton(c, labeledActionSecondary, remixicon.Code, usageShort).
				Label(actionAria(usageLabel)).Disabled(!hasLocal)
			if hasLocal && usageBtn.Clicked() {
				apiModel := strings.TrimSpace(state.ServedModel)
				if apiModel == "" {
					apiModel = modelName
				}
				s.openServiceUsageDrawer(localURL, apiModel, engineTitle)
			}
		}
		if isRemote || state.Origin == core.EngineOriginStandalone || s.serveSupported || s.preview != nil {
			paramsLabel := tr(c, "services.card.action.params")
			if tactileLabeledButton(c, labeledActionSecondary, remixicon.SlidersHorizontal, tr(c, "services.card.action.params_short")).
				Label(actionAria(paramsLabel)).Disabled(isRemote && !node.Online).Clicked() {
				s.openServiceParamsDrawerForService(state)
			}
		}
		canShowLogs := (!isRemote && state.LogPath != "") || (isRemote && node.Online && state.ServiceID != "")
		logLabel := tr(c, "services.card.action.log")
		if tactileLabeledButton(c, labeledActionSecondary, remixicon.FileText, logLabel).
			Label(actionAria(logLabel)).Disabled(!canShowLogs).Clicked() && canShowLogs {
			s.openServiceLog(state)
		}
		ui.Box(c).Grow(1)
		stopDisabled := !s.serviceStopEnabled(state, q.active())
		stopLabel := tr(c, "services.card.action.stop")
		stopReason := ""
		if stopDisabled && q.active() {
			stopReason = tr(c, "engine.tooltip.stop_busy_run")
		}
		renderStop := func() ui.Element {
			return tactileLabeledButton(c, labeledActionQuietDanger, remixicon.Square, stopLabel).
				Label(actionAria(stopLabel)).Disabled(stopDisabled)
		}
		var stopBtn ui.Element
		if stopReason != "" {
			stopBtn = iconButtonWithTooltip(c, stopReason, renderStop)
		} else {
			stopBtn = renderStop()
		}
		if stopBtn.Clicked() {
			if state.ServiceID != "" {
				s.pendingDestructive = s.destructiveRequestFor(destructiveOption{kind: destructiveStopService, id: state.ServiceID})
			} else {
				s.pendingDestructive = s.destructiveRequestFor(destructiveOption{kind: destructiveStopEngine, id: "header"})
			}
		}
	})

	collapseReveal(c, "remote-tunnel-bar-"+state.ServiceID, isRemote && state.Port > 0, t.Density.Tight, func() {
		s.remoteTunnelBar(c, nodeID, state.ServiceID, state.Port)
	})
}
