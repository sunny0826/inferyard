package pages

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func isElementTextTruncated(c *ui.Context, el ui.Element, displayedText, fullText string, fontSize float32, weight int) bool {
	if fullText == "" || !el.Valid() {
		return false
	}
	if displayedText != fullText {
		return true
	}
	availW := el.LayoutBounds().W
	if availW <= 0 {
		availW = el.Bounds().W
	}
	if availW <= 0 {
		return false
	}
	natW, _ := c.MeasureText(0, ui.Span{Text: displayedText, Size: fontSize, Weight: weight})
	return natW > availW+1
}

func appendTruncatedTip(c *ui.Context, tips *[]string, el ui.Element, text string, fontSize float32, weight int) {
	if tips == nil || !isElementTextTruncated(c, el, text, text, fontSize, weight) {
		return
	}
	if !slices.Contains(*tips, text) {
		*tips = append(*tips, text)
	}
}

func sweepRowIndexCell(c *ui.Context, rec core.SweepRecord, it core.SweepItem, width float32, asCell bool) {
	t := tokens(c)
	label := fmt.Sprintf("#%d", it.Index+1)
	box := ui.Row(c).AlignItems(ui.Center).Gap(3).Shrink(0)
	if asCell {
		box.Role(ui.RoleCell)
	}
	if width > 0 {
		box.Width(width)
	}
	box.Children(func() {
		if sweepIsRecommendedItem(rec, it.Index) {
			scale := stateScale(c, stateSuccess)
			components.Icon(c, remixicon.Star).Size(11, 11).TextColor(scale.Fg).Shrink(0).Role(ui.RoleNone)
			ui.Text(c, label).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
			return
		}
		fg := t.Color.FgSecondary
		if it.Status == core.SweepItemExcluded {
			fg = t.Color.FgTertiary
		}
		ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
}

func (s *viewState) renderSweepRowIdentityCell(
	c *ui.Context,
	rec core.SweepRecord,
	it core.SweepItem,
	kind sweepTableKind,
	promoted []int,
	excluded bool,
	asCell bool,
	rowTips *[]string,
) {
	t := tokens(c)
	titleFg := t.Color.FgPrimary
	subFg := t.Color.FgSecondary
	if excluded {
		titleFg = t.Color.FgTertiary
		subFg = t.Color.FgTertiary
	}

	switch kind {
	case sweepTableRound1:
		cell := ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row)
		if asCell {
			cell.Role(ui.RoleCell)
		}
		cell.Children(func() {
			modelIconBox(c, s.modelIconHint(it.Request.Model), 28, t.Radius.SM)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
					mdl := ui.Text(c, it.Request.Model).FontWeight(600).FontSize(t.Type.Body).
						TextColor(titleFg).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
					appendTruncatedTip(c, rowTips, mdl, it.Request.Model, t.Type.Body, 600)
					if slices.Contains(promoted, it.Index) {
						inlineBadge(c, tr(c, "sweep.combo.promoted"), stateSuccess, badgeOptions{Size: sizeSM, Style: badgeOutline})
					}
				})
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(5).Children(func() {
					renderBrandEngineIcon(c, s.engineIconHint(it.Request.Engine), 12, subFg)
					eng := ui.Text(c, it.Request.Engine).FontSize(t.Type.Caption).
						TextColor(subFg).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
					appendTruncatedTip(c, rowTips, eng, it.Request.Engine, t.Type.Caption, 400)
				})
				if reason := sweepExcludeSummary(c, it); reason != "" {
					rEl := ui.Text(c, reason).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).
						MinWidth(0).SingleLine().TruncateMiddle()
					appendTruncatedTip(c, rowTips, rEl, reason, t.Type.Caption, 400)
				}
			})
		})

	case sweepTableRound2:
		cell := ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row)
		if asCell {
			cell.Role(ui.RoleCell)
		}
		cell.Children(func() {
			modelIconBox(c, s.modelIconHint(it.Request.Model), 28, t.Radius.SM)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				mdl := ui.Text(c, it.Request.Model).FontWeight(600).FontSize(t.Type.Body).
					TextColor(titleFg).MinWidth(0).SingleLine().TruncateMiddle()
				appendTruncatedTip(c, rowTips, mdl, it.Request.Model, t.Type.Body, 600)
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(5).Children(func() {
					renderSweepParamChips(c, rec, it, excluded)
				})
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(4).Children(func() {
					renderBrandEngineIcon(c, s.engineIconHint(it.Request.Engine), 11, t.Color.FgTertiary)
					eng := ui.Text(c, it.Request.Engine).FontSize(t.Type.ShellLabel).
						TextColor(t.Color.FgTertiary).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
					appendTruncatedTip(c, rowTips, eng, it.Request.Engine, t.Type.ShellLabel, 400)
				})
				if reason := sweepExcludeSummary(c, it); reason != "" {
					rEl := ui.Text(c, reason).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).
						MinWidth(0).SingleLine().TruncateMiddle()
					appendTruncatedTip(c, rowTips, rEl, reason, t.Type.Caption, 400)
				}
			})
		})

	default:
		cell := ui.Column(c).Grow(1).MinWidth(0).Gap(4)
		if asCell {
			cell.Role(ui.RoleCell)
		}
		cell.Children(func() {
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(6).Children(func() {
				renderSweepParamChips(c, rec, it, excluded)
			})
			if reason := sweepExcludeSummary(c, it); reason != "" {
				rEl := ui.Text(c, reason).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).MinWidth(0).SingleLine().TruncateMiddle()
				appendTruncatedTip(c, rowTips, rEl, reason, t.Type.Caption, 400)
			}
		})
	}
}

func renderSweepRowStatusCell(c *ui.Context, rec core.SweepRecord, it core.SweepItem, width float32, asCell bool) {
	col := ui.Column(c).Shrink(0).MinWidth(0).Gap(4).AlignItems(ui.Start)
	if asCell {
		col.Role(ui.RoleCell)
	}
	if width > 0 {
		col.Width(width)
	}
	col.Children(func() {
		live := rec.State == core.SweepStateRunning && it.Status == core.SweepItemRunning
		badge(c, sweepItemStatusLabelFor(c, it.Status), sweepItemStateKind(it.Status), badgeOptions{Size: sizeSM, Style: badgeDot, Live: live})
		if it.Exclusivity == core.ExclusivityExternal {
			badge(c, tr(c, "sweep.result.interfered"), stateWarning, badgeOptions{Size: sizeSM})
		}
		if core.SweepUnranked(it, core.SweepDisplayMetric(rec)) {
			badge(c, tr(c, "sweep.result.unranked"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
		} else if sweepBelowFloor(rec, it) {
			badge(c, tr(c, "sweep.result.below_floor"), stateWarning, badgeOptions{Size: sizeSM, Style: badgeOutline})
		}
	})
}

func renderSweepRowPassCell(c *ui.Context, it core.SweepItem, width float32) {
	t := tokens(c)
	pass := summarizeSweepPassRate(c, it.Metrics)
	ui.Column(c).Role(ui.RoleCell).Width(width).Shrink(0).MinWidth(0).Gap(4).Children(func() {
		if !pass.hasValue {
			ui.Text(c, "—").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
			return
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Children(func() {
			ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(pass.dot)
			ui.Text(c, pass.primary).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").
				TextColor(t.Color.FgPrimary).SingleLine()
			if pass.counts != "" {
				ui.Text(c, pass.counts).FontSize(t.Type.ShellLabel).FontFeatures("tnum").
					TextColor(t.Color.FgTertiary).SingleLine()
			}
		})
		if pass.complete {
			reportRatioBar(c, pass.ratio, min(width-12, 92), 4, pass.dot)
		}
	})
}

func renderSweepRowSpeedCell(c *ui.Context, rec core.SweepRecord, it core.SweepItem, winner bool, width float32) {
	t := tokens(c)
	speedStr := formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec))
	ui.Row(c).Role(ui.RoleCell).Width(width).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
		txt := ui.Text(c, speedStr).FontSize(t.Type.Caption).FontFeatures("tnum").SingleLine()
		switch {
		case speedStr == "—":
			txt.TextColor(t.Color.FgTertiary)
		case winner:
			txt.Bold().TextColor(stateScale(c, stateSuccess).Fg)
		case sweepBelowFloor(rec, it):
			txt.FontWeight(600).TextColor(stateScale(c, stateWarning).Fg)
		default:
			txt.FontWeight(500).TextColor(t.Color.FgPrimary)
		}
	})
}

func renderSweepRowMemoryCell(c *ui.Context, it core.SweepItem, width float32) {
	t := tokens(c)
	memStr := formatSweepPeakMemory(it.Metrics)
	ui.Row(c).Role(ui.RoleCell).Width(width).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
		fg := t.Color.FgSecondary
		if memStr == "—" {
			fg = t.Color.FgTertiary
		}
		ui.Text(c, memStr).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
}

func renderSweepCompactMetrics(c *ui.Context, rec core.SweepRecord, it core.SweepItem, winner bool) {
	t := tokens(c)
	pass := summarizeSweepPassRate(c, it.Metrics)
	speedStr := formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec))
	memStr := formatSweepPeakMemory(it.Metrics)
	if !pass.hasValue && speedStr == "—" && memStr == "—" {
		return
	}
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(10).Children(func() {
		if pass.hasValue {
			ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
				ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(pass.dot)
				ui.Text(c, pass.primary).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
				if pass.counts != "" {
					ui.Text(c, pass.counts).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
				}
				if pass.complete {
					reportRatioBar(c, pass.ratio, 44, 4, pass.dot)
				}
			})
		}
		if speedStr != "—" {
			txt := ui.Text(c, speedStr).FontSize(t.Type.Caption).FontFeatures("tnum").SingleLine()
			switch {
			case winner:
				txt.Bold().TextColor(stateScale(c, stateSuccess).Fg)
			case sweepBelowFloor(rec, it):
				txt.FontWeight(600).TextColor(stateScale(c, stateWarning).Fg)
			default:
				txt.FontWeight(600).TextColor(t.Color.FgPrimary)
			}
		}
		if memStr != "—" {
			ui.Text(c, memStr).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
		}
	})
}
