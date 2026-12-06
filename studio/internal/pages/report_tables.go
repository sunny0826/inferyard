package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

var canonicalCategoryKeys = [][2]string{
	{"instruction", "common.category.instruction"},
	{"extraction", "common.category.extraction"},
	{"qa", "common.category.qa"},
	{"math", "common.category.math"},
	{"classification", "common.category.classification"},
	{"structured", "common.category.structured"},
	{"svg", "common.category.svg"},
}

func categoryLabelFor(c *ui.Context, idOrLabel string) string {
	trimmed := strings.TrimSpace(idOrLabel)
	if trimmed == "" {
		return ""
	}
	for _, pair := range canonicalCategoryKeys {
		id, key := pair[0], pair[1]
		if strings.EqualFold(trimmed, id) ||
			trimmed == l10n.T(l10n.LanguageZhHans, key) ||
			strings.EqualFold(trimmed, l10n.T(l10n.LanguageEn, key)) {
			return tr(c, key)
		}
	}
	return trimmed
}

func (r *reportViewState) categoryView(c *ui.Context, run core.ReportRun) {
	t := tokens(c)
	categories := run.Dashboard.Categories
	var trailing func()
	if len(categories) > 0 {
		trailing = func() {
			inlineBadge(c, trf(c, "reports.tables.categories.count", "count", len(categories)), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
		}
	}
	reportSectionCard(c, remixicon.Layers, tr(c, "reports.tables.categories.title"), trailing, func() {
		if len(categories) == 0 {
			ui.Text(c, tr(c, "reports.tables.categories.empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			return
		}
		columns := []ui.TableColumn{
			{Title: tr(c, "reports.tables.col_category"), MinWidth: c.Theme().Rem(12)},
			{Title: tr(c, "reports.tables.col_pass_denominator"), MinWidth: c.Theme().Rem(14)},
		}
		for _, category := range categories {
			if category.Rate.Excluded == nil || *category.Rate.Excluded > 0 {
				columns = append(columns, ui.TableColumn{Title: tr(c, "reports.tables.col_excluded"), MinWidth: c.Theme().Rem(5)})
				break
			}
		}
		selectableTable(&r.categories, func(i int) any { return categories[i].ID }, func(i int) string {
			label := categoryLabelFor(c, categories[i].ID)
			if label == "" {
				label = categoryLabelFor(c, categories[i].Label)
			}
			return label
		})
		applyMaterial(c, ui.Box(c).FillWidth().MinWidth(0).Clip(), materialInset).Children(func() {
			pageTable(c.Key("report-categories"), &r.categories, tr(c, "reports.tables.categories.aria_label"), columns, len(categories), func(row, col int) {
				category := categories[row]
				label := categoryLabelFor(c, category.ID)
				if label == "" || label == category.ID {
					if mapped := categoryLabelFor(c, category.Label); mapped != "" {
						label = mapped
					}
				}
				switch col {
				case 0:
					catLabel := reportText(label)
					catEl := ui.Text(c, catLabel).Bold().MinWidth(0).SingleLine()
					hoverTooltipIfTruncated(c, catEl, catLabel, catLabel, t.Type.Body, 700)
				case 1:
					rateText := reportRate(category.Rate)
					ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						ui.Text(c, rateText).Bold().FontFeatures("tnum").Shrink(0).SingleLine()
						if run.Dashboard.Quality.Complete && category.Rate.Numerator != nil && category.Rate.Denominator != nil && *category.Rate.Denominator > 0 {
							ratio := float64(*category.Rate.Numerator) / float64(*category.Rate.Denominator)
							barColor := t.Color.Success.Solid
							if ratio < 0.5 {
								barColor = t.Color.Warning.Solid
							}
							ui.Text(c, fmt.Sprintf("%.0f%%", ratio*100)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Shrink(0).SingleLine()
							reportRatioBar(c, ratio, 64, 6, barColor)
						}
					})
				case 2:
					exclText := reportNumber(category.Rate.Excluded)
					exclColor := t.Color.FgTertiary
					if category.Rate.Excluded != nil && *category.Rate.Excluded > 0 {
						exclColor = stateScale(c, stateWarning).Fg
					}
					ui.Text(c, exclText).FontFeatures("tnum").TextColor(exclColor).SingleLine()
				}
			}).MaxHeight(c.Theme().Space(10)*8 + c.Theme().Space(9))
		})
	})
}

const reportRequestPageSize = 50

type indexedReportRequest struct {
	origIndex int
	request   core.ReportRequest
}

func filterReportRequests(c *ui.Context, requests []core.ReportRequest, query, qualityFilter string) []indexedReportRequest {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]indexedReportRequest, 0, len(requests))
	for i, req := range requests {
		qRaw := emptyText(req.Quality)
		switch qualityFilter {
		case "pass":
			if qRaw != "pass" {
				continue
			}
		case "fail":
			if qRaw != "fail" {
				continue
			}
		case "unscorable":
			if qRaw != "unscorable" {
				continue
			}
		}
		if q != "" {
			catLabel := categoryLabelFor(c, req.CategoryLabel)
			haystack := strings.ToLower(req.CaseID + " " + req.CategoryLabel + " " + catLabel + " " + req.State + " " + qRaw)
			if !strings.Contains(haystack, q) {
				continue
			}
		}
		out = append(out, indexedReportRequest{origIndex: i, request: req})
	}
	return out
}

func reportQualityBadgeKind(value *string) (stateKind, bool) {
	if value == nil {
		return stateNeutral, false
	}
	switch *value {
	case "pass":
		return stateSuccess, true
	case "fail":
		return stateDanger, true
	case "unscorable":
		return stateWarning, true
	default:
		return stateNeutral, false
	}
}

func (r *reportViewState) requestView(c *ui.Context, run core.ReportRun) {
	t := tokens(c)
	requests := run.Requests
	totalCount := len(requests)
	filtered := filterReportRequests(c, requests, r.requestsQuery, r.requestsFilter)
	filteredCount := len(filtered)
	pages := max(1, (filteredCount+reportRequestPageSize-1)/reportRequestPageSize)
	r.requestsPage = min(max(0, r.requestsPage), pages-1)

	var trailing func()
	if totalCount > 0 {
		trailing = func() {
			studioTooltipGroup(c, ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
				totalLabel := trf(c, "reports.tables.requests.total", "count", totalCount)
				badgeText := totalLabel
				if filteredCount != totalCount {
					badgeText = fmt.Sprintf("%d / %s", filteredCount, totalLabel)
				}
				badgeSample := fmt.Sprintf("%d / %s", totalCount, totalLabel)
				badgeMinW := tabularSampleWidth(c, badgeSample, c.Theme().Rem(.86), 400) + t.Density.Row*2
				inlineBadge(c, badgeText, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft}).MinWidth(badgeMinW)
				pageStatus := trf(c, "chart.table.page_status", "page", r.requestsPage+1, "totalPages", pages, "count", filteredCount)
				maxPages := max(1, (totalCount+reportRequestPageSize-1)/reportRequestPageSize)
				pageSample := trf(c, "chart.table.page_status", "page", maxPages, "totalPages", maxPages, "count", totalCount)
				ui.Box(c).MinWidth(tabularSampleWidth(c, pageSample, t.Type.Caption, 400)).Shrink(0).AlignItems(ui.End).Children(func() {
					ui.Text(c, pageStatus).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
				})
				if outlineIconButton(c, remixicon.ArrowLeft, tr(c, "reports.tables.requests.prev_page")).Disabled(pages <= 1 || r.requestsPage == 0).Clicked() {
					r.requestsPage--
				}
				if outlineIconButton(c, remixicon.ArrowRight, tr(c, "reports.tables.requests.next_page")).Disabled(pages <= 1 || r.requestsPage >= pages-1).Clicked() {
					r.requestsPage++
				}
			})
		}
	}

	reportSectionCard(c, remixicon.FileText, tr(c, "reports.tables.requests.title"), trailing, func() {
		if totalCount == 0 {
			ui.Text(c, tr(c, "reports.tables.requests.empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			return
		}
		hasScored := false
		hasUnscorable := false
		for _, req := range requests {
			q := emptyText(req.Quality)
			if q == "pass" || q == "fail" || q == "unscorable" {
				hasScored = true
			}
			if q == "unscorable" {
				hasUnscorable = true
			}
		}
		activeFilter := strings.TrimSpace(r.requestsQuery) != "" || r.requestsFilter != ""
		if totalCount >= 5 || hasScored || activeFilter {
			prevQuery, prevFilter := r.requestsQuery, r.requestsFilter
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				searchPlaceholder := tr(c, "reports.tables.requests.search_placeholder")
				box := studioTextBox(c, &r.requestsQuery).Width(220).MaxWidthPercent(100).
					Placeholder(searchPlaceholder).Label(searchPlaceholder)
				if box.Focused() && r.requestsQuery != "" && box.Shortcut(0, ui.KeyEscape) {
					r.requestsQuery = ""
				}
				if hasScored || r.requestsFilter != "" {
					filterOpts := []components.NativeSelectOption[string]{
						{Value: "", Label: tr(c, "dashboard.history.filter.all")},
						{Value: "pass", Label: tr(c, "reports.quality.pass")},
						{Value: "fail", Label: tr(c, "reports.quality.fail")},
					}
					if hasUnscorable || r.requestsFilter == "unscorable" {
						filterOpts = append(filterOpts, components.NativeSelectOption[string]{
							Value: "unscorable", Label: tr(c, "reports.quality.unscorable"),
						})
					}
					segmentedControl(c, tr(c, "reports.tables.col_quality"), &r.requestsFilter, filterOpts)
				}
				ui.Box(c).Grow(1)
				outlineIconButton(c, remixicon.X, tr(c, "common.table.clear_filters")).Disabled(!activeFilter).OnClick(func() {
					r.requestsQuery = ""
					r.requestsFilter = ""
				})
			})
			if r.requestsQuery != prevQuery || r.requestsFilter != prevFilter {
				r.requestsPage = 0
				filtered = filterReportRequests(c, requests, r.requestsQuery, r.requestsFilter)
				filteredCount = len(filtered)
				pages = max(1, (filteredCount+reportRequestPageSize-1)/reportRequestPageSize)
				r.requestsPage = min(max(0, r.requestsPage), pages-1)
			}
		}
		ui.Column(c.Key("report-requests-body")).FillWidth().MinWidth(0).MinHeight(240).
			Transition(sizeHeightTransition(c)).Children(func() {
			if filteredCount == 0 {
				emptyGuideCard(c, emptyGuideOptions{
					Icon:        remixicon.FileSearch,
					Title:       tr(c, "common.table.no_match_title"),
					Description: tr(c, "common.table.no_match_desc"),
					Surface:     emptySunken,
					Action: func() {
						ghostButton(c, tr(c, "common.table.clear_filters")).OnClick(func() {
							r.requestsQuery = ""
							r.requestsFilter = ""
							r.requestsPage = 0
						})
					},
				})
				return
			}
			start := r.requestsPage * reportRequestPageSize
			visible := filtered[start:min(start+reportRequestPageSize, filteredCount)]
			selectableTable(&r.requests, func(i int) any { return visible[i].origIndex }, func(i int) string { return visible[i].request.CaseID })
			columns := []ui.TableColumn{
				{Title: tr(c, "reports.tables.col_case"), MinWidth: c.Theme().Rem(13)},
				{Title: tr(c, "reports.tables.col_category"), MinWidth: c.Theme().Rem(9)},
				{Title: tr(c, "reports.tables.col_execution"), MinWidth: c.Theme().Rem(7)},
				{Title: tr(c, "reports.tables.col_quality"), MinWidth: c.Theme().Rem(7)},
				{Title: tr(c, "reports.tables.col_latency"), MinWidth: c.Theme().Rem(7)},
			}
			applyMaterial(c, ui.Box(c).FillWidth().MinWidth(0).Clip(), materialInset).Children(func() {
				pageTable(c.Key("report-requests"), &r.requests, tr(c, "reports.tables.requests.aria_label"), columns, len(visible), func(row, col int) {
					request := visible[row].request
					switch col {
					case 0:
						ui.Text(c, reportText(request.CaseID)).FontFeatures("tnum").SingleLine().Selectable()
					case 1:
						catLabel := categoryLabelFor(c, request.CategoryLabel)
						catColor := t.Color.FgSecondary
						if catLabel == "" {
							catColor = t.Color.FgTertiary
						}
						ui.Text(c, reportText(catLabel)).TextColor(catColor).SingleLine()
					case 2:
						inlineBadge(c, reportText(stateLabelFor(contextLocale(c), request.State)), caseStateKind(request.State), badgeOptions{Size: sizeSM, Style: badgeDot})
					case 3:
						qText := reportQualityFor(c, request.Quality)
						if kind, ok := reportQualityBadgeKind(request.Quality); ok {
							inlineBadge(c, qText, kind, badgeOptions{Size: sizeSM, Style: badgeSoft})
						} else {
							ui.Text(c, qText).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).SingleLine()
						}
					case 4:
						latColor := t.Color.FgPrimary
						if request.LatencyMS == nil {
							latColor = t.Color.FgTertiary
						}
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
							ui.Text(c, reportScaled(request.LatencyMS, 1000, "s")).FontFeatures("tnum").TextColor(latColor).Grow(1).MinWidth(0).SingleLine()
							components.Icon(c, remixicon.ChevronRight).Size(14, 14).Shrink(0).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
						})
					}
				}).MaxHeight(c.Theme().Space(10)*10 + c.Theme().Space(9))
			})
			if r.requests.clicked || r.requests.submitted {
				if idx := selectedRow(&r.requests, len(visible)); idx >= 0 {
					r.detailCaseIndex = visible[idx].origIndex
					r.detailCaseOpen = true
				}
			}
		})
	})
}

func reportQuality(value *string) string {
	return reportQualityFor(nil, value)
}

func reportQualityFor(c *ui.Context, value *string) string {
	if value == nil {
		return "—"
	}
	switch *value {
	case "pass":
		return tr(c, "reports.quality.pass")
	case "fail":
		return tr(c, "reports.quality.fail")
	case "unscorable":
		return tr(c, "reports.quality.unscorable")
	case "not_scored":
		return tr(c, "reports.quality.not_scored")
	case "not_applicable":
		return tr(c, "reports.quality.not_applicable")
	default:
		return reportText(*value)
	}
}
