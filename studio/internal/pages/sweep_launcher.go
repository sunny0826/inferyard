package pages

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

// sweepLauncher holds the "best config" form; values[field] is the set of checked candidates.
type sweepLauncher struct {
	presetChoice, tier, speedFloor string
	values                         map[core.RunParamField]map[string]bool
	confirmServices                []string
	plan                           *core.SweepPlan
	planErr                        *core.ApiError
	planKey                        string
	startedID                      string
}

func (s *viewState) sweepState() *sweepLauncher {
	if s.sweep == nil {
		s.sweep = &sweepLauncher{values: map[core.RunParamField]map[string]bool{}, speedFloor: strconv.Itoa(core.SweepDefaultSpeedFloorTPS)}
	}
	return s.sweep
}

func (s *viewState) sweepBaseRequest() core.StandaloneStartRequest {
	l := s.sweepState()
	req := core.StandaloneStartRequest{Model: s.model, Engine: s.engine, ContextSize: 8192}
	model, hasModel := s.findModelAsset(s.model)
	if hasModel {
		req.ContextSize = s.recommendedStandaloneContext(model)
	}
	for _, p := range s.lookupServicePresets(s.model, s.engine) {
		if strings.TrimSpace(p.PresetName) == l.presetChoice {
			req = core.StandaloneStartRequest{Model: p.Model, Engine: p.Engine, ContextSize: p.ContextSize, GPULayers: p.GPULayers, Threads: p.Threads, ExtraArgs: append([]string(nil), p.ExtraArgs...)}
			break
		}
	}
	if l.tier == "" {
		return req
	}
	family := s.serviceParamsEngineFamily(s.engine)
	params := core.ParseRunParams(family, req).WithTier(family, l.tier)
	params.ContextSize = s.clampTierContext(model, hasModel, max(req.ContextSize, core.RunParamsTierMinContext(l.tier)))
	return params.Apply(family, req)
}

func (s *viewState) sweepAxes() []core.SweepAxis {
	l := s.sweepState()
	var axes []core.SweepAxis
	for _, field := range core.SweepAxesForFamily(s.serviceParamsEngineFamily(s.engine)) {
		var picked []string
		model, hasModel := s.findModelAsset(s.model)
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

// refreshSweepPlan recomputes the preview only when the base or axes changed.
func (s *viewState) refreshSweepPlan() {
	l := s.sweepState()
	req := core.SweepPlanRequest{Base: s.sweepBaseRequest(), Axes: s.sweepAxes()}
	key := fmt.Sprintf("%+v", req)
	if key == l.planKey {
		return
	}
	l.planKey, l.plan, l.planErr = key, nil, nil
	if len(req.Axes) == 0 || s.model == "" || s.engine == "" {
		return
	}
	if s.service == nil {
		family := s.serviceParamsEngineFamily(s.engine)
		items, e := core.BuildSweepItems(family, req.Base, req.Axes, nil)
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
	case s.engine == "" || s.model == "":
		return l10n.TR("sweep.block.select_model")
	case len(l.values) == 0 || len(s.sweepAxes()) == 0:
		return l10n.TR("sweep.block.no_axis")
	case l.planErr != nil:
		return human(l.planErr.Code)
	case sweepPendingCount(l.plan) == 0:
		return l10n.TR("sweep.block.nothing_to_run")
	}
	if _, err := strconv.ParseFloat(strings.TrimSpace(l.speedFloor), 64); err != nil {
		return l10n.TR("sweep.block.speed_floor")
	}
	return ""
}

// sweepSelection renders the launcher when the "best config" tab is active.
func (s *viewState) sweepSelection(c *ui.Context) bool {
	if s.speed == nil || !s.speed.sweep {
		return false
	}
	l := s.sweepState()
	t := tokens(c)
	family := s.serviceParamsEngineFamily(s.engine)
	if s.engine != "" && len(core.SweepAxesForFamily(family)) == 0 {
		noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: tr(c, "sweep.block.engine_unsupported")})
		return true
	}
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
	ui.Text(c, trf(c, "sweep.preview.summary", "total", len(l.plan.Items), "pending", pending, "excluded", len(l.plan.Items)-pending)).
		FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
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
					detail += " · " + trf(c, "sweep.preview.memory", "estimated", fmt.Sprintf("%.1f", *it.EstimatedGB), "available", fmt.Sprintf("%.1f", *it.AvailableGB))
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
	if len(l.confirmServices) > 0 {
		noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact,
			Message: trf(c, "sweep.confirm.services", "services", strings.Join(l.confirmServices, ", ")),
			Actions: func() {
				if outlineButton(c, tr(c, "common.cancel")).Clicked() {
					l.confirmServices = nil
				}
				if primaryButton(c, tr(c, "sweep.confirm.stop_and_start")).Disabled(s.busy).Clicked() {
					s.startSweep(true)
				}
			}})
		return
	}
	reason := s.sweepStartBlockReason()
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
	floor, err := strconv.ParseFloat(strings.TrimSpace(l.speedFloor), 64)
	if err != nil || s.service == nil {
		return
	}
	req := core.SweepStartRequest{Base: s.sweepBaseRequest(), Axes: s.sweepAxes(), ReasoningMode: s.effectiveReasoningMode(), SpeedFloorTPS: floor, StopRunningServices: stopRunning}
	ctx := s.ctx
	s.work(func() (string, *core.ApiError) {
		rec, e := s.service.StartSweep(ctx, req)
		if e != nil && e.Code == "conflict" && e.Details["reason"] == "sweep_services_running" {
			services, _ := e.Details["services"].([]string)
			s.win.Update(func() { l.confirmServices = slices.Clone(services) })
			return "", nil
		}
		if e == nil {
			s.win.Update(func() { l.confirmServices, l.startedID = nil, rec.ID })
			return l10n.TR("sweep.toast.started"), nil
		}
		return "", e
	})
}
