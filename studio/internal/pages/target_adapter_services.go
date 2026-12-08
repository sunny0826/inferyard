package pages

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) switchRuntimeNode(nodeID string) uint64 {
	target := core.CanonicalNodeID(nodeID)
	s.nodes.activeID = target
	s.resetTargetTransientSelections()
	return s.runtimeRead.guard.Switch(target)
}

func (s *viewState) refreshRuntimeSlice(nodeID string) error {
	api := s.nodeReadAPI()
	if api == nil {
		return nil
	}
	target := core.CanonicalNodeID(nodeID)
	gen := s.runtimeRead.guard.Switch(target)
	s.nodes.activeID = target
	snap, cursor, err := api.ReadNodeRuntime(target)
	if err != nil {
		return err
	}
	s.runtimeRead.guard.CommitSnapshot(target, gen, snap, cursor)
	return nil
}

func (s *viewState) pollRuntimeSlice() (core.RuntimeDelta, bool, error) {
	api := s.nodeReadAPI()
	if api == nil {
		return core.RuntimeDelta{}, false, nil
	}
	return s.runtimeRead.guard.Poll(api, s.requestedNodeID())
}

func (s *viewState) commitRuntimeSnapshot(nodeID string, gen uint64, snap core.NodeRuntimeSlice, cursor uint64) bool {
	return s.runtimeRead.guard.CommitSnapshot(nodeID, gen, snap, cursor)
}

func (s *viewState) commitRuntimeDelta(nodeID string, gen uint64, delta core.RuntimeDelta) bool {
	return s.runtimeRead.guard.CommitDelta(nodeID, gen, delta)
}

func (s *viewState) localExitedNotices() []core.ServiceExitNotice {
	if len(s.exitedNotices) > 0 {
		return s.exitedNotices
	}
	if s.exitedNotice != nil {
		return []core.ServiceExitNotice{*s.exitedNotice}
	}
	return nil
}

func (s *viewState) activeRuntimeSlice() core.NodeRuntimeSlice {
	targetID := s.requestedNodeID()
	if s.preview == nil && s.nodeReadAPI() != nil {
		if snap, ok := s.runtimeRead.guard.CurrentFor(targetID); ok {
			return snap
		}
		return core.NodeRuntimeSlice{NodeID: targetID, DisplayName: targetID, IsRemote: targetID != core.LocalNodeID, Online: targetID == core.LocalNodeID}
	}
	active := s.activeNode()
	if active.Record.NodeID != core.LocalNodeID {
		return core.ProjectRemoteRuntimeSlice(active)
	}
	return core.ProjectLocalRuntimeSlice(active.Record.DisplayName, s.managedServices, s.engineState, s.localExitedNotices(), s.tasks)
}

func (s *viewState) runtimeNodeSnapshot(rt core.NodeRuntimeSlice) core.NodeSnapshot {
	if node, ok := s.findNode(rt.NodeID); ok {
		node.Online = rt.Online
		if rt.DisplayName != "" && node.Record.DisplayName == "" {
			node.Record.DisplayName = rt.DisplayName
		}
		return node
	}
	return core.NodeSnapshot{
		Record: core.NodeRecord{NodeID: rt.NodeID, DisplayName: cmp.Or(rt.DisplayName, rt.NodeID)},
		Online: rt.Online,
	}
}

func (s *viewState) activeQueueActivity() queueActivity {
	q, _ := s.runtimeQueueState(s.activeRuntimeSlice())
	return q
}

func (s *viewState) activeCanLaunchService() bool {
	if s.busy {
		return false
	}
	return pick(s.remoteView(), s.activeNodeOnline(), s.serveSupported || s.preview != nil)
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
	if cached, ok := s.nodes.recentServices[nodeID]; ok {
		return cached
	}
	if s.service != nil && s.preview == nil {
		loaded := s.service.RecentNodeServices(nodeID)
		setMap(&s.nodes.recentServices, nodeID, loaded)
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
	setMap(&s.nodes.recentServices, nodeID, s.service.RecentNodeServices(nodeID))
}

func removeMatchingServicePresets(existing []core.ServicePreset, keys []core.ServicePresetKey) ([]core.ServicePreset, int) {
	if len(existing) == 0 || len(keys) == 0 {
		return existing, 0
	}
	targets := make(map[core.ServicePresetKey]bool, len(keys))
	for _, k := range keys {
		targets[core.ServicePresetKey{
			Model: strings.TrimSpace(k.Model), Engine: strings.TrimSpace(k.Engine), PresetName: strings.TrimSpace(k.PresetName),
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

func upsertServicePresetSlice(existing []core.ServicePreset, preset core.ServicePreset) []core.ServicePreset {
	preset.PresetName = strings.TrimSpace(preset.PresetName)
	out := make([]core.ServicePreset, 0, len(existing)+1)
	out = append(out, preset)
	for _, item := range existing {
		if item.Model == preset.Model && item.Engine == preset.Engine && strings.TrimSpace(item.PresetName) == preset.PresetName {
			continue
		}
		out = append(out, item)
	}
	return out
}

func (s *viewState) upsertActiveRecentServiceLocal(preset core.ServicePreset) {
	if !s.remoteView() {
		s.upsertRecentServiceLocal(preset)
		return
	}
	nodeID := s.activeNodeID()
	preset.NodeID = nodeID
	setMap(&s.nodes.recentServices, nodeID, upsertServicePresetSlice(s.nodes.recentServices[nodeID], preset))
}

func (s *viewState) openServiceParamsDrawerForModel(model core.ModelAsset) {
	if !s.remoteView() {
		s.verifyTaskEngines()
	}
	modelName := cmp.Or(model.Name, remotePathBase(model.Path))
	engineName := s.defaultServiceEngineForModel(modelName)
	s.serviceParams = serviceParamsDrawerState{
		open: true, mode: serviceParamsModeNew, engine: engineName, model: modelName,
	}
	s.applyPresetForSelection(modelName, engineName)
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
			s.finishWorkOnTarget(originPage, "", "", apiErr)
			return
		}
		s.upsertActiveRecentServiceLocal(core.ServicePreset{
			NodeID: nodeID, PresetName: strings.TrimSpace(req.PresetName), Model: req.Model, Engine: req.Engine,
			Port: req.Port, LANAccess: req.LANAccess, ContextSize: req.ContextSize,
			GPULayers: cloneIntPtrUI(req.GPULayers), Threads: cloneIntPtrUI(req.Threads), ExtraArgs: append([]string(nil), req.ExtraArgs...),
		})
		s.markServiceExpanded(serviceKey(state))
		s.finishWorkOnTarget(originPage, "", l10n.TR("models.serve.toast.started"), nil)
		return
	}
	go func() {
		state, apiErr := startFn(s.nodeContext(), nodeID, req)
		nodeSnap := s.captureNodeStateSnapshot(false)
		s.updateView(func() {
			s.standalone.setPreparing(req.Model, false)
			s.applyNodeStateSnapshot(nodeSnap)
			if apiErr != nil {
				s.standalone.setLastError(req.Model, apiErr)
				s.failure, s.failurePage = apiErr, originPage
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
		s.syncNodeStateFromBG(false)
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
		if _, apiErr := stopFn(s.nodeContext(), nodeID, serviceID); apiErr != nil {
			s.standalone.preparing = nil
			s.finishWorkOnTarget(originPage, "", "", apiErr)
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
		nodeSnap := s.captureNodeStateSnapshot(false)
		s.updateView(func() {
			s.applyNodeStateSnapshot(nodeSnap)
			if apiErr != nil {
				s.standalone.preparing = nil
				s.failure, s.failurePage = apiErr, originPage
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
		s.syncNodeStateFromBG(false)
	}()
}

func (s *viewState) renderServiceCardActionsAndTunnel(c *ui.Context, state core.EngineState, modelName, engineTitle string, multi bool) {
	t := tokens(c)
	rt := s.activeRuntimeSlice()
	isRemote, nodeID, nodeOnline, q := rt.IsRemote, rt.NodeID, rt.Online, s.activeQueueActivity()
	tunnel := s.tunnelForService(nodeID, state.ServiceID)

	uiURL, canOpen, webDisabledReason := serviceWebUIInfo(state)
	localURL, hasLocal := serviceLocalURL(state)
	if isRemote {
		hasLocal, canOpen, webDisabledReason = tunnel != nil, false, ""
		if tunnel != nil {
			localURL, uiURL = tunnel.LocalURL, strings.TrimSuffix(tunnel.LocalURL, "/v1")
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
		actionAria := func(base string) string { return pick(multi, base+" · "+modelName, base) }
		tactileLabeledButton(c, labeledActionPrimary, remixicon.Gauge, tr(c, "workspace.benchmark")).
			Label(actionAria(tr(c, "services.card.action.benchmark"))).
			Disabled((isRemote && !nodeOnline) || s.probingReuse || s.busy).
			OnClick(func() { s.startBenchmarkForManagedService(state) })
		webBtn := iconButtonWithTooltip(c, webDisabledReason, func() ui.Element {
			return tactileLabeledButton(c, labeledActionSecondary, remixicon.ExternalLink, tr(c, "common.web_ui")).
				Label(actionAria(tr(c, "common.action.open_web_ui"))).Disabled(!canOpen)
		})
		if canOpen && webBtn.Clicked() {
			s.openEngineWebUI(c, uiURL)
		}
		usageTip := pick(isRemote && tunnel == nil, tr(c, "nodes.remote.usage_requires_tunnel"), "")
		usageBtn := iconButtonWithTooltip(c, usageTip, func() ui.Element {
			return tactileLabeledButton(c, labeledActionSecondary, remixicon.Code, tr(c, "services.card.action.usage_short")).
				Label(actionAria(tr(c, "common.usage_examples"))).Disabled(!hasLocal)
		})
		if hasLocal && usageBtn.Clicked() {
			s.openServiceUsageDrawer(localURL, cmp.Or(strings.TrimSpace(state.ServedModel), modelName), engineTitle)
		}
		if isRemote || state.Origin == core.EngineOriginStandalone || s.serveSupported || s.preview != nil {
			tactileLabeledButton(c, labeledActionSecondary, remixicon.SlidersHorizontal, tr(c, "common.params")).
				Label(actionAria(tr(c, "services.card.action.params"))).Disabled(isRemote && !nodeOnline).
				OnClick(func() { s.openServiceParamsDrawerForService(state) })
		}
		canShowLogs := (!isRemote && state.LogPath != "") || (isRemote && nodeOnline && state.ServiceID != "")
		logLabel := tr(c, "services.card.action.log")
		if tactileLabeledButton(c, labeledActionSecondary, remixicon.FileText, logLabel).
			Label(actionAria(logLabel)).Disabled(!canShowLogs).Clicked() && canShowLogs {
			s.openServiceLog(state)
		}
		ui.Box(c).Grow(1)
		stopDisabled := !s.serviceStopEnabled(state, q.active())
		stopLabel := tr(c, "common.stop")
		stopReason := pick(stopDisabled && q.active(), tr(c, "engine.tooltip.stop_busy_run"), "")
		iconButtonWithTooltip(c, stopReason, func() ui.Element {
			return tactileLabeledButton(c, labeledActionQuietDanger, remixicon.Square, stopLabel).
				Label(actionAria(stopLabel)).Disabled(stopDisabled)
		}).OnClick(func() {
			if state.ServiceID != "" {
				s.pendingDestructive = s.destructiveRequestFor(destructiveOption{kind: destructiveStopService, id: state.ServiceID})
			} else {
				s.pendingDestructive = s.destructiveRequestFor(destructiveOption{kind: destructiveStopEngine, id: "header"})
			}
		})
	})

	collapseReveal(c, "remote-tunnel-bar-"+state.ServiceID, isRemote && state.Port > 0, t.Density.Tight, func() {
		s.remoteTunnelBar(c, nodeID, state.ServiceID, state.Port)
	})
}
