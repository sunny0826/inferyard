package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

type caseDetailItem struct {
	Key             string
	CaseID          string
	Category        string
	StateLabel      string
	StateKind       stateKind
	QualityText     string
	QualityKind     stateKind
	HasQualityBadge bool
	DurationText    string
	ErrorCategory   string
	Prompt          string
	Response        string
	ExpectedAnswer  string
	ShowExpected    bool
	IsReport        bool
	Index           int
	Total           int
	OnPrev          func()
	OnNext          func()
}

func (s *viewState) copyCaseText(c *ui.Context, content string) {
	s.copyToClipboardKeys(c, content, "detail.case_drawer.copied", "detail.case_drawer.copied", "detail.case_drawer.copy_failed")
}

func caseModalIconButton(c *ui.Context, variant components.ButtonVariant, icon func() *ui.SVG, iconSize float32, label string, disabled bool) ui.Element {
	return withDisabledTooltip(c, label, func() ui.Element {
		t := tokens(c)
		b := components.Button(c, "", variant).Size(28, 28).Padding(0).Radius(t.Radius.Control).Label(label).Disabled(disabled)
		iconColor := t.Color.FgSecondary
		if variant == components.ButtonOutline {
			bg := hoverPressColor(b, t.Color.Surface, t.Color.SurfaceHover, t.Color.SurfacePressed, disabled)
			iconColor = t.Color.FgPrimary
			if disabled {
				bg, iconColor = t.Color.Sunken, t.Color.FgTertiary
			}
			b.Background(bg).Border(1, t.Color.BorderDefault)
		} else if disabled {
			iconColor = t.Color.FgTertiary
		} else if b.Pressed() || b.Hovered() {
			iconColor = t.Color.FgPrimary
		}
		b.Children(func() { components.Icon(c, icon).Size(iconSize, iconSize).TextColor(iconColor).Role(ui.RoleNone) })
		return b
	})
}

func (s *viewState) caseDetailDrawer(c *ui.Context, modalKey string, open *bool, item caseDetailItem) {
	c.Key(modalKey)
	if !*open {
		ui.Overlay(c, func() {})
		return
	}

	t := tokens(c)
	winW, winH := c.Size()
	if winW <= 0 {
		winW = 1120
	}
	if winH <= 0 {
		winH = 800
	}

	hasPrompt := strings.TrimSpace(item.Prompt) != ""
	hasResponse := strings.TrimSpace(item.Response) != ""
	showExpected := item.ShowExpected && strings.TrimSpace(item.ExpectedAnswer) != ""
	split := hasPrompt && (hasResponse || showExpected) && winW >= 860

	modalW := min(float32(640), max(float32(360), winW-80))
	if winW >= 860 {
		modalW = min(float32(940), max(float32(720), winW-80))
	}
	maxModalH := min(float32(680), max(float32(340), winH-96))
	bodyMaxH := max(float32(200), maxModalH-92)

	ariaTitle := tr(c, "detail.case_drawer.title")
	headerTitle := item.CaseID
	if headerTitle == "" {
		headerTitle = ariaTitle
	}
	scrim := t.Color.Backdrop
	requestRecede()

	ui.Overlay(c, func() {
		ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(scrim).
			Transition(scrimTransition(motionPreview))
		back := ui.Row(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).
			AlignItems(ui.Center).Justify(ui.Center).Padding(t.Density.Page).Modal()
		if back.Clicked() || back.OverlayShortcut(0, ui.KeyEscape) {
			*open = false
		}
		if item.OnPrev != nil && back.OverlayShortcut(0, ui.KeyLeft) {
			item.OnPrev()
		}
		if item.OnNext != nil && back.OverlayShortcut(0, ui.KeyRight) {
			item.OnNext()
		}

		back.Children(func() {
			panel := applyShadow(
				ui.Column(c).Lang(uiLang(c)).Role(ui.RoleDialog).Label(ariaTitle).
					Width(modalW).MaxWidthPercent(94).Height(maxModalH).
					Padding(0).Gap(0).
					Background(t.Color.Elevated).
					Border(1, t.Color.BorderDefault).
					Radius(t.Radius.Modal).Clip().
					TextColor(t.Color.FgPrimary),
				t.Elevation.LG,
			)
			panel.Clicked()
			panel.Children(func() {
				s.caseModalHeader(c, headerTitle, item, func() { *open = false })
				cardDivider(c)

				s.caseModalBody(c, item, hasPrompt, hasResponse, showExpected, split, bodyMaxH)
			})
			previewEntrance(c, panel)
		})
	})
}

func (s *viewState) caseModalHeader(c *ui.Context, headerTitle string, item caseDetailItem, onClose func()) {
	t := tokens(c)
	hasCat := item.Category != "" && item.Category != "—"
	hasDur := item.DurationText != "" && item.DurationText != "—"
	hasErr := item.ErrorCategory != ""
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Density.Section, t.Density.Page, t.Density.Section-2, t.Density.Page).
		Background(t.Color.Elevated).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight + 2).Children(func() {
			rowMinH := badgeRowMinHeight(c)
			ui.Row(c).FillWidth().MinHeight(rowMinH).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				titleEl := ui.Text(c, headerTitle).Bold().FontSize(c.Theme().Rem(1.25)).FontFeatures("tnum").
					TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine().Selectable()
				studioTooltipIfTruncated(c, titleEl, headerTitle, headerTitle, c.Theme().Rem(1.25), true)
				if item.StateLabel != "" {
					inlineBadge(c, item.StateLabel, item.StateKind, badgeOptions{Size: sizeSM, Style: badgeDot})
				}
				if item.HasQualityBadge && item.QualityText != "" {
					inlineBadge(c, item.QualityText, item.QualityKind, badgeOptions{Size: sizeSM, Style: badgeSoft})
				} else if item.QualityText != "" && item.QualityText != "—" {
					inlineBadge(c, item.QualityText, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
				}
			})
			ui.Row(c).FillWidth().MinHeight(rowMinH).Wrap().AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
				if hasCat {
					ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
						components.Icon(c, remixicon.Layers).Size(12, 12).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
						ui.Text(c, item.Category).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
					})
				}
				if hasDur {
					ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
						components.Icon(c, remixicon.Clock).Size(12, 12).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
						ui.Text(c, item.DurationText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
					})
				}
				if hasErr {
					inlineBadge(c, item.ErrorCategory, stateDanger, badgeOptions{Size: sizeSM, Style: badgeSoft})
				}
			})
		})

		studioTooltipGroup(c, previewControlsEntrance(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row)), func() {
			if item.Total > 1 {
				counterW := tabularSampleWidth(c, fmt.Sprintf("%d / %d", item.Total, item.Total), t.Type.Caption, 400)
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
					if caseModalIconButton(c, components.ButtonOutline, remixicon.ArrowLeft, 13, tr(c, "detail.case_drawer.prev_case"), item.OnPrev == nil).Clicked() && item.OnPrev != nil {
						item.OnPrev()
					}
					ui.Box(c).MinWidth(counterW).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Text(c, fmt.Sprintf("%d / %d", item.Index+1, item.Total)).
							FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
					})
					if caseModalIconButton(c, components.ButtonOutline, remixicon.ArrowRight, 13, tr(c, "detail.case_drawer.next_case"), item.OnNext == nil).Clicked() && item.OnNext != nil {
						item.OnNext()
					}
				})
				ui.Box(c).Width(1).Height(18).Shrink(0).Background(t.Color.BorderSubtle)
			}
			if caseModalIconButton(c, components.ButtonGhost, remixicon.X, 15, tr(c, "common.close"), false).Clicked() {
				onClose()
			}
		})
	})
}

func casePromptMissingKey(isReport bool) string {
	if isReport {
		return "detail.case_drawer.prompt_unavailable"
	}
	return "detail.case_drawer.prompt_missing"
}

func (s *viewState) caseModalBody(c *ui.Context, item caseDetailItem, hasPrompt, hasResponse, showExpected, split bool, bodyMaxH float32) {
	t := tokens(c)
	if !hasPrompt && !hasResponse && !showExpected {
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(t.Density.Page).Children(func() {
			infoBanner(c, tr(c, casePromptMissingKey(item.IsReport)))
		})
		return
	}

	accentKind := stateActive
	responseIcon := remixicon.CircleCheck
	if item.HasQualityBadge {
		accentKind = item.QualityKind
		if item.QualityKind == stateDanger {
			responseIcon = remixicon.CircleAlert
		}
	}
	expectedColor := semanticAccentColor(c, stateScale(c, stateSuccess))

	renderBody := func(icon func() *ui.SVG, color ui.Color, titleKey, copyKey, body, scrollKey string, padL, padR, padB float32) {
		s.casePaneHeader(c, icon, color, tr(c, titleKey), tr(c, copyKey), body, padL, padR)
		content := func() {
			ui.Column(c).FillWidth().Padding(0, padR, padB, padL).Children(func() {
				ui.Text(c, body).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Selectable()
			})
		}
		if scrollKey != "" {
			ui.Scroll(c.Key(scrollKey)).FillWidth().Grow(1).MinHeight(0).Children(content)
		} else {
			content()
		}
	}
	responseColor := semanticAccentColor(c, stateScale(c, accentKind))

	if split {
		ui.Row(c).FillWidth().Grow(1).MinHeight(0).AlignItems(ui.Stretch).Gap(0).Children(func() {
			ui.Column(c).Grow(42).MinWidth(0).FillHeight().Background(t.Color.Sunken).Children(func() {
				renderBody(remixicon.FileText, t.Color.FgTertiary, "detail.case_drawer.prompt_title", "detail.case_drawer.copy_prompt",
					item.Prompt, "case-prompt-scroll-"+item.Key, t.Density.Page, t.Density.Section, t.Density.Section)
			})
			ui.Box(c).Width(1).FillHeight().Shrink(0).Background(t.Color.BorderSubtle)
			ui.Column(c).Grow(58).MinWidth(0).FillHeight().Background(t.Color.Surface).Children(func() {
				if hasResponse {
					ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
						renderBody(responseIcon, responseColor, "detail.case_drawer.response_title", "detail.case_drawer.copy_response",
							item.Response, "case-response-scroll-"+item.Key, t.Density.Section, t.Density.Page, t.Density.Section)
					})
				}
				if hasResponse && showExpected {
					ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Color.BorderSubtle)
				}
				if showExpected {
					expectedBox := ui.Column(c).FillWidth().MinHeight(0).Background(t.Color.Sunken)
					if hasResponse {
						expectedBox.MaxHeight(max(float32(120), bodyMaxH*0.45)).Shrink(0)
					} else {
						expectedBox.Grow(1)
					}
					expectedBox.Children(func() {
						renderBody(remixicon.CircleCheck, expectedColor, "detail.case_drawer.expected_title", "detail.case_drawer.copy_expected",
							item.ExpectedAnswer, "case-expected-scroll-"+item.Key, t.Density.Section, t.Density.Page, t.Density.Section)
					})
				}
			})
		})
		return
	}

	ui.Scroll(c.Key("case-single-scroll-" + item.Key)).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(0).Children(func() {
			if hasPrompt {
				ui.Column(c).FillWidth().MinHeight(124).Background(t.Color.Sunken).Children(func() {
					renderBody(remixicon.FileText, t.Color.FgTertiary, "detail.case_drawer.prompt_title", "detail.case_drawer.copy_prompt",
						item.Prompt, "", t.Density.Page, t.Density.Page, t.Density.Page)
				})
			} else {
				ui.Column(c).FillWidth().Padding(t.Density.Section, t.Density.Page).Children(func() {
					infoBanner(c, tr(c, casePromptMissingKey(item.IsReport)))
				})
			}
			if hasResponse {
				if hasPrompt {
					cardDivider(c)
				}
				ui.Column(c).FillWidth().MinHeight(124).Background(t.Color.Surface).Children(func() {
					renderBody(responseIcon, responseColor, "detail.case_drawer.response_title", "detail.case_drawer.copy_response",
						item.Response, "", t.Density.Page, t.Density.Page, t.Density.Page)
				})
			}
			if showExpected {
				if hasPrompt || hasResponse {
					cardDivider(c)
				}
				ui.Column(c).FillWidth().MinHeight(104).Background(t.Color.Sunken).Children(func() {
					renderBody(remixicon.CircleCheck, expectedColor, "detail.case_drawer.expected_title", "detail.case_drawer.copy_expected",
						item.ExpectedAnswer, "", t.Density.Page, t.Density.Page, t.Density.Page)
				})
			}
		})
	})
}

func (s *viewState) casePaneHeader(c *ui.Context, icon func() *ui.SVG, iconColor ui.Color, label, copyLabel, body string, padLeft, padRight float32) {
	t := tokens(c)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight+2).
		Padding(t.Density.Stack+2, padRight, t.Density.Stack, padLeft).Children(func() {
		components.Icon(c, icon).Size(13, 13).TextColor(iconColor).Shrink(0).Role(ui.RoleNone)
		titleEl := ui.Text(c, label).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
		studioTooltipIfTruncated(c, titleEl, label, label, t.Type.Caption, true)
		if caseModalIconButton(c, components.ButtonGhost, remixicon.Copy, 14, copyLabel, false).Clicked() {
			s.copyCaseText(c, body)
		}
	})
}

func isFailedQuality(quality *string) bool {
	q := emptyText(quality)
	return q == "fail" || q == "failed"
}

func bindCaseItemNavigation(item *caseDetailItem, idx, total int, selectIdx func(int)) {
	item.Index, item.Total = idx, total
	if idx > 0 {
		prev := idx - 1
		item.OnPrev = func() { selectIdx(prev) }
	}
	if idx+1 < total {
		next := idx + 1
		item.OnNext = func() { selectIdx(next) }
	}
}

func detailCaseItem(c *ui.Context, item core.CaseProgress) caseDetailItem {
	qKind, hasQBadge := reportQualityBadgeKind(item.QualityState)
	cat := ""
	if item.Category != nil && *item.Category != "" {
		cat = categoryLabelFor(c, *item.Category)
	}
	dur := ""
	if item.DurationMs != nil {
		dur = formatDurationMs(item.DurationMs)
	}
	return caseDetailItem{
		Key: "detail-" + item.CaseId, CaseID: item.CaseId, Category: cat,
		StateLabel: stateLabel(item.State), StateKind: caseStateKind(item.State),
		QualityText: caseQuality(item), QualityKind: qKind, HasQualityBadge: hasQBadge,
		DurationText: dur, ErrorCategory: emptyText(item.ErrorCategory),
		Prompt: emptyText(item.Prompt), Response: emptyText(item.Response),
		ExpectedAnswer: emptyText(item.ReferenceAnswer), ShowExpected: isFailedQuality(item.QualityState),
	}
}

func reportCaseItem(c *ui.Context, runID string, idx int, req core.ReportRequest) caseDetailItem {
	qKind, hasQBadge := reportQualityBadgeKind(req.Quality)
	dur := ""
	if req.LatencyMS != nil {
		dur = reportScaled(req.LatencyMS, 1000, "s")
	}
	return caseDetailItem{
		Key: fmt.Sprintf("report-%s-%d-%s", runID, idx, req.CaseID), CaseID: reportText(req.CaseID),
		Category: reportText(categoryLabelFor(c, req.CategoryLabel)),
		StateLabel: reportText(stateLabel(req.State)), StateKind: caseStateKind(req.State),
		QualityText: reportQualityFor(c, req.Quality), QualityKind: qKind, HasQualityBadge: hasQBadge,
		DurationText: dur, Prompt: emptyText(req.Prompt), Response: emptyText(req.Response),
		ExpectedAnswer: emptyText(req.ReferenceAnswer), ShowExpected: isFailedQuality(req.Quality), IsReport: true,
	}
}

func (s *viewState) detailCaseDrawer(c *ui.Context, d *core.RunTaskDetail) {
	open := s.detailCaseID != "" && d != nil && d.Progress != nil
	var item caseDetailItem
	if open {
		cases := d.Progress.Cases
		idx := -1
		for i := range cases {
			if cases[i].CaseId == s.detailCaseID {
				idx = i
				break
			}
		}
		if idx < 0 {
			open, s.detailCaseID = false, ""
		} else {
			s.casesTable.selectedKey = cases[idx].CaseId
			item = detailCaseItem(c, cases[idx])
			bindCaseItemNavigation(&item, idx, len(cases), func(next int) {
				s.detailCaseID = cases[next].CaseId
				s.casesTable.selectedKey = cases[next].CaseId
				s.casesTablePage = next / 50
			})
		}
	}
	s.caseDetailDrawer(c, "detail-case-drawer", &open, item)
	if !open {
		s.detailCaseID = ""
	}
}

func (s *viewState) reportCaseDrawer(c *ui.Context, report *reportViewState, run core.ReportRun) {
	open := report != nil && report.detailCaseOpen && report.detailCaseIndex >= 0 && report.detailCaseIndex < len(run.Requests)
	var item caseDetailItem
	if open {
		idx := report.detailCaseIndex
		report.requests.selectedKey = idx
		item = reportCaseItem(c, run.Source.RunID, idx, run.Requests[idx])
		bindCaseItemNavigation(&item, idx, len(run.Requests), func(next int) {
			report.detailCaseIndex = next
			report.requests.selectedKey = next
			report.requestsPage = next / reportRequestPageSize
		})
	}
	s.caseDetailDrawer(c, "report-case-drawer", &open, item)
	if !open && report != nil {
		report.detailCaseOpen, report.detailCaseIndex = false, -1
	}
}
