package pages

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) renderSweepBundlePill(c *ui.Context) {
	t := tokens(c)
	ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).
		Padding(t.Density.Tight, t.Density.Stack).Radius(t.Radius.Full).
		Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Children(func() {
		components.Icon(c, remixicon.SlidersHorizontal).Size(13, 13).TextColor(t.Color.FgSecondary)
		ui.Text(c, trf(c, "sweep.bundle.summary", "bundle", core.SweepBundle)).
			FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
	})
}

func sweepCheckIndicatorSized(c *ui.Context, checked bool, boxSize, iconSize, rad float32) {
	t := tokens(c)
	if checked {
		fill := t.Color.Active.Solid
		ui.Box(c).Size(boxSize, boxSize).Radius(rad).Shrink(0).
			Background(fill).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			components.Icon(c, remixicon.Check).Size(iconSize, iconSize).TextColor(solidContrastFg(fill)).Role(ui.RoleNone)
		})
		return
	}
	ui.Box(c).Size(boxSize, boxSize).Radius(rad).Shrink(0).
		Background(t.Color.Surface).Border(1, t.Color.BorderStrong)
}

func sweepCheckIndicator(c *ui.Context, checked bool) {
	sweepCheckIndicatorSized(c, checked, 15, 11, max(float32(4), tokens(c).Radius.SM-1))
}

func applySweepSelectableStyle(c *ui.Context, el ui.Element, selected bool, hoverBorder, defaultBorder ui.Color) {
	t := tokens(c)
	switch {
	case selected:
		scale := stateScale(c, stateActive)
		border := scale.Border
		if c.Preferences().HighContrast {
			border = scale.Solid
		}
		el.Background(scale.SubtleBg).Border(1, border)
	case el.Pressed():
		el.Background(t.Color.SurfacePressed).Border(1, t.Color.BorderStrong)
	case el.Hovered():
		el.Background(t.Color.SurfaceHover).Border(1, hoverBorder)
	default:
		el.Background(t.Color.Surface).Border(1, defaultBorder)
	}
}

func sweepOptionChip(c *ui.Context, key, label string, checked *bool) {
	t := tokens(c)
	scale := stateScale(c, stateActive)
	chip := ui.CheckboxBase(c.Key(key), checked).Label(label).
		Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).
		MinHeight(28).Padding(t.Density.Tight, t.Density.Row+2).
		Radius(t.Radius.Control)
	applySweepSelectableStyle(c, chip, *checked, t.Color.BorderStrong, t.Color.BorderDefault)
	labelW := boldStableWidth(c, label, t.Type.Caption)
	chip.Children(func() {
		sweepCheckIndicatorSized(c, *checked, 12, 9, 3)
		ui.Box(c).MinWidth(labelW).Children(func() {
			txt := ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").SingleLine()
			if *checked {
				txt.Bold().TextColor(scale.Fg)
			} else {
				txt.TextColor(t.Color.FgPrimary)
			}
		})
	})
}

func sweepAssetCheckRow(c *ui.Context, key, a11yLabel, title string, checked *bool, leading, trailing func()) {
	t := tokens(c)
	row := ui.CheckboxBase(c.Key(key), checked).Label(a11yLabel).FillWidth().
		AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Tight+2, t.Density.Row).Radius(t.Radius.Control)
	applySweepSelectableStyle(c, row, *checked, t.Color.BorderDefault, t.Color.BorderSubtle)
	var txt ui.Element
	row.Children(func() {
		sweepCheckIndicator(c, *checked)
		if leading != nil {
			leading()
		}
		txt = ui.Text(c, title).FontSize(t.Type.Caption).SingleLine().Grow(1).MinWidth(0)
		if *checked {
			txt.Bold().TextColor(t.Color.FgPrimary)
		} else {
			txt.TextColor(t.Color.FgSecondary)
		}
		if trailing != nil {
			trailing()
		}
	})
	w := 400
	if *checked {
		w = 700
	}
	tooltipOnParentIfTruncated(c, row, txt, title, title, t.Type.Caption, w)
}

func sweepSectionHeader(c *ui.Context, title string, leading, trailing func()) {
	t := tokens(c)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack).Background(t.Color.Surface.Alpha(.65)).Children(func() {
		if leading != nil {
			leading()
		}
		balancedText(c, title).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
		if trailing != nil {
			trailing()
		}
	})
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
				textColor := t.Color.FgPrimary
				if excluded {
					textColor = t.Color.FgTertiary
				}
				ui.Row(c.Key(fmt.Sprintf("%s%d", rowKeyPrefix, it.Index))).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
					Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.SM).Children(func() {
					ui.Box(c).Width(28).Shrink(0).Children(func() {
						ui.Text(c, fmt.Sprintf("#%d", it.Index+1)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
					})
					bodyFn(it, textColor)
					if excluded {
						inlineBadge(c, sweepPlanExcludeDetail(c, it.Status, it.Reason, it.EstimatedGB, it.AvailableGB), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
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

func renderSweepAxisSection(
	c *ui.Context,
	keyPrefix, title string,
	leading func(),
	family string,
	values map[core.RunParamField]map[string]bool,
	custom map[core.RunParamField]string,
	model core.ModelAsset,
	hasModel bool,
) {
	fields := core.SweepAxesForFamily(family)
	if len(fields) == 0 {
		return
	}
	t := tokens(c)
	compact := compactLayout(c)
	sweepSectionFrame(c, keyPrefix+"sweep-axes-box").Children(func() {
		if leading == nil {
			leading = func() { components.Icon(c, remixicon.SlidersHorizontal).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0) }
		}
		sweepSectionHeader(c, title, leading, nil)
		for idx, field := range fields {
			cardDivider(c)
			axisTitle := sweepAxisLabelFor(c, field)
			renderOptions := func() {
				ui.Row(c.Key(keyPrefix + "sweep-axis-" + string(field))).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight + 2).
					Role(ui.RoleGroup).Label(axisTitle).Children(func() {
					for _, opt := range sweepAxisOptionsFor(contextLocale(c), field, model, hasModel) {
						if values[field] == nil {
							values[field] = map[string]bool{}
						}
						checked := values[field][opt.value]
						chipKey := fmt.Sprintf("%s%s-%s-%d", keyPrefix, field, opt.value, idx)
						sweepOptionChip(c, chipKey, opt.label, &checked)
						values[field][opt.value] = checked
					}
					if isNumericSweepAxis(field) {
						v := custom[field]
						placeholder := trf(c, "sweep.axis.custom_placeholder", "example", sweepCustomPlaceholder(field))
						components.TextBox(c.Key(keyPrefix+"sweep-custom-"+string(field)), &v, components.TextBoxOptions{}).
							Radius(t.Radius.Control).MinHeight(28).
							Padding(t.Density.Tight, t.Density.Row).
							FontSize(t.Type.Caption).Width(204).MaxWidthPercent(100).
							Placeholder(placeholder).Label(axisTitle + " · " + placeholder)
						custom[field] = v
					}
				})
			}
			if compact {
				ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack).Children(func() {
					balancedText(c, axisTitle).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary)
					renderOptions()
				})
			} else {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).Padding(t.Density.Row, t.Density.Stack).Children(func() {
					ui.Box(c).Width(c.Theme().Rem(9.2)).Shrink(0).Children(func() {
						balancedText(c, axisTitle).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary)
					})
					renderOptions()
				})
			}
		}
	})
}

func renderSweepPlanPreview(c *ui.Context, key, summary string, count int, rowFn func(i int)) {
	if count == 0 {
		return
	}
	t := tokens(c)
	ui.Column(c.Key(key)).FillWidth().MinHeight(120).
		Transition(sizeHeightTransition(c)).
		Radius(t.Radius.Inset).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Clip().Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Row, t.Density.Stack).Background(t.Color.Surface).Children(func() {
			components.Icon(c, remixicon.List).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
			ui.Text(c, tr(c, "sweep.section.preview")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Shrink(0).SingleLine()
			ui.Box(c).Grow(1)
			prettyText(c, summary).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		})
		cardDivider(c)
		components.ScrollView(c, components.ScrollViewOptions{}).FillWidth().MaxHeight(220).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Padding(t.Density.Tight, t.Density.Row).Children(func() {
				for i := range count {
					rowFn(i)
				}
			})
		})
	})
}
