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

func (s *viewState) sweepSelection(c *ui.Context) bool {
	if s.speed == nil || !s.speed.sweep || s.sweepState().mode == sweepModeCombo {
		return false
	}
	s.syncSweepSelection()
	l, t := s.sweepState(), tokens(c)
	family := s.serviceParamsEngineFamily(s.engine)
	if s.engine != "" && len(core.SweepAxesForFamily(family)) == 0 {
		compactNotice(c, stateWarning, tr(c, "sweep.block.engine_unsupported"))
		return true
	}

	baseBox := sweepSectionFrame(c, "sweep-base-box")
	previewCache := ui.Local(baseBox, "sweep-preview-cache", func() sweepPreviewCache { return sweepPreviewCache{} })
	baseBox.Children(func() {
		sweepSectionHeader(c, tr(c, "sweep.section.base"),
			func() { components.Icon(c, remixicon.Settings).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0) },
			func() {
				if labelKey, fixedVal, ok := sweepFixedSlotInfoFor(contextLocale(c), family, s.sweepBaseRequest()); ok {
					hShrink(c.Key("sweep-fixed-slot"), t.Density.Tight, func() {
						captionNum(c, tr(c, labelKey)+": "+fixedVal).SingleLine()
						smBadge(c, tr(c, "sweep.fixed.readonly_badge"), stateNeutral, badgeOutline)
					})
				}
			})
		cardDivider(c)
		vStack(c, t.Density.Stack, func() {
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
			ui.Grid(c).FillWidth().Columns(pick(compactLayout(c), 1, 2)).Gap(t.Density.Stack).Children(func() {
				selectField(c, tr(c, "sweep.base.label"), "", &l.presetChoice, presetOpts)
				monoField(c, tr(c, "sweep.speed_floor.label"), "", "20", "", &l.speedFloor)
				monoField(c, tr(c, "sweep.base.context_label"), "", tr(c, "sweep.base.context_placeholder"), "", &l.baseContext)
				monoField(c, tr(c, "sweep.base.extra_args_label"), "", tr(c, "sweep.base.extra_args_placeholder"), "", &l.baseExtraArgs)
			})
			if l.presetChoice != prevPreset {
				l.baseContext, l.confirmServices = "", nil
			}
			cardDivider(c)
			s.reasoningModeView(c)
		}).Padding(t.Density.Stack)
	})

	model, hasModel := s.findModelAsset(s.model)
	renderSweepAxisSection(c, "", tr(c, "sweep.section.axes"), nil, family, l.values, l.customValues, model, hasModel)
	s.refreshSweepPlan()
	s.sweepPreview(c, previewCache)
	s.sweepStartRow(c)
	return true
}

func (s *viewState) sweepPreview(c *ui.Context, cache *sweepPreviewCache) {
	l, t := s.sweepState(), tokens(c)
	var plan *core.SweepPlan
	var axes []core.SweepAxis
	stale, hasInput := false, hasAnySweepAxisInput(l.values, l.customValues)
	if l.plan != nil && l.planErr == nil && len(l.plan.Items) > 0 {
		plan, axes = l.plan, s.sweepAxes()
		if cache != nil {
			cache.selectionKey, cache.plan, cache.axes = l.selectionKey, plan, axes
		}
	} else if l.planErr == nil && hasInput && cache != nil && cache.selectionKey == l.selectionKey && cache.plan != nil && len(cache.plan.Items) > 0 {
		plan, axes, stale = cache.plan, cache.axes, true
	} else if cache != nil && (cache.selectionKey != l.selectionKey || !hasInput) {
		cache.plan, cache.axes = nil, nil
	}
	var items []core.SweepPlanItem
	summary := ""
	if plan != nil && len(plan.Items) > 0 {
		items = plan.Items
		pending := sweepPendingCount(plan)
		summary = trf(c, "sweep.preview.summary", "total", len(items), "pending", pending, "excluded", len(items)-pending)
		if eta, ok := s.sweepEstimatedDuration(pending); ok {
			summary += " · " + trf(c, "sweep.preview.eta", "duration", formatDurationFor(contextLocale(c), eta))
		}
	}
	renderSweepPreviewBlock(c, "sweep-preview-reveal", "sweep-preview", "sweep-row-", summary, stale, items, func(it core.SweepPlanItem, textColor ui.Color) {
		parts := make([]string, 0, len(axes))
		for _, axis := range axes {
			parts = append(parts, sweepAxisLabelFor(c, axis.Field)+": "+sweepValueSummaryFor(c, axis.Field, it.Values[axis.Field]))
		}
		ui.Text(c, strings.Join(parts, " · ")).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(textColor).Grow(1).MinWidth(0)
	})
}

func (s *viewState) sweepStartRow(c *ui.Context) {
	l, t, active := s.sweepState(), tokens(c), s.activeSweepID()
	reason := ""
	if active == "" {
		reason = pick(l.mode == sweepModeCombo, s.sweepComboBlockReason(), s.sweepStartBlockReason())
	}
	showActive, showConfirm := active != "", active == "" && len(l.confirmServices) > 0
	collapseReveal(c, "sweep-start-active", showActive, 0, func() {
		r := s.sweepResultUI()
		noticeBanner(c, noticeBannerOptions{
			Kind: stateInfo, Size: bannerCompact, Message: tr(c, "sweep.active.running"),
			Actions: func() {
				if _, ok := s.findSweepRecord(active); ok {
					outlineButton(c, tr(c, "sweep.action.view_progress")).OnClick(func() { s.openSweep(active) })
				}
				outlineButton(c, tr(c, "sweep.action.cancel")).Disabled(r.cancellingID == active).OnClick(func() { s.cancelSweep(active) })
			},
		})
	})
	compactNoticeReveal(c, "sweep-start-reason", !showActive && reason != "", 0, stateWarning, reason)
	collapseReveal(c, "sweep-start-confirm", showConfirm, 0, func() {
		noticeBanner(c, noticeBannerOptions{
			Kind: stateWarning, Size: bannerCompact,
			Message: trf(c, "sweep.confirm.services", "services", strings.Join(l.confirmServices, ", ")),
			Actions: func() {
				outlineButton(c, tr(c, "common.cancel")).OnClick(func() { l.confirmServices = nil })
				primaryButton(c, tr(c, "sweep.confirm.stop_and_start")).Disabled(reason != "").OnClick(func() { s.startSweep(true) })
			},
		})
	})
	collapseReveal(c, "sweep-start-submit", !showActive && !showConfirm, t.Density.CardGap, func() {
		cardDivider(c)
		ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Children(func() {
			leadingIconButton(c, components.ButtonPrimary, remixicon.Play, tr(c, "sweep.action.start")).Disabled(reason != "").OnClick(func() { s.startSweep(false) })
		})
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
		items, ok := buildPreviewSweepItems(l.plan.Items, 0)
		if !ok {
			return
		}
		s.openPreviewSweep(core.SweepRecord{
			SchemaVersion: 1, ID: "previewlive00001", NodeID: core.LocalNodeID, State: core.SweepStateRunning,
			CreatedAt: "2026-11-30T10:30:00Z", UpdatedAt: "2026-11-30T10:30:05Z",
			Family: l.plan.Family, Bundle: core.SweepBundle, ReasoningMode: s.effectiveReasoningMode(),
			SpeedFloorTPS: floor, Base: s.sweepBaseRequest(), Axes: axes, Items: items,
		})
		return
	}
	s.submitSweep(core.SweepStartRequest{
		Base: s.sweepBaseRequest(), Axes: axes, ReasoningMode: s.effectiveReasoningMode(),
		SpeedFloorTPS: floor, StopRunningServices: stopRunning, ConfirmedStopServices: confirmed,
	})
}

func (s *viewState) openPreviewSweep(rec core.SweepRecord) {
	s.sweepState().confirmServices = nil
	s.upsertSweepRecord(rec)
	s.openSweep(rec.ID)
	s.enqueueStatusToast(l10n.TR("sweep.toast.started"))
}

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

func (s *viewState) renderSweepBundlePill(c *ui.Context) {
	t := tokens(c)
	hShrink(c, t.Density.Tight, func() {
		components.Icon(c, remixicon.SlidersHorizontal).Size(13, 13).TextColor(t.Color.FgSecondary)
		captionNum(c, trf(c, "sweep.bundle.summary", "bundle", core.SweepBundle)).SingleLine()
	}).Padding(t.Density.Tight, t.Density.Stack).Radius(t.Radius.Full).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle)
}

func sweepCheckIndicatorSized(c *ui.Context, checked bool, boxSize, iconSize, rad float32) {
	t := tokens(c)
	if checked {
		fill := t.Color.Active.Solid
		ui.Box(c).Size(boxSize, boxSize).Radius(rad).Shrink(0).Background(fill).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			components.Icon(c, remixicon.Check).Size(iconSize, iconSize).TextColor(solidContrastFg(fill)).Role(ui.RoleNone)
		})
		return
	}
	ui.Box(c).Size(boxSize, boxSize).Radius(rad).Shrink(0).Background(t.Color.Surface).Border(1, t.Color.BorderStrong)
}

func sweepCheckIndicator(c *ui.Context, checked bool) {
	sweepCheckIndicatorSized(c, checked, 15, 11, max(float32(4), tokens(c).Radius.SM-1))
}

func applySweepSelectableStyle(c *ui.Context, el ui.Element, selected bool, hoverBorder, defaultBorder ui.Color) {
	t := tokens(c)
	switch {
	case selected:
		scale := stateScale(c, stateActive)
		el.Background(scale.SubtleBg).Border(1, pick(c.Preferences().HighContrast, scale.Solid, scale.Border))
	case el.Pressed():
		el.Background(t.Color.SurfacePressed).Border(1, t.Color.BorderStrong)
	case el.Hovered():
		el.Background(t.Color.SurfaceHover).Border(1, hoverBorder)
	default:
		el.Background(t.Color.Surface).Border(1, defaultBorder)
	}
}

func sweepOptionChip(c *ui.Context, key, label string, checked *bool) {
	t, scale := tokens(c), stateScale(c, stateActive)
	chip := ui.CheckboxBase(c.Key(key), checked).Label(label).Shrink(0).AlignItems(ui.Center).
		Gap(t.Density.Tight).MinHeight(28).Padding(t.Density.Tight, t.Density.Row+2).Radius(t.Radius.Control)
	applySweepSelectableStyle(c, chip, *checked, t.Color.BorderStrong, t.Color.BorderDefault)
	labelW := boldStableWidth(c, label, t.Type.Caption)
	chip.Children(func() {
		sweepCheckIndicatorSized(c, *checked, 12, 9, 3)
		ui.Box(c).MinWidth(labelW).Children(func() {
			txt := ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(pick(*checked, scale.Fg, t.Color.FgPrimary)).SingleLine()
			if *checked {
				txt.Bold()
			}
		})
	})
}

func sweepAssetCheckRow(c *ui.Context, key, a11yLabel, title string, checked *bool, leading, trailing func()) {
	t := tokens(c)
	row := ui.CheckboxBase(c.Key(key), checked).Label(a11yLabel).FillWidth().AlignItems(ui.Center).
		Gap(t.Density.Row).Padding(t.Density.Tight+2, t.Density.Row).Radius(t.Radius.Control)
	applySweepSelectableStyle(c, row, *checked, t.Color.BorderDefault, t.Color.BorderSubtle)
	var txt ui.Element
	row.Children(func() {
		sweepCheckIndicator(c, *checked)
		if leading != nil {
			leading()
		}
		txt = ui.Text(c, title).FontSize(t.Type.Caption).TextColor(pick(*checked, t.Color.FgPrimary, t.Color.FgSecondary)).SingleLine().Grow(1).MinWidth(0)
		if *checked {
			txt.Bold()
		}
		if trailing != nil {
			trailing()
		}
	})
	tooltipOnParentIfTruncated(c, row, txt, title, title, t.Type.Caption, pick(*checked, 700, 400))
}

func sweepSectionHeader(c *ui.Context, title string, leading, trailing func()) {
	t := tokens(c)
	hRow(c, t.Density.Row, func() {
		if leading != nil {
			leading()
		}
		balancedText(c, title).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
		if trailing != nil {
			trailing()
		}
	}).Padding(t.Density.Row, t.Density.Stack).Background(t.Color.Surface.Alpha(.65))
}

func sweepSectionFrame(c *ui.Context, key string) ui.Element {
	t := tokens(c)
	return ui.Column(c.Key(key)).FillWidth().MinWidth(0).
		Radius(t.Radius.Inset).Background(t.Color.Sunken.Alpha(.45)).Border(1, t.Color.BorderSubtle).Clip()
}

func sweepPlanExcludeDetail(c *ui.Context, status, reason string, estGB, availGB *float64) string {
	if status != core.SweepItemExcluded || reason == "" {
		return ""
	}
	detail := sweepExcludeLabelFor(c, reason)
	if estGB != nil && availGB != nil {
		est, avail := formatSweepMemoryPair(*estGB, *availGB)
		detail += " · " + trf(c, "sweep.preview.memory", "estimated", est, "available", avail)
	}
	return detail
}

func renderSweepPreviewBlock(c *ui.Context, revealKey, previewKey, rowKeyPrefix, summary string, stale bool, items []core.SweepPlanItem, bodyFn func(core.SweepPlanItem, ui.Color)) {
	t := tokens(c)
	collapseReveal(c, revealKey, len(items) > 0, 0, func() {
		render := func() {
			renderSweepPlanPreview(c, previewKey, summary, len(items), func(i int) {
				it := items[i]
				excluded := it.Status == core.SweepItemExcluded
				hWrap(c.Key(fmt.Sprintf("%s%d", rowKeyPrefix, it.Index)), t.Density.Row, func() {
					ui.Box(c).Width(28).Shrink(0).Children(func() { mutedNum(c, fmt.Sprintf("#%d", it.Index+1)).SingleLine() })
					bodyFn(it, pick(excluded, t.Color.FgTertiary, t.Color.FgPrimary))
					if excluded {
						smBadge(c, sweepPlanExcludeDetail(c, it.Status, it.Reason, it.EstimatedGB, it.AvailableGB), stateNeutral, badgeOutline)
					} else {
						smBadge(c, tr(c, "sweep.item.status.pending"), stateActive, badgeDot)
					}
				}).Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.SM)
			})
		}
		if stale {
			ui.Box(c).FillWidth().Opacity(0.55).Children(render)
			return
		}
		render()
	})
}

func buildPreviewSweepItems(planItems []core.SweepPlanItem, round int) ([]core.SweepItem, bool) {
	items := make([]core.SweepItem, len(planItems))
	running := false
	for i, pi := range planItems {
		items[i] = core.SweepItem{SweepPlanItem: pi, Round: round}
		if !running && pi.Status == core.SweepItemPending {
			items[i].Status, running = core.SweepItemRunning, true
		}
	}
	return items, running
}

func renderSweepAxisSection(c *ui.Context, keyPrefix, title string, leading func(), family string, values map[core.RunParamField]map[string]bool, custom map[core.RunParamField]string, model core.ModelAsset, hasModel bool) {
	fields := core.SweepAxesForFamily(family)
	if len(fields) == 0 {
		return
	}
	t, compact := tokens(c), compactLayout(c)
	sweepSectionFrame(c, keyPrefix+"sweep-axes-box").Children(func() {
		if leading == nil {
			leading = func() {
				components.Icon(c, remixicon.SlidersHorizontal).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
			}
		}
		sweepSectionHeader(c, title, leading, nil)
		for idx, field := range fields {
			cardDivider(c)
			axisTitle := sweepAxisLabelFor(c, field)
			renderOptions := func() {
				ui.Row(c.Key(keyPrefix + "sweep-axis-" + string(field))).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).
					Gap(t.Density.Tight + 2).Role(ui.RoleGroup).Label(axisTitle).Children(func() {
					for _, opt := range sweepAxisOptionsFor(contextLocale(c), field, model, hasModel) {
						if values[field] == nil {
							values[field] = map[string]bool{}
						}
						checked := values[field][opt.value]
						sweepOptionChip(c, fmt.Sprintf("%s%s-%s-%d", keyPrefix, field, opt.value, idx), opt.label, &checked)
						values[field][opt.value] = checked
					}
					if isNumericSweepAxis(field) {
						v, placeholder := custom[field], trf(c, "sweep.axis.custom_placeholder", "example", sweepCustomPlaceholder(field))
						components.TextBox(c.Key(keyPrefix+"sweep-custom-"+string(field)), &v, components.TextBoxOptions{}).
							Radius(t.Radius.Control).MinHeight(28).Padding(t.Density.Tight, t.Density.Row).
							FontSize(t.Type.Caption).Width(204).MaxWidthPercent(100).
							Placeholder(placeholder).Label(axisTitle + " · " + placeholder)
						custom[field] = v
					}
				})
			}
			if compact {
				vStack(c, t.Density.Tight, func() {
					balancedText(c, axisTitle).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary)
					renderOptions()
				}).Padding(t.Density.Row, t.Density.Stack)
			} else {
				hRow(c, t.Density.Stack, func() {
					ui.Box(c).Width(c.Theme().Rem(9.2)).Shrink(0).Children(func() {
						balancedText(c, axisTitle).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary)
					})
					renderOptions()
				}).Padding(t.Density.Row, t.Density.Stack)
			}
		}
	})
}

func renderSweepPlanPreview(c *ui.Context, key, summary string, count int, rowFn func(i int)) {
	if count == 0 {
		return
	}
	t := tokens(c)
	ui.Column(c.Key(key)).FillWidth().MinHeight(120).Transition(sizeHeightTransition(c)).
		Radius(t.Radius.Inset).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Clip().Children(func() {
		hWrap(c, t.Density.Row, func() {
			components.Icon(c, remixicon.List).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
			ui.Text(c, tr(c, "sweep.section.preview")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Shrink(0).SingleLine()
			ui.Box(c).Grow(1)
			prettyText(c, summary).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		}).Padding(t.Density.Row, t.Density.Stack).Background(t.Color.Surface)
		cardDivider(c)
		components.ScrollView(c, components.ScrollViewOptions{}).FillWidth().MaxHeight(220).Children(func() {
			vStack(c, 2, func() {
				for i := range count {
					rowFn(i)
				}
			}).Padding(t.Density.Tight, t.Density.Row)
		})
	})
}
