package pages

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/kubai"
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
	if tips != nil && isElementTextTruncated(c, el, text, text, fontSize, weight) && !slices.Contains(*tips, text) {
		*tips = append(*tips, text)
	}
}

func sweepRowIndexCell(c *ui.Context, rec core.SweepRecord, it core.SweepItem, width float32, asCell bool) {
	t, label := tokens(c), fmt.Sprintf("#%d", it.Index+1)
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
			components.Icon(c, kubai.Star).Size(11, 11).TextColor(scale.Fg).Shrink(0).Role(ui.RoleNone)
			ui.Text(c, label).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
			return
		}
		ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").
			TextColor(pick(it.Status == core.SweepItemExcluded, t.Color.FgTertiary, t.Color.FgSecondary)).SingleLine()
	})
}

func renderSweepExcludeReason(c *ui.Context, it core.SweepItem, rowTips *[]string) {
	if reason := sweepExcludeSummary(c, it); reason != "" {
		t := tokens(c)
		rEl := tertiaryCaption(c, reason).MinWidth(0).SingleLine().TruncateMiddle()
		appendTruncatedTip(c, rowTips, rEl, reason, t.Type.Caption, 400)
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

func renderSweepPassRateValue(c *ui.Context, pass sweepPassRateDisplay) {
	t := tokens(c)
	ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(pass.dot)
	ui.Text(c, pass.primary).FontSize(t.Type.Caption).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
	if pass.counts != "" {
		ui.Text(c, pass.counts).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
	}
}

func renderSweepSpeedText(c *ui.Context, rec core.SweepRecord, it core.SweepItem, speedStr string, winner bool, normalWeight int) {
	t := tokens(c)
	txt := ui.Text(c, speedStr).FontSize(t.Type.Caption).FontFeatures("tnum").SingleLine()
	switch {
	case speedStr == "—":
		txt.TextColor(t.Color.FgTertiary)
	case winner:
		txt.Bold().TextColor(stateScale(c, stateSuccess).Fg)
	case sweepBelowFloor(rec, it):
		txt.FontWeight(600).TextColor(stateScale(c, stateWarning).Fg)
	default:
		txt.FontWeight(normalWeight).TextColor(t.Color.FgPrimary)
	}
}

func renderSweepRowPassCell(c *ui.Context, it core.SweepItem, width float32) {
	pass := summarizeSweepPassRate(c, it.Metrics)
	ui.Column(c).Role(ui.RoleCell).Width(width).Shrink(0).MinWidth(0).Gap(4).Children(func() {
		if !pass.hasValue {
			tertiaryCaption(c, "—")
			return
		}
		hRow(c, 5, func() { renderSweepPassRateValue(c, pass) })
		if pass.complete {
			reportRatioBar(c, pass.ratio, min(width-12, 92), 4, pass.dot)
		}
	})
}

func renderSweepRowSpeedCell(c *ui.Context, rec core.SweepRecord, it core.SweepItem, winner bool, width float32) {
	ui.Row(c).Role(ui.RoleCell).Width(width).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
		renderSweepSpeedText(c, rec, it, formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec)), winner, 500)
	})
}

func renderSweepRowMemoryCell(c *ui.Context, it core.SweepItem, width float32) {
	t, memStr := tokens(c), formatSweepPeakMemory(it.Metrics)
	ui.Row(c).Role(ui.RoleCell).Width(width).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
		ui.Text(c, memStr).FontSize(t.Type.Caption).FontFeatures("tnum").
			TextColor(pick(memStr == "—", t.Color.FgTertiary, t.Color.FgSecondary)).SingleLine()
	})
}
