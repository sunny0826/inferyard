package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func caseStateKind(state string) stateKind {
	switch state {
	case "done", "complete", "completed":
		return stateSuccess
	case "running", "starting":
		return stateActive
	case "failed":
		return stateDanger
	case "cancelled":
		return stateWarning
	default:
		return stateNeutral
	}
}

func countCaseOutcomes(cases []core.CaseProgress) (passCount, failCount int) {
	for _, item := range cases {
		if item.State == "failed" {
			failCount++
		} else if q := emptyText(item.QualityState); q == "pass" || q == "passed" {
			passCount++
		}
	}
	return passCount, failCount
}

func (s *viewState) detailCasesTable(c *ui.Context, p *core.RunProgress, taskRunning bool) {
	tok := tokens(c)
	const detailCasePageSize = 50
	totalCases := len(p.Cases)
	pages := max(1, (totalCases+detailCasePageSize-1)/detailCasePageSize)
	s.casesTablePage = min(max(0, s.casesTablePage), pages-1)
	collapseReveal(c, "detail-cases-pagination", pages > 1, 0, func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().MinHeight(tok.Control.MD).Wrap().AlignItems(ui.Center).Gap(tok.Density.Row), func() {
			ui.Text(c, trf(c, "detail.table.page_status", "page", s.casesTablePage+1, "totalPages", pages, "count", totalCases)).
				FontSize(tok.Type.Caption).FontFeatures("tnum").TextColor(tok.Color.FgSecondary)
			ui.Box(c).Grow(1)
			if outlineIconButton(c, remixicon.ArrowLeft, tr(c, "detail.table.prev_page")).Disabled(s.casesTablePage == 0).Clicked() {
				s.casesTablePage--
			}
			if outlineIconButton(c, remixicon.ArrowRight, tr(c, "detail.table.next_page")).Disabled(s.casesTablePage == pages-1).Clicked() {
				s.casesTablePage++
			}
		})
	})
	start := s.casesTablePage * detailCasePageSize
	visibleCases := p.Cases[start:min(start+detailCasePageSize, totalCases)]
	columns := []ui.TableColumn{
		{Title: tr(c, "detail.col.case"), MinWidth: 160},
		{Title: tr(c, "detail.col.status"), MinWidth: 108},
		{Title: tr(c, "detail.col.category"), MinWidth: 96},
		{Title: tr(c, "detail.col.quality"), MinWidth: 88},
		{Title: tr(c, "detail.col.duration"), MinWidth: 88},
		{Title: tr(c, "detail.col.error_category"), MinWidth: 132},
	}
	selectableTable(&s.casesTable, func(i int) any { return visibleCases[i].CaseId }, func(i int) string { return visibleCases[i].CaseId })
	tableLabel := tr(c, "detail.cases_table_label")
	loc := contextLocale(c)
	rowCellMinH := max(float32(36)-c.Theme().Space(3), captionLineHeight(c)+tok.Density.Tight*2+2)
	applyMaterial(c, ui.Box(c.Key("detail-cases-inset")).FillWidth().MinWidth(0).Clip().Transition(sizeHeightTransition(c)), materialInset).Children(func() {
		tbl := pageTable(c, &s.casesTable, tableLabel, columns, len(visibleCases), func(row, col int) {
			item := visibleCases[row]
			switch col {
			case 0:
				ui.Text(c, item.CaseId).FontFeatures("tnum").SingleLine().Selectable()
				return
			case 1:
				live := taskRunning && (item.State == "running" || item.State == "starting")
				inlineBadge(c, stateLabelFor(loc, item.State), caseStateKind(item.State), badgeOptions{Size: sizeSM, Style: badgeDot, Live: live})
				return
			case 2:
				rawCat := ""
				if item.Category != nil {
					rawCat = categoryLabelFor(c, *item.Category)
				}
				catText := optionalTextFor(c, &rawCat)
				if rawCat == "" {
					catText = optionalTextFor(c, nil)
				}
				catColor := tok.Color.FgSecondary
				if rawCat == "" {
					catColor = tok.Color.FgTertiary
				}
				ui.Text(c, catText).TextColor(catColor).SingleLine().Selectable()
				return
			case 3:
				qText := caseQualityFor(c, item)
				ui.Row(c).MinHeight(rowCellMinH).AlignItems(ui.Center).Children(func() {
					switch emptyText(item.QualityState) {
					case "pass", "passed":
						inlineBadge(c, qText, stateSuccess, badgeOptions{Size: sizeSM, Style: badgeSoft})
					case "fail", "failed":
						inlineBadge(c, qText, stateDanger, badgeOptions{Size: sizeSM, Style: badgeSoft})
					case "unscorable":
						inlineBadge(c, qText, stateWarning, badgeOptions{Size: sizeSM, Style: badgeSoft})
					default:
						ui.Text(c, qText).FontSize(tok.Type.Caption).TextColor(tok.Color.FgTertiary).SingleLine().Selectable()
					}
				})
				return
			case 4:
				durText := formatDurationMs(item.DurationMs)
				durColor := tok.Color.FgPrimary
				if item.DurationMs == nil {
					durColor = tok.Color.FgTertiary
				}
				ui.Text(c, durText).FontFeatures("tnum").TextColor(durColor).SingleLine().Selectable()
				return
			case 5:
				errText := caseErrorCategoryFor(c, item)
				errColor := tok.Color.FgTertiary
				if item.ErrorCategory != nil && *item.ErrorCategory != "" {
					errColor = stateScale(c, stateDanger).Fg
				}
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(tok.Density.Tight).Children(func() {
					ui.Text(c, errText).TextColor(errColor).Grow(1).MinWidth(0).SingleLine().Selectable()
					components.Icon(c, remixicon.ChevronRight).Size(14, 14).Shrink(0).TextColor(tok.Color.FgTertiary).Role(ui.RoleNone)
				})
				return
			}
		}).Label(tableLabel)
		if len(visibleCases) == 0 {
			tbl.Height(detailCasesTableHeight(c.Theme(), 0))
		} else {
			tbl.Height(detailCasesTableMaxHeight)
		}
	})
	if s.casesTable.clicked || s.casesTable.submitted {
		if idx := selectedRow(&s.casesTable, len(visibleCases)); idx >= 0 {
			s.detailCaseID = visibleCases[idx].CaseId
		}
	}
}

// detailCasesTableMaxHeight caps the live-progress case table so long runs
// scroll inside the card instead of pushing the resource charts off screen.
const detailCasesTableMaxHeight float32 = 300

// detailCasesTableHeight sizes the live-progress case table to its rows: the
// header plus one row per case, keeping a single row when no case has arrived
// yet, and never growing past detailCasesTableMaxHeight. Row and header
// heights follow components.Table and components.TableRow.
func detailCasesTableHeight(theme *ui.Theme, rows int) float32 {
	rowHeight := theme.Space(8)
	headerHeight := theme.Space(8) + 1
	return min(headerHeight+rowHeight*float32(max(1, rows)), detailCasesTableMaxHeight)
}

func progressHeadline(p *core.RunProgress) string {
	label := l10n.TRf("detail.headline_cases", "done", p.Done, "total", progressTotal(p.Total))
	if phase := emptyText(p.Phase); phase != "" {
		return stateLabel(phase) + " · " + label
	}
	return label
}

func caseQuality(item core.CaseProgress) string {
	return caseQualityFor(nil, item)
}

func caseQualityFor(c *ui.Context, item core.CaseProgress) string {
	if item.QualityState == nil || *item.QualityState == "" {
		return "—"
	}
	return reportQualityFor(c, item.QualityState)
}

func caseErrorCategory(item core.CaseProgress) string {
	return caseErrorCategoryFor(nil, item)
}

func caseErrorCategoryFor(_ *ui.Context, item core.CaseProgress) string {
	if item.ErrorCategory != nil && *item.ErrorCategory != "" {
		return *item.ErrorCategory
	}
	return "—"
}

func optionalText(value *string) string {
	return optionalTextFor(nil, value)
}

func optionalTextFor(_ *ui.Context, value *string) string {
	if value == nil || *value == "" {
		return "—"
	}
	return *value
}
