package pages

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

type sweepTableKind int

const (
	sweepTableParams sweepTableKind = iota
	sweepTableRound1
	sweepTableRound2
)

type sweepTableLayout struct {
	compact                                                   bool
	padX, colGap, idxW, statusW, passW, speedW, memW, toggleW float32
}

func (s *viewState) computeSweepTableLayout(c *ui.Context) sweepTableLayout {
	t := tokens(c)
	padX, colGap, rem := t.Card.Padding, t.Density.Row, c.Theme().Rem(1)
	roundW := func(floor, mult float32) float32 { return max(floor, float32(math.Round(float64(rem*mult)))) }
	idxW, statusW, passW, speedW, memW, toggleW := roundW(42, 3.4), roundW(82, 6.6), roundW(108, 8.8), roundW(102, 8.4), roundW(72, 6.0), float32(28)

	availW, _ := c.Size()
	if availW > 0 {
		switch {
		case s.shell != nil && s.shell.LeftExpanded():
			availW -= reportTableSidebarW
		case s.shell == nil && s.preview != nil:
			availW -= 205
		}
		availW -= 2*t.Density.Page + 2*padX
	}
	fixedW := idxW + statusW + passW + speedW + memW + toggleW + 6*colGap
	compact := c.Preferences().TextScale > 1 || (availW > 0 && availW-fixedW < 180)
	return sweepTableLayout{compact, padX, colGap, idxW, statusW, passW, speedW, memW, toggleW}
}

func sweepTableIdentityColTitle(c *ui.Context, kind sweepTableKind) string {
	switch kind {
	case sweepTableRound1:
		return tr(c, "common.col.model_engine")
	case sweepTableRound2:
		return tr(c, "sweep.table.col.combo_params")
	default:
		return tr(c, "sweep.table.col.config")
	}
}

func sweepExcludeSummary(c *ui.Context, it core.SweepItem) string {
	return sweepPlanExcludeDetail(c, it.Status, it.Reason, it.EstimatedGB, it.AvailableGB)
}

func (s *viewState) renderSweepTableSection(c *ui.Context, rec core.SweepRecord, kind sweepTableKind, icon func() *ui.SVG, title string, items []core.SweepItem, promoted []int, table *pageTableState) {
	t, r, layout := tokens(c), s.sweepResultUI(), s.computeSweepTableLayout(c)
	if table.Selected == nil {
		idx := -1
		table.Selected = &idx
	}
	hasWinner := rec.Recommendation != nil && rec.Recommendation.Index != nil
	if table.selectedKey == nil && !r.dismissedAutoExpand[kind] && !hasWinner && rec.State != core.SweepStateRunning {
		for _, it := range items {
			if it.Status == core.SweepItemFailed {
				table.selectedKey = it.Index
				break
			}
		}
	}
	*table.Selected = -1
	if table.selectedKey != nil {
		for i, it := range items {
			if it.Index == table.selectedKey {
				*table.Selected = i
				break
			}
		}
	}

	vStack(c.Key(fmt.Sprintf("sweep-section-%s-%d", rec.ID, kind)), t.Density.Row, func() {
		hRow(c, t.Density.Row, func() {
			if icon != nil {
				components.Icon(c, icon).Size(15, 15).TextColor(t.Color.FgSecondary).Shrink(0).Role(ui.RoleNone)
			}
			ui.Text(c, title).FontWeight(600).FontSize(t.Type.Section).TextColor(t.Color.FgPrimary).SingleLine()
			smBadge(c, fmt.Sprintf("%d", len(items)), stateNeutral, badgeSoft)
			if kind == sweepTableRound1 && len(promoted) > 0 {
				smBadge(c, trf(c, "sweep.combo.promoted_count", "count", len(promoted)), stateSuccess, badgeOutline)
			}
			if layout.compact {
				ui.Spacer(c)
				ui.Text(c, sweepSpeedTitleFor(c, core.SweepDisplayMetric(rec))).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
			}
		}).Padding(0, 2)

		tableCard := applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(0).Clip(), materialCard)
		if !layout.compact {
			tableCard.Role(ui.RoleTable).Label(title)
		}
		rowEls := make([]ui.Element, len(items))
		tableCard.Children(func() {
			if !layout.compact {
				flexTableHeader(c, layout.padX, layout.colGap, true, []flexTableCol{
					{Title: "#", Width: layout.idxW}, {Title: sweepTableIdentityColTitle(c, kind)},
					{Title: tr(c, "common.status"), Width: layout.statusW}, {Title: tr(c, "common.metric.pass_rate"), Width: layout.passW},
					{Title: sweepSpeedTitleFor(c, core.SweepDisplayMetric(rec)), Width: layout.speedW, Right: true},
					{Title: tr(c, "sweep.table.col.peak_memory"), Width: layout.memW, Right: true}, {Width: layout.toggleW},
				})
				cardDivider(c)
			}
			for i, it := range items {
				if i > 0 {
					cardDivider(c)
				}
				rowEls[i] = s.renderSweepTableRow(c, rec, it, i, kind, promoted, table, r, layout)
			}
		})
		for i, rowEl := range rowEls {
			if !rowEl.Valid() {
				continue
			}
			move := func(j int) {
				if j >= 0 && j < len(rowEls) && rowEls[j].Valid() {
					*table.Selected, table.selectedKey = j, items[j].Index
					rowEls[j].Focus().ScrollIntoView()
				}
			}
			rowEl.OnShortcut(0, ui.KeyUp, func() { move(i - 1) }).
				OnShortcut(0, ui.KeyDown, func() { move(i + 1) }).
				OnShortcut(0, ui.KeyHome, func() { move(0) }).
				OnShortcut(0, ui.KeyEnd, func() { move(len(rowEls) - 1) })
		}
	}).MinWidth(0)
}

func (s *viewState) renderSweepTableRow(c *ui.Context, rec core.SweepRecord, it core.SweepItem, rowIdx int, kind sweepTableKind, promoted []int, table *pageTableState, r *sweepResultState, layout sweepTableLayout) ui.Element {
	t := tokens(c)
	selected := table.Selected != nil && *table.Selected == rowIdx
	winner, running, excluded := sweepIsRecommendedItem(rec, it.Index), it.Status == core.SweepItemRunning, it.Status == core.SweepItemExcluded
	okScale := stateScale(c, stateSuccess)
	var rowFocusEl ui.Element

	vStack(c.Key(fmt.Sprintf("sweep-row-wrap-%s-%d", rec.ID, it.Index)), 0, func() {
		rowBox := ui.Row(c).FillWidth().AlignItems(pick(layout.compact, ui.Start, ui.Center)).Gap(layout.colGap).Padding(10, layout.padX)
		if winner || selected {
			accentBar := pick(winner, semanticAccentColor(c, okScale), t.Color.Accent)
			rowBox.Draw(func(p *ui.Painter, rect ui.Rect) {
				if rect.H > 0 {
					p.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: 3, H: rect.H}, accentBar, 0)
				}
			})
		}

		rowBox.Children(func() {
			rowKey := fmt.Sprintf("sweep-row-%s-%d", rec.ID, it.Index)
			var mainBtn ui.Element
			if layout.compact {
				mainBtn = ui.Column(c.Key(rowKey)).Grow(1).MinWidth(0).Gap(6).Role(ui.RoleButton)
			} else {
				mainBtn = ui.Row(c.Key(rowKey)).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(layout.colGap).Role(ui.RoleRow)
			}
			mainBtn.Focusable().Label(fmt.Sprintf("#%d", it.Index+1)).AccessSelected(selected)
			rowFocusEl = mainBtn
			if selected {
				mainBtn.Bind(&table.focus)
			}
			if mainBtn.Clicked() || mainBtn.Shortcut(0, ui.KeyEnter) {
				*table.Selected, table.selectedKey, selected = rowIdx, it.Index, true
				mainBtn.AccessSelected(true)
			}
			switch {
			case mainBtn.Pressed():
				rowBox.Background(t.Color.SurfacePressed)
			case selected:
				rowBox.Background(t.Color.AccentSelection)
			case rowBox.Hovered():
				rowBox.Background(t.Color.SurfaceHover)
			case winner:
				rowBox.Background(okScale.SubtleBg.Alpha(.38))
			case running:
				rowBox.Background(t.Color.Active.SubtleBg.Alpha(.32))
			}

			var rowTips []string
			mainBtn.Children(func() {
				if layout.compact {
					hRow(c, layout.colGap, func() {
						sweepRowIndexCell(c, rec, it, 0, false)
						s.renderSweepRowIdentityCell(c, rec, it, kind, promoted, excluded, false, &rowTips)
						renderSweepRowStatusCell(c, rec, it, 0, false)
					}).MinWidth(0)
					renderSweepCompactMetrics(c, rec, it, winner)
				} else {
					sweepRowIndexCell(c, rec, it, layout.idxW, true)
					s.renderSweepRowIdentityCell(c, rec, it, kind, promoted, excluded, true, &rowTips)
					renderSweepRowStatusCell(c, rec, it, layout.statusW, true)
					renderSweepRowPassCell(c, it, layout.passW)
					renderSweepRowSpeedCell(c, rec, it, winner, layout.speedW)
					renderSweepRowMemoryCell(c, it, layout.memW)
				}
			})
			if len(rowTips) > 0 {
				studioTooltip(c, mainBtn, strings.Join(rowTips, " · "))
			}

			toggleIcon := pick(selected, remixicon.ChevronUp, remixicon.ChevronDown)
			toggleLabel := trf(c, pick(selected, "sweep.action.collapse_row", "sweep.action.expand_row"), "index", it.Index+1)
			toggleBtn := ui.ButtonBase(c.Key(fmt.Sprintf("sweep-row-toggle-%s-%d", rec.ID, it.Index))).
				Size(layout.toggleW, layout.toggleW).Shrink(0).Radius(t.Radius.Control).
				AlignItems(ui.Center).Justify(ui.Center).Label(toggleLabel).Expanded(selected)
			applyHoverPressBg(toggleBtn, ui.Color{}, t.Color.SurfaceHover, t.Color.SurfacePressed, false)
			if toggleBtn.Clicked() {
				if selected {
					*table.Selected, table.selectedKey, selected = -1, nil, false
					setMap(&r.dismissedAutoExpand, kind, true)
				} else {
					*table.Selected, table.selectedKey, selected = rowIdx, it.Index, true
				}
			}
			toggleBtn.Children(func() {
				components.Icon(c, toggleIcon).Size(14, 14).TextColor(pick(selected, t.Color.FgPrimary, t.Color.FgTertiary)).Role(ui.RoleNone)
			})
		})

		collapseReveal(c, fmt.Sprintf("sweep-detail-wrap-%s-%d", rec.ID, it.Index), selected, 0, func() {
			s.renderSweepItemDetail(c, rec, it, r, table, layout)
		})
	}).MinWidth(0)
	return rowFocusEl
}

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
			components.Icon(c, remixicon.Star).Size(11, 11).TextColor(scale.Fg).Shrink(0).Role(ui.RoleNone)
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

func (s *viewState) renderSweepRowIdentityCell(c *ui.Context, rec core.SweepRecord, it core.SweepItem, kind sweepTableKind, promoted []int, excluded, asCell bool, rowTips *[]string) {
	t := tokens(c)
	titleFg, subFg := pick(excluded, t.Color.FgTertiary, t.Color.FgPrimary), pick(excluded, t.Color.FgTertiary, t.Color.FgSecondary)
	if kind != sweepTableRound1 && kind != sweepTableRound2 {
		cell := ui.Column(c).Grow(1).MinWidth(0).Gap(4)
		if asCell {
			cell.Role(ui.RoleCell)
		}
		cell.Children(func() {
			hWrap(c, 6, func() { renderSweepParamChips(c, rec, it, excluded) })
			renderSweepExcludeReason(c, it, rowTips)
		})
		return
	}
	cell := ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row)
	if asCell {
		cell.Role(ui.RoleCell)
	}
	cell.Children(func() {
		modelIconBox(c, s.modelIconHint(it.Request.Model), 28, t.Radius.SM)
		vGrow(c, 3, func() {
			hRow(c, 6, func() {
				mdl := ui.Text(c, it.Request.Model).FontWeight(600).FontSize(t.Type.Body).TextColor(titleFg).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
				appendTruncatedTip(c, rowTips, mdl, it.Request.Model, t.Type.Body, 600)
				if kind == sweepTableRound1 && slices.Contains(promoted, it.Index) {
					smBadge(c, tr(c, "sweep.combo.promoted"), stateSuccess, badgeOutline)
				}
			}).MinWidth(0)
			if kind == sweepTableRound2 {
				hWrap(c, 5, func() { renderSweepParamChips(c, rec, it, excluded) })
			}
			isR2 := kind == sweepTableRound2
			iconSz, engSz, engFg, gap := pick(isR2, float32(11), float32(12)), pick(isR2, t.Type.ShellLabel, t.Type.Caption), pick(isR2, t.Color.FgTertiary, subFg), pick(isR2, float32(4), float32(5))
			hRow(c, gap, func() {
				renderBrandEngineIcon(c, s.engineIconHint(it.Request.Engine), iconSz, engFg)
				eng := ui.Text(c, it.Request.Engine).FontSize(engSz).TextColor(engFg).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
				appendTruncatedTip(c, rowTips, eng, it.Request.Engine, engSz, 400)
			}).MinWidth(0)
			renderSweepExcludeReason(c, it, rowTips)
		})
	})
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

func renderSweepCompactMetrics(c *ui.Context, rec core.SweepRecord, it core.SweepItem, winner bool) {
	pass := summarizeSweepPassRate(c, it.Metrics)
	speedStr, memStr := formatSweepSpeed(it.Metrics, core.SweepDisplayMetric(rec)), formatSweepPeakMemory(it.Metrics)
	if !pass.hasValue && speedStr == "—" && memStr == "—" {
		return
	}
	hWrap(c, 10, func() {
		if pass.hasValue {
			hCenter(c, 5, func() {
				renderSweepPassRateValue(c, pass)
				if pass.complete {
					reportRatioBar(c, pass.ratio, 44, 4, pass.dot)
				}
			})
		}
		if speedStr != "—" {
			renderSweepSpeedText(c, rec, it, speedStr, winner, 600)
		}
		if memStr != "—" {
			captionNum(c, memStr).SingleLine()
		}
	})
}
