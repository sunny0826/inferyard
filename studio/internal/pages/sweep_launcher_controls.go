package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/kubai"
)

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

func (s *viewState) renderSweepBundlePill(c *ui.Context) {
	t := tokens(c)
	hShrink(c, t.Density.Tight, func() {
		components.Icon(c, kubai.SlidersHorizontal).Size(13, 13).TextColor(t.Color.FgSecondary)
		captionNum(c, trf(c, "sweep.bundle.summary", "bundle", core.SweepBundle)).SingleLine()
	}).Padding(t.Density.Tight, t.Density.Stack).Radius(t.Radius.Full).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle)
}

func sweepCheckIndicatorSized(c *ui.Context, checked bool, boxSize, iconSize, rad float32) {
	t := tokens(c)
	if checked {
		fill := t.Color.Active.Solid
		ui.Box(c).Size(boxSize, boxSize).Radius(rad).Shrink(0).Background(fill).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			components.Icon(c, kubai.Check).Size(iconSize, iconSize).TextColor(solidContrastFg(fill)).Role(ui.RoleNone)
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
