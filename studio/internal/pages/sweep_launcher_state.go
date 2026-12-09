package pages

import (
	"cmp"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

type sweepLauncher struct {
	mode                           string
	combo                          sweepComboLauncher
	selectionKey                   string
	presetChoice, tier, speedFloor string
	baseContext, baseExtraArgs     string
	values                         map[core.RunParamField]map[string]bool
	customValues                   map[core.RunParamField]string
	confirmServices                []string
	plan                           *core.SweepPlan
	planErr                        *core.ApiError
	planKey                        string
}

func (s *viewState) sweepState() *sweepLauncher {
	if s.sweep == nil {
		s.sweep = &sweepLauncher{
			values:       map[core.RunParamField]map[string]bool{},
			customValues: map[core.RunParamField]string{},
			speedFloor:   strconv.Itoa(core.SweepDefaultSpeedFloorTPS),
			mode:         sweepModeCombo,
		}
	}
	if s.sweep.values == nil {
		s.sweep.values = map[core.RunParamField]map[string]bool{}
	}
	if s.sweep.customValues == nil {
		s.sweep.customValues = map[core.RunParamField]string{}
	}
	return s.sweep
}

func (s *viewState) syncSweepSelection() {
	l := s.sweepState()
	if key := s.engine + "\x00" + s.model; l.selectionKey != key {
		l.selectionKey, l.confirmServices = key, nil
	}
	if l.presetChoice == "" {
		return
	}
	for _, p := range s.lookupServicePresets(s.model, s.engine) {
		if strings.TrimSpace(p.PresetName) == l.presetChoice {
			return
		}
	}
	l.presetChoice = ""
}

func (s *viewState) applySweepTier(tier string) {
	l := s.sweepState()
	l.tier = tier
	if tier != "" {
		l.baseContext = ""
		l.baseExtraArgs = stripTierManagedExtraArgs(s.serviceParamsEngineFamily(s.engine), tier, l.baseExtraArgs)
	}
}

func (s *viewState) sweepBaseRequest() core.StandaloneStartRequest {
	s.syncSweepSelection()
	l := s.sweepState()
	rec := int64(8192)
	model, hasModel := s.findModelAsset(s.model)
	if hasModel {
		rec = s.recommendedStandaloneContext(model)
	}
	req := core.StandaloneStartRequest{Model: s.model, Engine: s.engine, ContextSize: rec}
	for _, p := range s.lookupServicePresets(s.model, s.engine) {
		if strings.TrimSpace(p.PresetName) == l.presetChoice {
			req = core.StandaloneStartRequest{
				PresetName: p.PresetName, Model: p.Model, Engine: p.Engine,
				ContextSize: cmp.Or(p.ContextSize, rec), GPULayers: p.GPULayers, Threads: p.Threads,
				ExtraArgs: append([]string(nil), p.ExtraArgs...),
			}
			break
		}
	}
	family := s.serviceParamsEngineFamily(s.engine)
	if l.tier != "" {
		req.ExtraArgs = core.StripTierManagedArgs(family, l.tier, req.ExtraArgs)
		params := core.ParseRunParams(family, req).WithTier(family, l.tier)
		params.ContextSize = s.clampTierContext(model, hasModel, max(rec, core.RunParamsTierMinContext(l.tier)))
		req = params.Apply(family, req)
	}
	if extra, ok := splitExtraArgs(l.baseExtraArgs); ok && len(extra) > 0 {
		req.ExtraArgs = append(append([]string(nil), req.ExtraArgs...), extra...)
	}
	if ctxVal, ok := parseSweepBaseContext(l.baseContext); ok && ctxVal > 0 {
		req.ContextSize = ctxVal
	}
	if cleaned, ok := core.SanitizeExtraArgs(req.ExtraArgs); ok {
		req.ExtraArgs = cleaned
	}
	return core.ParseRunParams(family, req).Apply(family, req)
}

func (s *viewState) sweepAxesAndError() ([]core.SweepAxis, string) {
	l := s.sweepState()
	model, hasModel := s.findModelAsset(s.model)
	return collectSweepAxes(s.serviceParamsEngineFamily(s.engine), l.values, l.customValues, model, hasModel)
}

func collectSweepAxes(family string, values map[core.RunParamField]map[string]bool, custom map[core.RunParamField]string, model core.ModelAsset, hasModel bool) ([]core.SweepAxis, string) {
	var axes []core.SweepAxis
	for _, field := range core.SweepAxesForFamily(family) {
		seen := map[string]bool{}
		var picked []string
		add := func(v string) {
			if k := core.SweepValueKey(field, v); !seen[k] {
				seen[k] = true
				picked = append(picked, v)
			}
		}
		for _, opt := range sweepAxisOptions(field, model, hasModel) {
			if values[field][opt.value] {
				add(opt.value)
			}
		}
		if isNumericSweepAxis(field) {
			if raw := strings.TrimSpace(custom[field]); raw != "" {
				tokens, ok := parseSweepCustomValues(field, raw)
				if !ok {
					return nil, l10n.TRf("sweep.block.custom_axis", "axis", sweepAxisLabel(field))
				}
				for _, tok := range tokens {
					add(core.SweepValueKey(field, tok))
				}
			}
		}
		if len(picked) > 0 {
			axes = append(axes, core.SweepAxis{Field: field, Values: picked})
		}
	}
	return axes, ""
}

func (s *viewState) sweepAxes() []core.SweepAxis { axes, _ := s.sweepAxesAndError(); return axes }

func (s *viewState) sweepHasOrphanedService() bool {
	hasOrphan := func(eng core.EngineState, svcs []core.EngineState) bool {
		if eng.State == "orphaned" {
			return true
		}
		return slices.ContainsFunc(svcs, func(svc core.EngineState) bool { return svc.State == "orphaned" })
	}
	return hasOrphan(s.engineState, s.managedServices) || (s.service != nil && hasOrphan(s.service.Engine(), s.service.ManagedServices()))
}

func (s *viewState) sweepEnvKey() (capturedAt, snapshot string, services []string) {
	dev, eng, svcs := s.device, s.engineState, s.managedServices
	switch {
	case s.remoteView():
		node := s.activeNode()
		dev, eng, svcs = node.DeviceSnapshot, core.EngineState{}, node.Services
	case s.service != nil:
		dev, eng, svcs = s.service.Device(), s.service.Engine(), s.service.ManagedServices()
	}
	services = make([]string, 0, len(svcs)+1)
	if eng.State != "" {
		services = append(services, fmt.Sprintf("%s:%s:%s:%.2f", eng.ServiceID, eng.State, eng.StartedAt, eng.EstimatedMemoryGB))
	}
	for _, svc := range svcs {
		services = append(services, fmt.Sprintf("%s:%s:%s:%.2f", svc.ServiceID, svc.State, svc.StartedAt, svc.EstimatedMemoryGB))
	}
	slices.Sort(services)
	return emptyText(dev.CapturedAt), string(dev.Snapshot), services
}

func (s *viewState) sweepPlanCacheKey(req core.SweepPlanRequest) string {
	model, hasModel := s.findModelAsset(s.model)
	var ctxLimit, memBytes int64
	if hasModel {
		if model.ContextLength != nil {
			ctxLimit = *model.ContextLength
		}
		if mb := model.EffectiveMemoryBytes(); mb != nil {
			memBytes = *mb
		}
	}
	capturedAt, snapshot, svcStates := s.sweepEnvKey()
	raw, _ := json.Marshal(struct {
		Node       string                `json:"node"`
		Req        core.SweepPlanRequest `json:"req"`
		CapturedAt string                `json:"captured_at"`
		Snapshot   string                `json:"snapshot"`
		Services   []string              `json:"services"`
		CtxLimit   int64                 `json:"ctx_limit"`
		MemBytes   int64                 `json:"mem_bytes"`
	}{s.activeNodeID(), req, capturedAt, snapshot, svcStates, ctxLimit, memBytes})
	return string(raw)
}

func (s *viewState) refreshSweepPlan() {
	l := s.sweepState()
	clearPlan := func() { l.planKey, l.plan, l.planErr = "", nil, nil }
	if s.model == "" || s.engine == "" || len(core.SweepAxesForFamily(s.serviceParamsEngineFamily(s.engine))) == 0 {
		clearPlan()
		return
	}
	if _, ok := parseSweepBaseContext(l.baseContext); !ok {
		clearPlan()
		return
	}
	extra, extraOK := splitExtraArgs(l.baseExtraArgs)
	if !extraOK {
		clearPlan()
		return
	}
	if _, cleanOK := core.SanitizeExtraArgs(extra); !cleanOK {
		clearPlan()
		return
	}
	base := s.sweepBaseRequest()
	if (s.remoteView() && core.HasForbiddenRemoteExtraArgs(base.ExtraArgs)) || (!s.remoteView() && core.HasForbiddenStandaloneExtraArgs(base.ExtraArgs)) {
		clearPlan()
		return
	}
	axes, axisErr := s.sweepAxesAndError()
	if axisErr != "" || len(axes) == 0 {
		clearPlan()
		return
	}
	req := core.SweepPlanRequest{Base: base, Axes: axes}
	key := s.sweepPlanCacheKey(req)
	if key == l.planKey {
		return
	}
	l.planKey, l.plan, l.planErr = key, nil, nil
	if s.service == nil {
		family := s.serviceParamsEngineFamily(s.engine)
		model, hasModel := s.findModelAsset(s.model)
		var limit *int64
		if hasModel {
			limit = model.ContextLength
		}
		items, e := core.BuildSweepItems(family, req.Base, req.Axes, limit)
		l.plan, l.planErr = &core.SweepPlan{Family: family, Items: items}, e
		return
	}
	plan, e := s.service.PlanSweepOn(s.activeNodeID(), req)
	l.plan, l.planErr = &plan, e
}

func sweepPendingCount(plan *core.SweepPlan) int {
	n := 0
	if plan != nil {
		for _, it := range plan.Items {
			if it.Status == core.SweepItemPending {
				n++
			}
		}
	}
	return n
}

func (s *viewState) sweepNodeBlockReason() string {
	switch {
	case s.remoteView() && !s.activeNode().Online:
		return l10n.TR("sweep.block.node_offline")
	case s.remoteView():
		return ""
	case s.environmentMissing() || !s.preflightReady():
		return l10n.TR("speed.block.preflight")
	case s.sweepHasOrphanedService():
		return l10n.TR("sweep.block.orphaned")
	}
	return ""
}

func (s *viewState) sweepContinueBlocked(rec core.SweepRecord) bool {
	if nodeID := cmp.Or(rec.NodeID, core.LocalNodeID); nodeID != core.LocalNodeID {
		node, ok := s.findNode(nodeID)
		return !ok || !node.Online
	}
	return s.environmentMissing()
}

func (s *viewState) sweepOnActiveNode(rec core.SweepRecord) bool {
	return cmp.Or(rec.NodeID, core.LocalNodeID) == s.activeNodeID()
}

func (s *viewState) sweepStartBlockReason() string {
	l := s.sweepState()
	if reason := s.sweepNodeBlockReason(); reason != "" {
		return reason
	}
	switch {
	case s.busy:
		return l10n.TR("speed.block.busy")
	case s.engine == "":
		return l10n.TR("sweep.block.select_model")
	case !s.remoteView() && !s.hasSelectedUsableEngine():
		el := s.eligibility(s.engine)
		switch el.State {
		case core.EngineCheckChecking:
			return l10n.TR("speed.block.checking")
		case core.EngineCheckIneligible:
			return human(el.Reason)
		default:
			return l10n.TR("sweep.block.select_model")
		}
	case len(core.SweepAxesForFamily(s.serviceParamsEngineFamily(s.engine))) == 0:
		return l10n.TR("sweep.block.engine_unsupported")
	case s.model == "":
		return l10n.TR("sweep.block.select_model")
	}
	if model, ok := s.findModelAsset(s.model); !ok || !model.Available || !s.compatibleModel(model) {
		return l10n.TR("sweep.block.select_model")
	}
	if _, ok := parseSweepBaseContext(l.baseContext); !ok {
		return l10n.TR("sweep.block.base_context")
	}
	extra, ok := splitExtraArgs(l.baseExtraArgs)
	if !ok {
		return l10n.TR("sweep.block.extra_args")
	}
	if _, cleanOK := core.SanitizeExtraArgs(extra); !cleanOK || core.HasForbiddenStandaloneExtraArgs(s.sweepBaseRequest().ExtraArgs) {
		return l10n.TR("sweep.block.forbidden_extra_args")
	}
	axes, axisErr := s.sweepAxesAndError()
	switch {
	case axisErr != "":
		return axisErr
	case len(axes) == 0:
		return l10n.TR("sweep.block.no_axis")
	case l.planErr != nil:
		return human(l.planErr.Code)
	case sweepPendingCount(l.plan) == 0:
		return l10n.TR("sweep.block.nothing_to_run")
	}
	if _, ok := parseSweepSpeedFloor(l.speedFloor); !ok {
		return l10n.TR("sweep.block.speed_floor")
	}
	return ""
}

type sweepAxisOption struct{ value, label string }

var sweepContextPresets = []int64{1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072}

func isNumericSweepAxis(field core.RunParamField) bool {
	return field == core.SweepAxisContextSize || field == core.RunParamGPULayers || field == core.RunParamThreads || field == core.RunParamGPUMemoryUtil || field == core.RunParamOMLXMaxConc
}

func parseSweepCustomValues(field core.RunParamField, raw string) ([]string, bool) {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\uff0c' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	for _, tok := range parts {
		if !core.ValidSweepValue(field, tok) {
			return nil, false
		}
	}
	return parts, true
}

func sweepCustomPlaceholder(field core.RunParamField) string {
	switch field {
	case core.SweepAxisContextSize:
		return "2048, 6144"
	case core.RunParamGPULayers:
		return "24, 48"
	case core.RunParamThreads:
		return "1, 2"
	case core.RunParamGPUMemoryUtil:
		return "0.75, 0.80"
	case core.RunParamOMLXMaxConc:
		return "2, 6"
	}
	return ""
}

func sweepAxisOptions(field core.RunParamField, model core.ModelAsset, hasModel bool) []sweepAxisOption {
	return sweepAxisOptionsFor(l10n.CurrentLocale(), field, model, hasModel)
}

func sweepAxisOptionsFor(loc string, field core.RunParamField, model core.ModelAsset, hasModel bool) []sweepAxisOption {
	switch field {
	case core.SweepAxisContextSize:
		return sweepContextOptions(model, hasModel)
	case core.RunParamGPULayers:
		return []sweepAxisOption{{"-1", l10n.T(loc, "services.params.gpu_all")}, {"0", l10n.T(loc, "services.params.gpu_cpu")}, {"16", "16"}, {"32", "32"}, {"64", "64"}}
	case core.RunParamThreads:
		if n := runtime.NumCPU(); n <= 1 {
			return []sweepAxisOption{{"1", "1"}}
		} else {
			half := strconv.Itoa(max(1, n/2))
			return []sweepAxisOption{{half, half}, {strconv.Itoa(n), strconv.Itoa(n)}}
		}
	case core.RunParamFlashAttn:
		return []sweepAxisOption{{"on", l10n.T(loc, "sweep.value.on")}, {"off", l10n.T(loc, "sweep.value.off")}}
	case core.RunParamKVCacheType:
		return []sweepAxisOption{{"f16", "f16"}, {"q8_0", "q8_0"}, {"q4_0", "q4_0"}}
	case core.RunParamGPUMemoryUtil:
		return []sweepAxisOption{{"0.85", "85%"}, {"0.90", "90%"}, {"0.95", "95%"}}
	case core.RunParamKVCacheDtype:
		return []sweepAxisOption{{"auto", "auto"}, {"fp8", "fp8"}, {"fp8_e4m3", "fp8_e4m3"}, {"fp8_e5m2", "fp8_e5m2"}}
	case core.RunParamOMLXMaxConc:
		return []sweepAxisOption{{"1", "1"}, {"4", "4"}, {"8", "8"}, {"16", "16"}}
	case core.RunParamOMLXMemGuard:
		return []sweepAxisOption{
			{"safe", l10n.T(loc, "services.params.omlx_mem_guard_safe")},
			{"balanced", l10n.T(loc, "services.params.omlx_mem_guard_balanced")},
			{"aggressive", l10n.T(loc, "services.params.omlx_mem_guard_aggressive")},
		}
	}
	return nil
}

func sweepContextOptions(model core.ModelAsset, hasModel bool) []sweepAxisOption {
	var limit int64
	if hasModel && model.ContextLength != nil && *model.ContextLength > 0 {
		limit = *model.ContextLength
	}
	var vals []int64
	for _, v := range sweepContextPresets {
		if limit == 0 || v <= limit {
			vals = append(vals, v)
		}
	}
	if limit > 0 {
		if !slices.Contains(vals, limit) {
			vals = append(vals, limit)
		}
		if len(vals) < 2 && limit/2 >= 256 && !slices.Contains(vals, limit/2) {
			vals = append(vals, limit/2)
		}
		slices.Sort(vals)
	}
	out := make([]sweepAxisOption, 0, len(vals))
	for _, v := range vals {
		out = append(out, sweepAxisOption{strconv.FormatInt(v, 10), formatContextTokens(v)})
	}
	return out
}
