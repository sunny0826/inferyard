package pages

import (
	"fmt"
	"math"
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
	compact bool
	padX    float32
	colGap  float32
	idxW    float32
	statusW float32
	passW   float32
	speedW  float32
	memW    float32
	toggleW float32
}

func (s *viewState) computeSweepTableLayout(c *ui.Context) sweepTableLayout {
	t := tokens(c)
	padX := t.Card.Padding
	colGap := t.Density.Row
	rem := c.Theme().Rem(1)

	idxW := max(float32(42), float32(math.Round(float64(rem*3.4))))
	statusW := max(float32(82), float32(math.Round(float64(rem*6.6))))
	passW := max(float32(108), float32(math.Round(float64(rem*8.8))))
	speedW := max(float32(102), float32(math.Round(float64(rem*8.4))))
	memW := max(float32(72), float32(math.Round(float64(rem*6.0))))
	toggleW := float32(28)

	winW, _ := c.Size()
	availW := winW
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

	return sweepTableLayout{
		compact: compact,
		padX:    padX,
		colGap:  colGap,
		idxW:    idxW,
		statusW: statusW,
		passW:   passW,
		speedW:  speedW,
		memW:    memW,
		toggleW: toggleW,
	}
}

func sweepTableIdentityColTitle(c *ui.Context, kind sweepTableKind) string {
	switch kind {
	case sweepTableRound1:
		return tr(c, "sweep.table.col.identity")
	case sweepTableRound2:
		return tr(c, "sweep.table.col.combo_params")
	default:
		return tr(c, "sweep.table.col.config")
	}
}

func sweepExcludeSummary(c *ui.Context, it core.SweepItem) string {
	if it.Status != core.SweepItemExcluded || it.Reason == "" {
		return ""
	}
	detail := sweepExcludeLabelFor(c, it.Reason)
	if it.EstimatedGB != nil && it.AvailableGB != nil {
		est, avail := formatSweepMemoryPair(*it.EstimatedGB, *it.AvailableGB)
		detail += " · " + trf(c, "sweep.preview.memory", "estimated", est, "available", avail)
	}
	return detail
}

// renderSweepTableSection draws a section title above a full-width card table with inline expandable row details.
func (s *viewState) renderSweepTableSection(
	c *ui.Context,
	rec core.SweepRecord,
	kind sweepTableKind,
	icon func() *ui.SVG,
	title string,
	items []core.SweepItem,
	promoted []int,
	table *pageTableState,
) {
	t := tokens(c)
	r := s.sweepResultUI()
	layout := s.computeSweepTableLayout(c)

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

	ui.Column(c.Key(fmt.Sprintf("sweep-section-%s-%d", rec.ID, kind))).FillWidth().MinWidth(0).Gap(t.Density.Row).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(0, 2).Children(func() {
			if icon != nil {
				components.Icon(c, icon).Size(15, 15).TextColor(t.Color.FgSecondary).Shrink(0).Role(ui.RoleNone)
			}
			ui.Text(c, title).FontWeight(600).FontSize(t.Type.Section).TextColor(t.Color.FgPrimary).SingleLine()
			inlineBadge(c, fmt.Sprintf("%d", len(items)), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
			if kind == sweepTableRound1 && len(promoted) > 0 {
				inlineBadge(c, trf(c, "sweep.combo.promoted_count", "count", len(promoted)), stateSuccess, badgeOptions{Size: sizeSM, Style: badgeOutline})
			}
			if layout.compact {
				ui.Spacer(c)
				ui.Text(c, sweepSpeedTitleFor(c, core.SweepDisplayMetric(rec))).
					FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
			}
		})

		tableCard := applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(0).Clip(), materialCard)
		if !layout.compact {
			tableCard.Role(ui.RoleTable).Label(title)
		}
		rowEls := make([]ui.Element, len(items))
		tableCard.Children(func() {
			if !layout.compact {
				renderSweepTableHeader(c, rec, kind, layout)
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
					*table.Selected = j
					table.selectedKey = items[j].Index
					rowEls[j].Focus().ScrollIntoView()
				}
			}
			rowEl.OnShortcut(0, ui.KeyUp, func() { move(i - 1) }).
				OnShortcut(0, ui.KeyDown, func() { move(i + 1) }).
				OnShortcut(0, ui.KeyHome, func() { move(0) }).
				OnShortcut(0, ui.KeyEnd, func() { move(len(rowEls) - 1) })
		}
	})
}

func renderSweepTableHeader(c *ui.Context, rec core.SweepRecord, kind sweepTableKind, layout sweepTableLayout) {
	t := tokens(c)
	hdr := func(text string) ui.Element {
		return ui.Text(c, text).Role(ui.RoleColumnHeader).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).SingleLine()
	}
	ui.Row(c).Role(ui.RoleRow).FillWidth().AlignItems(ui.Center).Gap(layout.colGap).
		Padding(8, layout.padX).Background(t.Color.Sunken).Children(func() {
		hdr("#").Width(layout.idxW).Shrink(0)
		hdr(sweepTableIdentityColTitle(c, kind)).Grow(1).MinWidth(0)
		hdr(tr(c, "sweep.table.col.status")).Width(layout.statusW).Shrink(0)
		hdr(tr(c, "sweep.table.col.pass_rate")).Width(layout.passW).Shrink(0)
		ui.Row(c).Width(layout.speedW).Shrink(0).Justify(ui.End).Children(func() {
			hdr(sweepSpeedTitleFor(c, core.SweepDisplayMetric(rec)))
		})
		ui.Row(c).Width(layout.memW).Shrink(0).Justify(ui.End).Children(func() {
			hdr(tr(c, "sweep.table.col.peak_memory"))
		})
		ui.Box(c).Width(layout.toggleW).Shrink(0)
	})
}

func (s *viewState) renderSweepTableRow(
	c *ui.Context,
	rec core.SweepRecord,
	it core.SweepItem,
	rowIdx int,
	kind sweepTableKind,
	promoted []int,
	table *pageTableState,
	r *sweepResultState,
	layout sweepTableLayout,
) ui.Element {
	t := tokens(c)
	selected := table.Selected != nil && *table.Selected == rowIdx
	winner := sweepIsRecommendedItem(rec, it.Index)
	running := it.Status == core.SweepItemRunning
	excluded := it.Status == core.SweepItemExcluded
	okScale := stateScale(c, stateSuccess)
	var rowFocusEl ui.Element

	ui.Column(c.Key(fmt.Sprintf("sweep-row-wrap-%s-%d", rec.ID, it.Index))).FillWidth().MinWidth(0).Gap(0).Children(func() {
		align := ui.Center
		if layout.compact {
			align = ui.Start
		}
		rowBox := ui.Row(c).FillWidth().AlignItems(align).Gap(layout.colGap).Padding(10, layout.padX)
		if winner || selected {
			accentBar := t.Color.Accent
			if winner {
				accentBar = semanticAccentColor(c, okScale)
			}
			rowBox.Draw(func(p *ui.Painter, rect ui.Rect) {
				if rect.H > 0 {
					p.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: 3, H: rect.H}, accentBar, 0)
				}
			})
		}

		rowBox.Children(func() {
			var mainBtn ui.Element
			rowKey := fmt.Sprintf("sweep-row-%s-%d", rec.ID, it.Index)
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
				*table.Selected = rowIdx
				table.selectedKey = it.Index
				selected = true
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
					ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(layout.colGap).Children(func() {
						sweepRowIndexCell(c, rec, it, 0, false)
						s.renderSweepRowIdentityCell(c, rec, it, kind, promoted, excluded, false, &rowTips)
						renderSweepRowStatusCell(c, rec, it, 0, false)
					})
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

			toggleIcon := remixicon.ChevronDown
			toggleLabel := trf(c, "sweep.action.expand_row", "index", it.Index+1)
			if selected {
				toggleIcon = remixicon.ChevronUp
				toggleLabel = trf(c, "sweep.action.collapse_row", "index", it.Index+1)
			}
			toggleBtn := ui.ButtonBase(c.Key(fmt.Sprintf("sweep-row-toggle-%s-%d", rec.ID, it.Index))).
				Size(layout.toggleW, layout.toggleW).Shrink(0).Radius(t.Radius.Control).
				AlignItems(ui.Center).Justify(ui.Center).Label(toggleLabel).Expanded(selected)
			if toggleBtn.Pressed() {
				toggleBtn.Background(t.Color.SurfacePressed)
			} else if toggleBtn.Hovered() {
				toggleBtn.Background(t.Color.SurfaceHover)
			}
			if toggleBtn.Clicked() {
				if selected {
					*table.Selected = -1
					table.selectedKey = nil
					if r.dismissedAutoExpand == nil {
						r.dismissedAutoExpand = map[sweepTableKind]bool{}
					}
					r.dismissedAutoExpand[kind] = true
					selected = false
				} else {
					*table.Selected = rowIdx
					table.selectedKey = it.Index
					selected = true
				}
			}
			iconFg := t.Color.FgTertiary
			if selected {
				iconFg = t.Color.FgPrimary
			}
			toggleBtn.Children(func() {
				components.Icon(c, toggleIcon).Size(14, 14).TextColor(iconFg).Role(ui.RoleNone)
			})
		})

		if selected {
			s.renderSweepItemDetail(c, rec, it, r, table, layout)
		}
	})
	return rowFocusEl
}
