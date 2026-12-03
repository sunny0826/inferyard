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

type sweepPreviewCache struct {
	selectionKey string
	plan         *core.SweepPlan
	axes         []core.SweepAxis
}

func hasAnySweepAxisInput(values map[core.RunParamField]map[string]bool, custom map[core.RunParamField]string) bool {
	for _, picked := range values {
		for _, on := range picked {
			if on {
				return true
			}
		}
	}
	for _, raw := range custom {
		if strings.TrimSpace(raw) != "" {
			return true
		}
	}
	return false
}

// sweepSelection renders the launcher when the "best config" tab is active in tune-parameters mode.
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

	cols := 2
	if compactLayout(c) {
		cols = 1
	}
	baseBox := ui.Column(c.Key("sweep-base-box")).FillWidth().
		Radius(t.Radius.Inset).Background(t.Color.Sunken.Alpha(.45)).Border(1, t.Color.BorderSubtle).Clip()
	previewCache := ui.Local(baseBox, "sweep-preview-cache", func() sweepPreviewCache {
		return sweepPreviewCache{}
	})
	baseBox.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Row, t.Density.Stack).Background(t.Color.Surface.Alpha(.65)).Children(func() {
			components.Icon(c, remixicon.Settings).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
			ui.Text(c, tr(c, "sweep.section.base")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
			baseReq := s.sweepBaseRequest()
			if labelKey, fixedVal, ok := sweepFixedSlotInfoFor(contextLocale(c), family, baseReq); ok {
				ui.Row(c.Key("sweep-fixed-slot")).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					ui.Text(c, tr(c, labelKey)+": "+fixedVal).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
					inlineBadge(c, tr(c, "sweep.fixed.readonly_badge"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
				})
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		ui.Column(c).FillWidth().Gap(t.Density.Stack).Padding(t.Density.Stack).Children(func() {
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

			presetOpts := []components.NativeSelectOption[string]{{Value: "", Label: tr(c, "sweep.base.default")}}
			for _, p := range s.lookupServicePresets(s.model, s.engine) {
				if name := strings.TrimSpace(p.PresetName); name != "" {
					presetOpts = append(presetOpts, components.NativeSelectOption[string]{Value: name, Label: name})
				}
			}
			prevPreset := l.presetChoice
			ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Stack).Children(func() {
				selectField(c, tr(c, "sweep.base.label"), "", &l.presetChoice, presetOpts)
				monoField(c, tr(c, "sweep.speed_floor.label"), "", "20", "", &l.speedFloor)
				monoField(c, tr(c, "sweep.base.context_label"), "", tr(c, "sweep.base.context_placeholder"), "", &l.baseContext)
				monoField(c, tr(c, "sweep.base.extra_args_label"), "", tr(c, "sweep.base.extra_args_placeholder"), "", &l.baseExtraArgs)
			})
			if l.presetChoice != prevPreset {
				l.baseContext = ""
				l.confirmServices = nil
			}
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			s.reasoningModeView(c)
		})
	})

	model, hasModel := s.findModelAsset(s.model)
	renderSweepAxisSection(c, "", tr(c, "sweep.section.axes"), nil, family, l.values, l.customValues, model, hasModel)
	s.refreshSweepPlan()
	s.sweepPreview(c, previewCache)
	s.sweepStartRow(c)
	return true
}

func (s *viewState) sweepPreview(c *ui.Context, cache *sweepPreviewCache) {
	l := s.sweepState()
	t := tokens(c)
	var plan *core.SweepPlan
	var axes []core.SweepAxis
	stale := false
	hasInput := hasAnySweepAxisInput(l.values, l.customValues)
	if l.plan != nil && l.planErr == nil && len(l.plan.Items) > 0 {
		plan = l.plan
		axes = s.sweepAxes()
		if cache != nil {
			cache.selectionKey = l.selectionKey
			cache.plan = plan
			cache.axes = axes
		}
	} else if l.planErr == nil && hasInput && cache != nil && cache.selectionKey == l.selectionKey && cache.plan != nil && len(cache.plan.Items) > 0 {
		plan = cache.plan
		axes = cache.axes
		stale = true
	} else if cache != nil && (cache.selectionKey != l.selectionKey || !hasInput) {
		cache.plan = nil
		cache.axes = nil
	}
	collapseReveal(c, "sweep-preview-reveal", plan != nil && len(plan.Items) > 0, 0, func() {
		pending := sweepPendingCount(plan)
		summary := trf(c, "sweep.preview.summary", "total", len(plan.Items), "pending", pending, "excluded", len(plan.Items)-pending)
		if eta, ok := s.sweepEstimatedDuration(pending); ok {
			summary += " · " + trf(c, "sweep.preview.eta", "duration", formatDurationFor(contextLocale(c), eta))
		}
		render := func() {
			renderSweepPlanPreview(c, "sweep-preview", summary, len(plan.Items), func(i int) {
				it := plan.Items[i]
				var parts []string
				for _, axis := range axes {
					parts = append(parts, sweepAxisLabelFor(c, axis.Field)+": "+sweepValueSummaryFor(c, axis.Field, it.Values[axis.Field]))
				}
				excluded := it.Status == core.SweepItemExcluded
				detail := ""
				if excluded {
					detail = sweepExcludeLabelFor(c, it.Reason)
					if it.EstimatedGB != nil && it.AvailableGB != nil {
						est, avail := formatSweepMemoryPair(*it.EstimatedGB, *it.AvailableGB)
						detail += " · " + trf(c, "sweep.preview.memory", "estimated", est, "available", avail)
					}
				}
				textColor := t.Color.FgPrimary
				if excluded {
					textColor = t.Color.FgTertiary
				}
				ui.Row(c.Key(fmt.Sprintf("sweep-row-%d", it.Index))).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
					Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.SM).Children(func() {
					ui.Box(c).Width(28).Shrink(0).Children(func() {
						ui.Text(c, fmt.Sprintf("#%d", it.Index+1)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
					})
					ui.Text(c, strings.Join(parts, " · ")).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(textColor).Grow(1).MinWidth(0)
					if excluded {
						inlineBadge(c, detail, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
					} else {
						inlineBadge(c, tr(c, "sweep.item.status.pending"), stateActive, badgeOptions{Size: sizeSM, Style: badgeDot})
					}
				})
			})
		}
		if stale {
			ui.Box(c).FillWidth().Opacity(0.55).Children(render)
			return
		}
		render()
	})
}

func (s *viewState) sweepStartRow(c *ui.Context) {
	l := s.sweepState()
	t := tokens(c)
	active := s.activeSweepID()
	reason := ""
	if active == "" {
		reason = s.sweepStartBlockReason()
		if l.mode == sweepModeCombo {
			reason = s.sweepComboBlockReason()
		}
	}
	showActive := active != ""
	showConfirm := !showActive && len(l.confirmServices) > 0
	showReason := !showActive && reason != ""

	collapseReveal(c, "sweep-start-active", showActive, 0, func() {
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
	})
	collapseReveal(c, "sweep-start-reason", showReason, 0, func() {
		noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: reason})
	})
	collapseReveal(c, "sweep-start-confirm", showConfirm, 0, func() {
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
	})
	if showActive || showConfirm {
		return
	}
	ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
	ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Children(func() {
		if leadingIconButton(c, components.ButtonPrimary, remixicon.Play, tr(c, "sweep.action.start")).Disabled(reason != "").Clicked() {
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
