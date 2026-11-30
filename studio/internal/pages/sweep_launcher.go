package pages

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/l10n"
)

// sweepLauncher holds the "best config" form; values[field] is the set of checked candidates.
type sweepLauncher struct {
	selectionKey                   string
	presetChoice, tier, speedFloor string
	baseContext, baseExtraArgs     string
	values                         map[core.RunParamField]map[string]bool
	confirmServices                []string
	plan                           *core.SweepPlan
	planErr                        *core.ApiError
	planKey                        string
}

func (s *viewState) sweepState() *sweepLauncher {
	if s.sweep == nil {
		s.sweep = &sweepLauncher{values: map[core.RunParamField]map[string]bool{}, speedFloor: strconv.Itoa(core.SweepDefaultSpeedFloorTPS)}
	}
	return s.sweep
}

// syncSweepSelection clears stale confirmation and invalid preset choices after model/engine changes.
func (s *viewState) syncSweepSelection() {
	l := s.sweepState()
	key := s.engine + "\x00" + s.model
	if l.selectionKey != key {
		l.selectionKey = key
		l.confirmServices = nil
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
			ctxSize := p.ContextSize
			if ctxSize <= 0 {
				ctxSize = rec
			}
			req = core.StandaloneStartRequest{
				PresetName:  p.PresetName,
				Model:       p.Model,
				Engine:      p.Engine,
				ContextSize: ctxSize,
				GPULayers:   p.GPULayers,
				Threads:     p.Threads,
				ExtraArgs:   append([]string(nil), p.ExtraArgs...),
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
	if ctxVal, ok := parseSweepBaseContext(l.baseContext); ok && ctxVal > 0 {
		req.ContextSize = ctxVal
	}
	if extra, ok := splitExtraArgs(l.baseExtraArgs); ok && len(extra) > 0 {
		req.ExtraArgs = append(append([]string(nil), req.ExtraArgs...), extra...)
	}
	return req
}

func (s *viewState) sweepAxes() []core.SweepAxis {
	l := s.sweepState()
	var axes []core.SweepAxis
	model, hasModel := s.findModelAsset(s.model)
	for _, field := range core.SweepAxesForFamily(s.serviceParamsEngineFamily(s.engine)) {
		var picked []string
		for _, opt := range sweepAxisOptions(field, model, hasModel) {
			if l.values[field][opt.value] {
				picked = append(picked, opt.value)
			}
		}
		if len(picked) > 0 {
			axes = append(axes, core.SweepAxis{Field: field, Values: picked})
		}
	}
	return axes
}

func (s *viewState) sweepPlanCacheKey(req core.SweepPlanRequest) string {
	dev := s.device
	if s.service != nil {
		dev = s.service.Device()
	}
	model, hasModel := s.findModelAsset(s.model)
	var ctxLimit, sizeBytes int64
	if hasModel {
		if model.ContextLength != nil {
			ctxLimit = *model.ContextLength
		}
		if model.SizeBytes != nil {
			sizeBytes = *model.SizeBytes
		}
	}
	svcStates := make([]string, 0, len(s.managedServices)+1)
	if s.engineState.State != "" {
		svcStates = append(svcStates, s.engineState.ServiceID+":"+s.engineState.State)
	}
	for _, svc := range s.managedServices {
		svcStates = append(svcStates, svc.ServiceID+":"+svc.State)
	}
	slices.Sort(svcStates)
	raw, _ := json.Marshal(struct {
		Req        core.SweepPlanRequest `json:"req"`
		CapturedAt string                `json:"captured_at"`
		Snapshot   string                `json:"snapshot"`
		Services   []string              `json:"services"`
		CtxLimit   int64                 `json:"ctx_limit"`
		SizeBytes  int64                 `json:"size_bytes"`
	}{
		Req:        req,
		CapturedAt: emptyText(dev.CapturedAt),
		Snapshot:   string(dev.Snapshot),
		Services:   svcStates,
		CtxLimit:   ctxLimit,
		SizeBytes:  sizeBytes,
	})
	return string(raw)
}

// refreshSweepPlan recomputes the preview only when base, axes, hardware or model state changed.
func (s *viewState) refreshSweepPlan() {
	l := s.sweepState()
	req := core.SweepPlanRequest{Base: s.sweepBaseRequest(), Axes: s.sweepAxes()}
	key := s.sweepPlanCacheKey(req)
	if key == l.planKey {
		return
	}
	l.planKey, l.plan, l.planErr = key, nil, nil
	if len(req.Axes) == 0 || s.model == "" || s.engine == "" {
		return
	}
	if _, ok := parseSweepBaseContext(l.baseContext); !ok {
		return
	}
	if _, ok := splitExtraArgs(l.baseExtraArgs); !ok {
		return
	}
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
	plan, e := s.service.PlanSweep(req)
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

func (s *viewState) sweepStartBlockReason() string {
	l := s.sweepState()
	switch {
	case s.environmentMissing() || !s.preflightReady():
		return l10n.TR("speed.block.preflight")
	case s.busy:
		return l10n.TR("speed.block.busy")
	case s.engineState.State == "orphaned":
		return l10n.TR("speed.block.orphaned")
	case s.engine == "":
		return l10n.TR("sweep.block.select_model")
	case !s.hasSelectedUsableEngine():
		el := s.eligibility(s.engine)
		switch el.State {
		case core.EngineCheckChecking:
			return l10n.TR("speed.block.engine_checking")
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
	if _, ok := splitExtraArgs(l.baseExtraArgs); !ok {
		return l10n.TR("sweep.block.extra_args")
	}
	switch {
	case len(l.values) == 0 || len(s.sweepAxes()) == 0:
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

// sweepSelection renders the launcher when the "best config" tab is active.
func (s *viewState) sweepSelection(c *ui.Context) bool {
	if s.speed == nil || !s.speed.sweep || s.remoteView() {
		return false
	}
	s.syncSweepSelection()
	l := s.sweepState()
	t := tokens(c)
	family := s.serviceParamsEngineFamily(s.engine)
	if s.engine != "" && len(core.SweepAxesForFamily(family)) == 0 {
		noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: tr(c, "sweep.block.engine_unsupported")})
		return true
	}
	applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
		components.Icon(c, reicon.SlidersHorizontal).Size(14, 14).TextColor(t.Color.FgSecondary)
		ui.Text(c, trf(c, "sweep.bundle.summary", "bundle", core.SweepBundle)).
			FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
	})
	s.reasoningModeView(c)

	presetOpts := []components.NativeSelectOption[string]{{Value: "", Label: tr(c, "sweep.base.default")}}
	for _, p := range s.lookupServicePresets(s.model, s.engine) {
		if name := strings.TrimSpace(p.PresetName); name != "" {
			presetOpts = append(presetOpts, components.NativeSelectOption[string]{Value: name, Label: name})
		}
	}
	selectField(c, tr(c, "sweep.base.label"), "", &l.presetChoice, presetOpts)
	segmentedField(c, tr(c, "sweep.tier.label"), "", &l.tier, []components.NativeSelectOption[string]{
		{Value: "", Label: tr(c, "sweep.tier.none")},
		{Value: serviceParamsTierBalanced, Label: tr(c, "services.params.tier.balanced")},
		{Value: serviceParamsTierMemory, Label: tr(c, "services.params.tier.memory")},
		{Value: serviceParamsTierThroughput, Label: tr(c, "services.params.tier.throughput")},
	})
	monoField(c, tr(c, "sweep.base.context_label"), "", tr(c, "sweep.base.context_placeholder"), "", &l.baseContext)
	monoField(c, tr(c, "sweep.base.extra_args_label"), "", tr(c, "sweep.base.extra_args_placeholder"), "", &l.baseExtraArgs)

	baseReq := s.sweepBaseRequest()
	if labelKey, fixedVal, ok := sweepFixedSlotInfo(family, baseReq); ok {
		ui.Field(c, tr(c, labelKey), func() {
			ui.Row(c.Key("sweep-fixed-slot")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, fixedVal).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
				inlineBadge(c, tr(c, "sweep.fixed.readonly_badge"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
			})
		})
	}

	model, hasModel := s.findModelAsset(s.model)
	for _, field := range core.SweepAxesForFamily(family) {
		ui.Field(c, sweepAxisLabel(field), func() {
			ui.Row(c.Key("sweep-axis-" + string(field))).FillWidth().Wrap().Gap(t.Density.Row).Children(func() {
				for _, opt := range sweepAxisOptions(field, model, hasModel) {
					if l.values[field] == nil {
						l.values[field] = map[string]bool{}
					}
					checked := l.values[field][opt.value]
					components.Checkbox(c, &checked, opt.label)
					l.values[field][opt.value] = checked
				}
			})
		})
	}
	monoField(c, tr(c, "sweep.speed_floor.label"), "", "20", "", &l.speedFloor)
	s.refreshSweepPlan()
	s.sweepPreview(c)
	s.sweepStartRow(c)
	return true
}

func (s *viewState) sweepPreview(c *ui.Context) {
	l := s.sweepState()
	t := tokens(c)
	if l.plan == nil || l.planErr != nil {
		return
	}
	pending := sweepPendingCount(l.plan)
	summary := trf(c, "sweep.preview.summary", "total", len(l.plan.Items), "pending", pending, "excluded", len(l.plan.Items)-pending)
	if eta, ok := s.sweepEstimatedDuration(pending); ok {
		summary += " · " + trf(c, "sweep.preview.eta", "duration", formatDuration(eta))
	}
	ui.Text(c, summary).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
	applyMaterial(c, ui.Column(c.Key("sweep-preview")).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
		axes := s.sweepAxes()
		for _, it := range l.plan.Items {
			var parts []string
			for _, axis := range axes {
				parts = append(parts, sweepValueSummary(axis.Field, it.Values[axis.Field]))
			}
			detail := ""
			if it.Status == core.SweepItemExcluded {
				detail = sweepExcludeLabel(it.Reason)
				if it.EstimatedGB != nil && it.AvailableGB != nil {
					est, avail := formatSweepMemoryPair(*it.EstimatedGB, *it.AvailableGB)
					detail += " · " + trf(c, "sweep.preview.memory", "estimated", est, "available", avail)
				}
			}
			ui.Row(c.Key(fmt.Sprintf("sweep-row-%d", it.Index))).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, strings.Join(parts, " · ")).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
				if detail != "" {
					inlineBadge(c, detail, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
				}
			})
		}
	})
}

func (s *viewState) sweepStartRow(c *ui.Context) {
	l := s.sweepState()
	t := tokens(c)
	if active := s.activeSweepID(); active != "" {
		noticeBanner(c, noticeBannerOptions{Kind: stateInfo, Size: bannerCompact, Message: tr(c, "sweep.active.running")})
		return
	}
	reason := s.sweepStartBlockReason()
	if len(l.confirmServices) > 0 {
		if reason != "" {
			noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: reason})
		}
		noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact,
			Message: trf(c, "sweep.confirm.services", "services", strings.Join(l.confirmServices, ", ")),
			Actions: func() {
				if outlineButton(c, tr(c, "common.cancel")).Clicked() {
					l.confirmServices = nil
				}
				if primaryButton(c, tr(c, "sweep.confirm.stop_and_start")).Disabled(reason != "").Clicked() {
					s.startSweep(true)
				}
			}})
		return
	}
	if reason != "" {
		noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: reason})
	}
	ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
	ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Children(func() {
		if primaryButton(c, tr(c, "sweep.action.start")).Disabled(reason != "").Clicked() {
			s.startSweep(false)
		}
	})
}

func (s *viewState) activeSweepID() string {
	if s.service == nil {
		return ""
	}
	return s.service.ActiveSweepID()
}

func (s *viewState) startSweep(stopRunning bool) {
	l := s.sweepState()
	floor, ok := parseSweepSpeedFloor(l.speedFloor)
	if !ok || s.service == nil {
		return
	}
	var confirmed []string
	if stopRunning {
		confirmed = slices.Clone(l.confirmServices)
	}
	req := core.SweepStartRequest{
		Base:                  s.sweepBaseRequest(),
		Axes:                  s.sweepAxes(),
		ReasoningMode:         s.effectiveReasoningMode(),
		SpeedFloorTPS:         floor,
		StopRunningServices:   stopRunning,
		ConfirmedStopServices: confirmed,
	}
	ctx := s.ctx
	s.work(func() (string, *core.ApiError) {
		_, e := s.service.StartSweep(ctx, req)
		if e != nil && e.Code == "conflict" && e.Details["reason"] == "sweep_services_running" {
			services, _ := e.Details["services"].([]string)
			s.updateView(func() { l.confirmServices = slices.Clone(services) })
			return "", nil
		}
		if e == nil {
			s.updateView(func() { l.confirmServices = nil })
			return l10n.TR("sweep.toast.started"), nil
		}
		return "", e
	})
}
