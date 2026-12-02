package pages

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

// sweepSelection renders the launcher when the "best config" tab is active.
func (s *viewState) sweepSelection(c *ui.Context) bool {
	if s.speed == nil || !s.speed.sweep || s.sweepState().mode == sweepModeCombo {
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
		components.Icon(c, remixicon.SlidersHorizontal).Size(14, 14).TextColor(t.Color.FgSecondary)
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
	prevPreset := l.presetChoice
	selectField(c, tr(c, "sweep.base.label"), "", &l.presetChoice, presetOpts)
	if l.presetChoice != prevPreset {
		l.baseContext = ""
		l.confirmServices = nil
	}
	prevTier := l.tier
	segmentedField(c, tr(c, "sweep.tier.label"), "", &l.tier, []components.NativeSelectOption[string]{
		{Value: "", Label: tr(c, "sweep.tier.none")},
		{Value: serviceParamsTierBalanced, Label: tr(c, "services.params.tier.balanced")},
		{Value: serviceParamsTierMemory, Label: tr(c, "services.params.tier.memory")},
		{Value: serviceParamsTierThroughput, Label: tr(c, "services.params.tier.throughput")},
	})
	if l.tier != prevTier {
		s.applySweepTier(l.tier)
	}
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
	renderSweepAxisFields(c, "", family, l.values, l.customValues, model, hasModel)
	monoField(c, tr(c, "sweep.speed_floor.label"), "", "20", "", &l.speedFloor)
	s.refreshSweepPlan()
	s.sweepPreview(c)
	s.sweepStartRow(c)
	return true
}

// renderSweepAxisFields draws one checkbox row per tunable field plus a custom box for numeric fields.
func renderSweepAxisFields(c *ui.Context, keyPrefix, family string, values map[core.RunParamField]map[string]bool, custom map[core.RunParamField]string, model core.ModelAsset, hasModel bool) {
	t := tokens(c)
	for _, field := range core.SweepAxesForFamily(family) {
		ui.Field(c, sweepAxisLabel(field), func() {
			ui.Column(c.Key(keyPrefix + "sweep-axis-" + string(field))).FillWidth().Gap(t.Density.Tight).Children(func() {
				ui.Row(c).FillWidth().Wrap().Gap(t.Density.Row).Children(func() {
					for _, opt := range sweepAxisOptions(field, model, hasModel) {
						if values[field] == nil {
							values[field] = map[string]bool{}
						}
						checked := values[field][opt.value]
						components.Checkbox(c, &checked, opt.label)
						values[field][opt.value] = checked
					}
				})
				if isNumericSweepAxis(field) {
					v := custom[field]
					studioTextBox(c.Key(keyPrefix+"sweep-custom-"+string(field)), &v).
						Placeholder(trf(c, "sweep.axis.custom_placeholder", "example", sweepCustomPlaceholder(field))).
						FillWidth()
					custom[field] = v
				}
			})
		})
	}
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
		r := s.sweepResultUI()
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateInfo,
			Size:    bannerCompact,
			Message: tr(c, "sweep.active.running"),
			Actions: func() {
				if _, ok := s.findSweepRecord(active); ok {
					if outlineButton(c, tr(c, "sweep.action.view_progress")).Clicked() {
						s.openSweep(active)
					}
				}
				if outlineButton(c, tr(c, "sweep.action.cancel")).Disabled(r.cancellingID == active).Clicked() {
					s.cancelSweep(active)
				}
			},
		})
		return
	}
	reason := s.sweepStartBlockReason()
	if l.mode == sweepModeCombo {
		reason = s.sweepComboBlockReason()
	}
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
	if !ok {
		return
	}
	var confirmed []string
	if stopRunning {
		confirmed = slices.Clone(l.confirmServices)
	}
	if l.mode == sweepModeCombo {
		s.startSweepCombo(floor, confirmed, stopRunning)
		return
	}
	axes, axisErr := s.sweepAxesAndError()
	if axisErr != "" || len(axes) == 0 {
		return
	}
	if s.preview != nil {
		if l.plan == nil || l.planErr != nil {
			return
		}
		items := make([]core.SweepItem, len(l.plan.Items))
		markedRunning := false
		for i, pi := range l.plan.Items {
			item := core.SweepItem{SweepPlanItem: pi}
			if !markedRunning && item.Status == core.SweepItemPending {
				item.Status = core.SweepItemRunning
				markedRunning = true
			}
			items[i] = item
		}
		if !markedRunning {
			return
		}
		s.openPreviewSweep(core.SweepRecord{
			SchemaVersion: 1,
			ID:            "previewlive00001",
			NodeID:        core.LocalNodeID,
			State:         core.SweepStateRunning,
			CreatedAt:     "2026-11-30T10:30:00Z",
			UpdatedAt:     "2026-11-30T10:30:05Z",
			Family:        l.plan.Family,
			Bundle:        core.SweepBundle,
			ReasoningMode: s.effectiveReasoningMode(),
			SpeedFloorTPS: floor,
			Base:          s.sweepBaseRequest(),
			Axes:          axes,
			Items:         items,
		})
		return
	}
	s.submitSweep(core.SweepStartRequest{
		Base:                  s.sweepBaseRequest(),
		Axes:                  axes,
		ReasoningMode:         s.effectiveReasoningMode(),
		SpeedFloorTPS:         floor,
		StopRunningServices:   stopRunning,
		ConfirmedStopServices: confirmed,
	})
}

func (s *viewState) openPreviewSweep(rec core.SweepRecord) {
	s.sweepState().confirmServices = nil
	s.upsertSweepRecord(rec)
	s.openSweep(rec.ID)
	s.enqueueStatusToast(l10n.TR("sweep.toast.started"))
}

// submitSweep starts a batch, or asks to confirm stopping the services the node is running.
func (s *viewState) submitSweep(req core.SweepStartRequest) {
	if s.service == nil {
		return
	}
	l := s.sweepState()
	if s.remoteView() {
		req.NodeID = s.activeNodeID()
	}
	ctx := s.ctx
	s.work(func() (string, *core.ApiError) {
		rec, e := s.service.StartSweep(ctx, req)
		if e != nil && e.Code == "conflict" && e.Details["reason"] == "sweep_services_running" {
			services, _ := e.Details["services"].([]string)
			s.updateView(func() { l.confirmServices = slices.Clone(services) })
			return "", nil
		}
		if e == nil {
			s.updateView(func() {
				l.confirmServices = nil
				s.upsertSweepRecord(rec)
				s.openSweep(rec.ID)
			})
			return l10n.TR("sweep.toast.started"), nil
		}
		return "", e
	})
}
