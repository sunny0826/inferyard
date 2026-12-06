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

func sweepCheckIndicator(c *ui.Context, checked bool) {
	t := tokens(c)
	rad := max(float32(4), t.Radius.SM-1)
	if checked {
		fill := t.Color.Active.Solid
		ui.Box(c).Size(15, 15).Radius(rad).Shrink(0).
			Background(fill).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			components.Icon(c, remixicon.Check).Size(11, 11).TextColor(solidContrastFg(fill)).Role(ui.RoleNone)
		})
		return
	}
	ui.Box(c).Size(15, 15).Radius(rad).Shrink(0).
		Background(t.Color.Surface).Border(1, t.Color.BorderStrong)
}

func sweepOptionChip(c *ui.Context, key, label string, checked *bool) {
	t := tokens(c)
	scale := stateScale(c, stateActive)
	chip := ui.CheckboxBase(c.Key(key), checked).Label(label).
		Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).
		MinHeight(28).Padding(t.Density.Tight, t.Density.Row+2).
		Radius(t.Radius.Control)
	switch {
	case *checked:
		border := scale.Border
		if c.Preferences().HighContrast {
			border = scale.Solid
		}
		chip.Background(scale.SubtleBg).Border(1, border)
	case chip.Pressed():
		chip.Background(t.Color.SurfacePressed).Border(1, t.Color.BorderStrong)
	case chip.Hovered():
		chip.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderStrong)
	default:
		chip.Background(t.Color.Surface).Border(1, t.Color.BorderDefault)
	}
	labelW := boldStableWidth(c, label, t.Type.Caption)
	chip.Children(func() {
		box := ui.Box(c).Size(12, 12).Radius(3).Shrink(0).AlignItems(ui.Center).Justify(ui.Center)
		if *checked {
			box.Background(scale.Solid).Children(func() {
				components.Icon(c, remixicon.Check).Size(9, 9).TextColor(solidContrastFg(scale.Solid)).Role(ui.RoleNone)
			})
		} else {
			box.Background(t.Color.Surface).Border(1, t.Color.BorderStrong)
		}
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
	scale := stateScale(c, stateActive)
	row := ui.CheckboxBase(c.Key(key), checked).Label(a11yLabel).FillWidth().
		AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Tight+2, t.Density.Row).Radius(t.Radius.Control)
	switch {
	case *checked:
		border := scale.Border
		if c.Preferences().HighContrast {
			border = scale.Solid
		}
		row.Background(scale.SubtleBg).Border(1, border)
	case row.Pressed():
		row.Background(t.Color.SurfacePressed).Border(1, t.Color.BorderStrong)
	case row.Hovered():
		row.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderDefault)
	default:
		row.Background(t.Color.Surface).Border(1, t.Color.BorderSubtle)
	}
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
	ui.Column(c.Key(keyPrefix+"sweep-axes-box")).FillWidth().
		Radius(t.Radius.Inset).Background(t.Color.Sunken.Alpha(.45)).Border(1, t.Color.BorderSubtle).Clip().Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Row, t.Density.Stack).Background(t.Color.Surface.Alpha(.65)).Children(func() {
			if leading != nil {
				leading()
			} else {
				components.Icon(c, remixicon.SlidersHorizontal).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
			}
			balancedText(c, title).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
		})
		for idx, field := range fields {
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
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
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		components.ScrollView(c, components.ScrollViewOptions{}).FillWidth().MaxHeight(220).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Padding(t.Density.Tight, t.Density.Row).Children(func() {
				for i := range count {
					rowFn(i)
				}
			})
		})
	})
}
