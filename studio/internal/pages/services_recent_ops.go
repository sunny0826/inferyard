package pages

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

const (
	recentServicesCollapseThreshold = 5
	recentServicesDefaultVisible    = 4
)

type recentServiceEntry struct {
	preset         core.ServicePreset
	modelAvailable bool
	siblingRunning bool
	runningSvc     core.EngineState
	budget         core.ServiceMemoryBudget
	memBlocked     bool
	family         string
	ctxSize        int64
}

func recentPresetKey(p core.ServicePreset) core.ServicePresetKey {
	return core.ServicePresetKey{
		Model:      strings.TrimSpace(p.Model),
		Engine:     strings.TrimSpace(p.Engine),
		PresetName: strings.TrimSpace(p.PresetName),
	}
}

func recentPresetUniqueID(p core.ServicePreset) string {
	k := recentPresetKey(p)
	return k.Model + "\x00" + k.Engine + "\x00" + k.PresetName
}

func recentPresetDisplayTitle(model string) string {
	trimmed := strings.TrimSpace(model)
	if len(trimmed) > 5 && strings.EqualFold(trimmed[len(trimmed)-5:], ".gguf") {
		if base := strings.TrimSpace(trimmed[:len(trimmed)-5]); base != "" {
			return base
		}
	}
	return trimmed
}

func (s *viewState) resolvedRunningPresetName(st core.EngineState, model, engine string) string {
	if name := strings.TrimSpace(st.PresetName); name != "" {
		return name
	}
	for _, p := range s.lookupServicePresets(model, engine) {
		if strings.TrimSpace(p.PresetName) != "" && presetMatchesServiceState(p, st, st.RequestedPort) {
			return strings.TrimSpace(p.PresetName)
		}
	}
	return ""
}

func (s *viewState) presetRunningStatus(preset core.ServicePreset) (exactRunning, siblingRunning bool, runningSvc core.EngineState) {
	st, ok := s.findRunningServiceByModelEngine(preset.Model, preset.Engine)
	if !ok {
		return false, false, core.EngineState{}
	}
	wantName := strings.TrimSpace(preset.PresetName)
	runningName := s.resolvedRunningPresetName(st, preset.Model, preset.Engine)
	if runningName == wantName {
		return true, false, st
	}
	return false, true, st
}

func (s *viewState) isPresetRunning(preset core.ServicePreset) bool {
	exact, _, _ := s.presetRunningStatus(preset)
	return exact
}

func (s *viewState) visibleRecentServiceEntries() (entries []recentServiceEntry, unavailableKeys []core.ServicePresetKey) {
	raw := s.activeRecentServices()
	if len(raw) == 0 {
		return nil, nil
	}
	entries = make([]recentServiceEntry, 0, len(raw))
	for _, preset := range raw {
		exact, sibling, runningSvc := s.presetRunningStatus(preset)
		if exact {
			continue
		}
		modelAsset, foundModel := s.findModelAsset(preset.Model)
		modelAvailable := foundModel && modelAsset.Available
		ctxSize := preset.ContextSize
		if ctxSize <= 0 {
			ctxSize = 8192
		}
		family := s.serviceParamsEngineFamily(preset.Engine)
		var budget core.ServiceMemoryBudget
		var memBlocked bool
		if modelAvailable {
			kvFactor := core.ExtraArgsKVFactor(family, preset.ExtraArgs)
			budget, _, _ = s.estimateLocalMemoryBudgetWithFactor(preset.Model, preset.Engine, ctxSize, preset.GPULayers, kvFactor)
			memBlocked = budget.Known && !budget.Enough
		} else {
			unavailableKeys = append(unavailableKeys, recentPresetKey(preset))
		}
		entries = append(entries, recentServiceEntry{
			preset:         preset,
			modelAvailable: modelAvailable,
			siblingRunning: sibling,
			runningSvc:     runningSvc,
			budget:         budget,
			memBlocked:     memBlocked,
			family:         family,
			ctxSize:        ctxSize,
		})
	}
	return entries, unavailableKeys
}

func (s *viewState) hasVisibleRecentServices() bool {
	for _, preset := range s.activeRecentServices() {
		if !s.isPresetRunning(preset) {
			return true
		}
	}
	return false
}

func (s *viewState) recentServicesExpandedForActiveNode() bool {
	if s.recentServicesExpanded == nil {
		return false
	}
	return s.recentServicesExpanded[s.activeNodeID()]
}

func (s *viewState) setRecentServicesExpandedForActiveNode(expanded bool) {
	if s.recentServicesExpanded == nil {
		s.recentServicesExpanded = map[string]bool{}
	}
	s.recentServicesExpanded[s.activeNodeID()] = expanded
}

func (s *viewState) isRecentPresetSelected(preset core.ServicePreset) bool {
	return s.serviceParams.open &&
		s.serviceParams.mode == serviceParamsModePreset &&
		s.serviceParams.model == preset.Model &&
		s.serviceParams.engine == preset.Engine &&
		strings.TrimSpace(s.serviceParams.presetChoice) == strings.TrimSpace(preset.PresetName)
}

func (s *viewState) recentPresetTuningChips(c *ui.Context, family string, preset core.ServicePreset) []string {
	p := core.ParseDrawerRunParams(family, core.StandaloneStartRequest{ExtraArgs: preset.ExtraArgs})
	var chips []string
	appendChip := func(v string) {
		if v != "" && len(chips) < 2 {
			chips = append(chips, v)
		}
	}
	switch strings.TrimSpace(family) {
	case "vllm":
		if p.KVCacheDtype != "" {
			appendChip(trf(c, "services.recent.chip.kv", "value", p.KVCacheDtype))
		}
		if p.TensorParallel != "" && p.TensorParallel != "1" {
			appendChip(trf(c, "services.recent.chip.tp", "count", p.TensorParallel))
		}
		if p.MaxNumSeqs != "" {
			appendChip(trf(c, "services.recent.chip.parallel", "count", p.MaxNumSeqs))
		}
	case "mlx-lm":
		if p.MaxTokens != "" {
			appendChip(trf(c, "services.recent.chip.max_tokens", "count", p.MaxTokens))
		}
	default:
		if p.KVCacheType != "" && p.KVCacheType != "f16" {
			appendChip(trf(c, "services.recent.chip.kv", "value", p.KVCacheType))
		}
		if p.ParallelSlots != "" && p.ParallelSlots != "1" {
			appendChip(trf(c, "services.recent.chip.parallel", "count", p.ParallelSlots))
		}
		if preset.GPULayers != nil && *preset.GPULayers >= 0 {
			if *preset.GPULayers == 0 {
				appendChip(tr(c, "services.recent.chip.cpu_only"))
			} else {
				appendChip(trf(c, "services.recent.chip.gpu_layers", "count", fmt.Sprintf("%d", *preset.GPULayers)))
			}
		}
		if p.FlashAttn == "on" {
			appendChip(tr(c, "services.recent.chip.flash_attn"))
		}
	}
	return chips
}

func (s *viewState) formatRecentStartedAgo(c *ui.Context, raw string, compact bool) (string, string) {
	ts, ok := parseUIMemoryTimestamp(raw)
	if !ok {
		return "", ""
	}
	full := formatTimestampShort(raw)
	now := s.currentTime()
	diff := now.Sub(ts)
	if diff < 0 {
		diff = 0
	}
	switch {
	case diff < time.Minute:
		return tr(c, "nodes.time.just_now"), full
	case diff < time.Hour:
		mins := max(1, int(diff.Minutes()))
		if compact {
			return fmt.Sprintf("%dm", mins), full
		}
		return trf(c, "nodes.time.minutes_ago", "count", mins), full
	case diff < 24*time.Hour:
		hours := max(1, int(diff.Hours()))
		if compact {
			return fmt.Sprintf("%dh", hours), full
		}
		return trf(c, "nodes.time.hours_ago", "count", hours), full
	case diff < 48*time.Hour:
		if compact {
			return "1d", full
		}
		return tr(c, "services.recent.time.yesterday"), full
	case diff < 30*24*time.Hour:
		days := max(2, int(diff.Hours()/24))
		if compact {
			return fmt.Sprintf("%dd", days), full
		}
		return trf(c, "nodes.time.days_ago", "count", days), full
	default:
		localTS := ts.In(now.Location())
		if localTS.Year() == now.Year() {
			return localTS.Format("01/02"), full
		}
		return localTS.Format("2006/01/02"), full
	}
}

func (s *viewState) recentLaunchDisabledReason(c *ui.Context, entry recentServiceEntry, canLaunchBase, preparing bool) string {
	switch {
	case preparing:
		return tr(c, "services.recent.disabled.preparing")
	case entry.memBlocked:
		return trf(c, "services.recent.disabled.memory_insufficient",
			"est", fmt.Sprintf("%.1f", entry.budget.EstimatedGB),
			"remaining", fmt.Sprintf("%.1f", entry.budget.RemainingGB),
		)
	case s.remoteView() && !s.activeNodeOnline():
		return tr(c, "services.recent.disabled.node_offline")
	case !canLaunchBase:
		return tr(c, "services.recent.disabled.unavailable")
	default:
		return ""
	}
}

func (s *viewState) startFromPreset(preset core.ServicePreset) {
	s.startFromPresetWithRestart(preset, "")
}

func (s *viewState) startFromPresetWithRestart(preset core.ServicePreset, restartServiceID string) {
	ctxSize := preset.ContextSize
	if ctxSize <= 0 {
		ctxSize = 8192
	}
	s.launchOrRestartService(core.StandaloneStartRequest{
		PresetName:  strings.TrimSpace(preset.PresetName),
		Model:       preset.Model,
		Engine:      preset.Engine,
		ContextSize: ctxSize,
		Port:        preset.Port,
		LANAccess:   preset.LANAccess,
		GPULayers:   cloneIntPtrUI(preset.GPULayers),
		Threads:     cloneIntPtrUI(preset.Threads),
		ExtraArgs:   append([]string(nil), preset.ExtraArgs...),
	}, restartServiceID)
}

func (s *viewState) requestDeleteRecentPreset(preset core.ServicePreset) {
	if strings.TrimSpace(preset.PresetName) == "" {
		s.deleteRecentPresetNow(preset)
		return
	}
	cp := preset
	s.pendingDeletePreset = &cp
	s.pendingDestructive = destructiveRequest{
		kind: string(destructiveDeletePreset),
		id:   recentPresetUniqueID(preset),
	}
}

func (s *viewState) deletePresetDialog(c *ui.Context) {
	if destructiveKind(s.pendingDestructive.kind) != destructiveDeletePreset || s.pendingDeletePreset == nil {
		if s.pendingDeletePreset != nil && destructiveKind(s.pendingDestructive.kind) != destructiveDeletePreset {
			s.pendingDeletePreset = nil
		}
		return
	}
	preset := *s.pendingDeletePreset
	confirmed := s.destructiveDialogModal(c, destructiveOption{
		kind:         destructiveDeletePreset,
		id:           recentPresetUniqueID(preset),
		label:        tr(c, "services.recent.delete_preset.title"),
		confirmLabel: tr(c, "services.recent.delete_preset.confirm"),
		prompt: trf(c, "services.recent.delete_preset.prompt",
			"name", strings.TrimSpace(preset.PresetName),
			"model", recentPresetDisplayTitle(preset.Model),
		),
	})
	if confirmed {
		s.pendingDeletePreset = nil
		s.deleteRecentPresetNow(preset)
		return
	}
	if destructiveKind(s.pendingDestructive.kind) != destructiveDeletePreset {
		s.pendingDeletePreset = nil
	}
}

func (s *viewState) deleteRecentPresetNow(preset core.ServicePreset) {
	nodeID := s.activeNodeID()
	key := recentPresetKey(preset)
	named := key.PresetName != ""
	toastKey := "services.recent.toast.removed"
	if named {
		toastKey = "services.recent.toast.preset_deleted"
	}

	if s.simulate(previewDeleteServicePreset{nodeID: nodeID, key: key}) {
		s.clearDrawerIfMatchingDeletedPreset(key)
		s.enqueueStatusToast(l10n.TR(toastKey))
		return
	}
	if s.service == nil || s.preview != nil {
		s.removeActiveRecentPresetsLocal([]core.ServicePresetKey{key})
		s.clearDrawerIfMatchingDeletedPreset(key)
		s.enqueueStatusToast(l10n.TR(toastKey))
		return
	}
	if err := s.service.DeleteNodeServicePreset(nodeID, key.Model, key.Engine, key.PresetName); err != nil {
		var apiErr *core.ApiError
		if errors.As(err, &apiErr) && apiErr != nil {
			s.failure = apiErr
			s.failurePage = s.selected
		}
		s.enqueueErrorToast(l10n.TR("services.recent.toast.remove_failed"))
		return
	}
	s.refreshActiveRecentServicesCache()
	s.bumpServiceSnapshotSeq()
	s.clearDrawerIfMatchingDeletedPreset(key)
	s.enqueueStatusToast(l10n.TR(toastKey))
}

func (s *viewState) pruneUnavailableRecentPresets(keys []core.ServicePresetKey) {
	if len(keys) == 0 {
		return
	}
	nodeID := s.activeNodeID()
	if s.simulate(previewPruneServicePresets{nodeID: nodeID, keys: keys}) {
		for _, k := range keys {
			s.clearDrawerIfMatchingDeletedPreset(k)
		}
		s.enqueueStatusToast(l10n.TRf("services.recent.toast.pruned_unavailable", "count", len(keys)))
		return
	}
	if s.service == nil || s.preview != nil {
		removed := s.removeActiveRecentPresetsLocal(keys)
		for _, k := range keys {
			s.clearDrawerIfMatchingDeletedPreset(k)
		}
		if removed > 0 {
			s.enqueueStatusToast(l10n.TRf("services.recent.toast.pruned_unavailable", "count", removed))
		}
		return
	}
	removed, err := s.service.DeleteNodeServicePresets(nodeID, keys)
	if err != nil {
		s.enqueueErrorToast(l10n.TR("services.recent.toast.remove_failed"))
		return
	}
	s.refreshActiveRecentServicesCache()
	s.bumpServiceSnapshotSeq()
	for _, k := range keys {
		s.clearDrawerIfMatchingDeletedPreset(k)
	}
	if removed > 0 {
		s.enqueueStatusToast(l10n.TRf("services.recent.toast.pruned_unavailable", "count", removed))
	}
}

func (s *viewState) clearDrawerIfMatchingDeletedPreset(key core.ServicePresetKey) {
	if !s.serviceParams.open || s.serviceParams.mode != serviceParamsModePreset {
		return
	}
	if strings.TrimSpace(s.serviceParams.model) == key.Model &&
		strings.TrimSpace(s.serviceParams.engine) == key.Engine &&
		strings.TrimSpace(s.serviceParams.presetChoice) == key.PresetName {
		s.serviceParams.open = false
	}
}
