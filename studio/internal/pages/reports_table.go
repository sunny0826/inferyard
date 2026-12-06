package pages

import (
	"cmp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

type reportTableRowSpec struct {
	report          core.ReportSummary
	rowKey          string
	modelHint       string
	exclusivity     string
	sweepID         string
	showSource      bool
	isRemote        bool
	sourceName      string
	sourceOnline    bool
	verifiedFromRaw bool
	extraActions    func()
	open            func()
	openRun         func(int)
	expanded        bool
	toggleExpanded  func()
}

func (s *viewState) lookupSweepForUnifiedReport(cache map[string]sweepRunLookup, report core.UnifiedReportSummary) string {
	nodeKey := cmp.Or(strings.TrimSpace(report.NodeID), core.LocalNodeID)
	lookup, ok := cache[nodeKey]
	if !ok {
		lookup = s.buildSweepRunLookupForNode(nodeKey)
		cache[nodeKey] = lookup
	}
	return lookup.sweepIDForUnifiedReport(report)
}

func filterUnifiedReports(c *ui.Context, reports []core.UnifiedReportSummary, sweepIDs map[string]string, query, sourceFilter string) []core.UnifiedReportSummary {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" && sourceFilter == "" {
		return reports
	}
	out := make([]core.UnifiedReportSummary, 0, len(reports))
	for _, rep := range reports {
		sid := sweepIDs[rep.ReportRef]
		switch sourceFilter {
		case "standalone":
			if sid != "" {
				continue
			}
		case "sweep":
			if sid == "" {
				continue
			}
		}
		if q != "" {
			var parts []string
			parts = append(parts, rep.ReportId, rep.ReportRef, unifiedReportNodeName(c, rep), reportHeadingFor(c, rep.ReportSummary))
			if sid != "" {
				parts = append(parts, "sweep", sid, sweepShortID(sid), tr(c, "sweep.history.badge"))
			}
			for _, run := range rep.RunSummaries {
				parts = append(parts, run.RunID, run.Model, run.Engine, run.BundleLabel, run.Backend, core.ComputeBackendLabel(run.Backend), emptyText(run.Title))
			}
			if !strings.Contains(strings.ToLower(strings.Join(parts, " ")), q) {
				continue
			}
		}
		out = append(out, rep)
	}
	return out
}

func (s *viewState) reportsTableView(c *ui.Context) {
	t := tokens(c)
	if s.reportsError != nil {
		errorRecoveryBanner(c, s.reportsError, func() {
			refreshIconButton(c, tr(c, "reports.list.retry_load"), false).OnClick(s.refreshAction)
		})
		return
	}
	if !s.loaded || s.hydrating {
		applyMaterial(c, ui.Row(c.Key("reports-table-loading")).FillWidth().MinHeight(240).AlignItems(ui.Center).Justify(ui.Center).
			Gap(t.Density.Row).Padding(t.Card.Padding).Transition(sizeHeightTransition(c)), materialCard).Children(func() {
			activitySpinner(c, tr(c, "reports.list.loading"))
			ui.Text(c, tr(c, "reports.list.loading")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})
		return
	}
	reports := s.reportSummaries()
	if len(reports) == 0 {
		emptyGuideCard(c, emptyGuideOptions{
			Icon:        remixicon.FileText,
			Title:       tr(c, "reports.list.empty_title"),
			Description: tr(c, "reports.list.empty_description"),
			Surface:     emptyCard,
			Action: func() {
				ui.Row(c).Wrap().Justify(ui.Center).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					primaryButton(c, tr(c, "reports.action.new_task")).OnClick(s.newBenchmark)
					if len(s.sweeps) > 0 {
						outlineButton(c, tr(c, "reports.action.view_batches")).OnClick(func() {
							s.reportsTab = reportsTabSweeps
						})
					}
				})
			},
		})
		return
	}

	lookupCache := map[string]sweepRunLookup{}
	sweepByRef := make(map[string]string, len(reports))
	hasSweepReports := false
	for _, rep := range reports {
		if sid := s.lookupSweepForUnifiedReport(lookupCache, rep); sid != "" {
			sweepByRef[rep.ReportRef] = sid
			hasSweepReports = true
		}
	}

	activeFilter := strings.TrimSpace(s.reportsUI.query) != "" || s.reportsUI.sourceFilter != ""
	showToolbar := len(reports) >= 2 || hasSweepReports || activeFilter
	filtered := filterUnifiedReports(c, reports, sweepByRef, s.reportsUI.query, s.reportsUI.sourceFilter)

	if showToolbar {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			searchPlaceholder := tr(c, "reports.list.search_placeholder")
			box := studioTextBox(c, &s.reportsUI.query).Width(240).MaxWidthPercent(100).
				Placeholder(searchPlaceholder).Label(searchPlaceholder)
			if box.Focused() && s.reportsUI.query != "" && box.Shortcut(0, ui.KeyEscape) {
				s.reportsUI.query = ""
			}
			if hasSweepReports || s.reportsUI.sourceFilter != "" {
				segmentedControl(c, tr(c, "reports.list.filter_label"), &s.reportsUI.sourceFilter, []components.NativeSelectOption[string]{
					{Value: "", Label: tr(c, "dashboard.history.filter.all")},
					{Value: "standalone", Label: tr(c, "reports.list.filter.standalone")},
					{Value: "sweep", Label: tr(c, "sweep.history.badge")},
				})
			}
			ui.Box(c).Grow(1)
			countSummary := trf(c, "common.table.total_count", "count", len(reports))
			if len(filtered) != len(reports) {
				countSummary = trf(c, "common.table.filtered_count", "filtered", len(filtered), "total", len(reports))
			}
			countMinW := max(
				tabularSampleWidth(c, trf(c, "common.table.total_count", "count", len(reports)), t.Type.Caption, 400),
				tabularSampleWidth(c, trf(c, "common.table.filtered_count", "filtered", len(reports), "total", len(reports)), t.Type.Caption, 400),
			)
			ui.Box(c).MinWidth(countMinW).Shrink(0).AlignItems(ui.End).Children(func() {
				ui.Text(c, countSummary).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
			})
			outlineIconButton(c, remixicon.X, tr(c, "common.table.clear_filters")).Disabled(!activeFilter).OnClick(func() {
				s.reportsUI.query = ""
				s.reportsUI.sourceFilter = ""
			})
		})
	}

	ui.Column(c.Key("reports-table-results")).FillWidth().MinWidth(0).MinHeight(220).
		Transition(sizeHeightTransition(c)).Children(func() {
		if len(filtered) == 0 {
			emptyGuideCard(c, emptyGuideOptions{
				Icon:        remixicon.FileSearch,
				Title:       tr(c, "common.table.no_match_title"),
				Description: tr(c, "common.table.no_match_desc"),
				Surface:     emptySunken,
				Action: func() {
					ghostButton(c, tr(c, "common.table.clear_filters")).OnClick(func() {
						s.reportsUI.query = ""
						s.reportsUI.sourceFilter = ""
					})
				},
			})
			return
		}

		multiSource := len(s.nodes.snapshots) > 1 || s.hasCachedRemoteReports()
		layout := s.computeReportTableLayout(c, filtered, sweepByRef)
		tableCard := applyMaterial(c, ui.Column(c.Key("reports-unified-table")).FillWidth().MinWidth(0).Gap(0).Clip(), materialCard)
		tableCard.Children(func() {
			if !layout.compact {
				renderReportsTableHeader(c, layout)
				cardDivider(c)
			}
			for idx, report := range filtered {
				if idx > 0 {
					cardDivider(c)
				}
				sid := sweepByRef[report.ReportRef]
				s.unifiedReportTableRowWithSweep(c, report, multiSource, sid, layout)
			}
		})
	})
}

func renderReportTableRow(c *ui.Context, spec reportTableRowSpec, layout reportTableLayout) {
	t := tokens(c)
	report := spec.report
	totalRuns := len(report.RunSummaries)
	canToggle := !report.Unreadable && spec.toggleExpanded != nil && totalRuns > 1
	metrics := summarizeReportRowMetrics(c, report)
	headingText := reportHeadingFor(c, report)

	ui.Column(c.Key(spec.rowKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		align := ui.Center
		if layout.compact {
			align = ui.Start
		}
		rowBox := ui.Row(c).FillWidth().AlignItems(align).Gap(layout.colGap).
			Padding(10, layout.padX)
		rowBox.Children(func() {
			var mainBtn ui.Element
			if layout.compact {
				mainBtn = ui.Column(c.Key("open-"+spec.rowKey)).Grow(1).MinWidth(0).Gap(4)
			} else {
				mainBtn = ui.Row(c.Key("open-"+spec.rowKey)).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(layout.colGap)
			}
			if spec.open != nil {
				mainBtn.Role(ui.RoleButton).Focusable().Label(headingText).OnClick(spec.open)
				if mainBtn.Pressed() {
					rowBox.Background(t.Color.SurfacePressed)
				} else if rowBox.Hovered() {
					rowBox.Background(t.Color.SurfaceHover)
				}
			}
			mainBtn.Children(func() {
				renderReportIdentityCell(c, spec, headingText)
				if !report.Unreadable {
					if layout.compact {
						ui.Box(c).FillWidth().Padding(0, 0, 0, 38).Children(func() {
							renderReportCompactMetrics(c, metrics)
						})
					} else {
						renderReportEngineCell(c, metrics, layout.engineW)
						renderReportPassCell(c, metrics, layout.passW)
						renderReportSpeedCell(c, metrics, layout.throughputW)
						renderReportMemoryCell(c, metrics, layout.memoryW)
					}
				}
			})

			actionsRow := ui.Row(c).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Gap(6)
			if !layout.compact {
				actionsRow.Width(layout.actionsW)
			}
			studioTooltipGroup(c, actionsRow, func() {
				if spec.extraActions != nil {
					spec.extraActions()
				}
				if canToggle {
					renderReportExpandToggleButton(c, spec, totalRuns)
				}
				outlineIconButton(c, remixicon.Eye, tr(c, "reports.list.open")).
					AlignSelf(ui.Center).
					Label(trf(c, "reports.list.open_aria", "id", report.ReportId)).
					OnClick(spec.open)
			})
		})

		if canToggle {
			renderReportExpandedRuns(c, spec, layout, totalRuns)
		}
	})
}

func renderReportExpandToggleButton(c *ui.Context, spec reportTableRowSpec, totalRuns int) {
	t := tokens(c)
	toggleLabel := trf(c, "reports.list.expand_runs", "count", totalRuns)
	toggleIcon := remixicon.ChevronDown
	if spec.expanded {
		toggleLabel = tr(c, "reports.list.collapse_runs")
		toggleIcon = remixicon.ChevronUp
	}
	var btn ui.Element
	if spec.expanded && !c.Preferences().HighContrast {
		face := neutralTactileIconFace(c)
		face.restBg = t.Color.AccentSelection
		face.hoverBg = t.Color.AccentSelection
		face.restBorder = t.Color.Accent.Alpha(.38)
		face.hoverBorder = t.Color.Accent.Alpha(.55)
		btn = studioSquareIconButton(c, toggleIcon, toggleLabel, face, t.Color.Accent)
	} else {
		btn = outlineIconButton(c, toggleIcon, toggleLabel)
	}
	btn.AlignSelf(ui.Center).Expanded(spec.expanded).OnClick(spec.toggleExpanded)
}

func renderReportIdentityCell(c *ui.Context, spec reportTableRowSpec, headingText string) {
	t := tokens(c)
	report := spec.report
	distinctModels := 0
	if !report.Unreadable {
		distinctModels = reportDistinctModelCount(report)
	}

	ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		if report.Unreadable {
			scale := t.Color.Danger
			ui.Box(c).Size(30, 30).Radius(t.Radius.SM).Shrink(0).
				Background(scale.SubtleBg).Border(1, scale.Border).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				components.Icon(c, remixicon.CircleAlert).Size(15, 15).TextColor(semanticAccentColor(c, scale))
			})
		} else {
			modelIconBox(c, spec.modelHint, 30, t.Radius.SM)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
				if distinctModels > 1 && len(report.RunSummaries) > 0 {
					primary := reportListRunTitle(report.RunSummaries[0])
					titleEl := ui.Text(c, primary).FontWeight(600).FontSize(t.Type.Body).
						TextColor(t.Color.FgPrimary).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
					reportTruncatedTooltip(c, titleEl, primary, headingText, t.Type.Body, 600)
					inlineBadge(c, trf(c, "reports.list.models_count", "count", distinctModels), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
				} else {
					titleEl := ui.Text(c, headingText).FontWeight(600).FontSize(t.Type.Body).
						TextColor(t.Color.FgPrimary).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
					reportTruncatedTooltip(c, titleEl, headingText, headingText, t.Type.Body, 600)
				}
				if spec.sweepID != "" {
					inlineBadge(c, tr(c, "sweep.history.badge"), stateInfo, badgeOptions{Size: sizeSM, Style: badgeOutline})
				}
				if !report.Unreadable && spec.exclusivity == core.ExclusivityExternal {
					inlineBadge(c, tr(c, "reports.exclusivity.external"), stateWarning, badgeOptions{Size: sizeSM, Style: badgeSoft})
				}
			})

			if report.Unreadable {
				ui.Text(c, tr(c, "reports.list.unreadable_body")).FontSize(t.Type.Caption).TextColor(t.Color.Danger.Fg).SingleLine()
			} else {
				renderReportRowMetaLine(c, spec)
			}
		})
	})
}

func renderReportRowMetaLine(c *ui.Context, spec reportTableRowSpec) {
	t := tokens(c)
	report := spec.report

	fullBundle := ""
	runCountText := ""
	if len(report.RunSummaries) <= 1 {
		fullBundle = reportBundleLabel(report)
	} else {
		if shared, ok := reportSharedBundleLabel(report); ok && shared != "" {
			fullBundle = shared
		}
		runCountText = trf(c, "reports.list.run_count", "count", len(report.RunIds))
	}
	bundleLabel := shortReportBundleLabel(fullBundle)
	shortTS, fullTS := "", ""
	if report.ModifiedAt != nil {
		shortTS, fullTS = formatReportListTimestamp(*report.ModifiedAt)
	}
	showExclusive := spec.exclusivity == core.ExclusivityExclusive

	if !spec.showSource && !showExclusive && bundleLabel == "" && runCountText == "" && shortTS == "" {
		return
	}

	ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(3).Children(func() {
		hasPrev := false
		emitSep := func() {
			if hasPrev {
				ui.Text(c, "·").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
			}
			hasPrev = true
		}

		if spec.showSource && spec.sourceName != "" {
			emitSep()
			maxNodeW := c.Theme().Rem(11)
			if spec.isRemote {
				tipParts := []string{trf(c, "nodes.reports.remote", "node", spec.sourceName)}
				if spec.verifiedFromRaw {
					tipParts = append(tipParts, tr(c, "nodes.reports.verified"))
				} else {
					tipParts = append(tipParts, tr(c, "nodes.reports.unverified"))
				}
				if !spec.sourceOnline {
					tipParts = append(tipParts, tr(c, "nodes.reports.offline"))
				}
				nameColor := t.Color.FgSecondary
				nodeCluster := ui.Row(c).MinWidth(0).Shrink(1).AlignItems(ui.Center).Gap(4)
				nodeCluster.Children(func() {
					dot := ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0)
					if spec.sourceOnline {
						dot.Background(t.Color.Success.Solid)
					} else {
						dot.Border(1.25, t.Color.FgTertiary)
					}
					ui.Text(c, spec.sourceName).FontSize(t.Type.Caption).FontWeight(500).TextColor(nameColor).
						MaxWidth(maxNodeW).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
					if spec.verifiedFromRaw {
						components.Icon(c, remixicon.CircleCheck).Size(12, 12).Shrink(0).TextColor(semanticAccentColor(c, t.Color.Success)).Role(ui.RoleNone)
					} else {
						components.Icon(c, remixicon.Info).Size(12, 12).Shrink(0).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
					}
				})
				studioTooltip(c, nodeCluster, strings.Join(tipParts, " · "))
			} else {
				localEl := ui.Text(c, spec.sourceName).FontSize(t.Type.Caption).FontWeight(500).TextColor(t.Color.FgSecondary).
					MaxWidth(maxNodeW).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
				reportTruncatedTooltip(c, localEl, spec.sourceName, spec.sourceName, t.Type.Caption, 500)
			}
		}

		if showExclusive {
			emitSep()
			ui.Text(c, tr(c, "reports.exclusivity.exclusive")).FontSize(t.Type.Caption).
				TextColor(semanticAccentColor(c, t.Color.Success)).Shrink(0).SingleLine()
		}

		if bundleLabel != "" {
			emitSep()
			bundleEl := ui.Text(c, bundleLabel).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(t.Color.FgSecondary).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
			reportTruncatedTooltip(c, bundleEl, bundleLabel, fullBundle, t.Type.Caption, 400)
		}

		if runCountText != "" {
			emitSep()
			ui.Text(c, runCountText).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(t.Color.FgSecondary).Shrink(0).SingleLine()
		}

		if shortTS != "" {
			emitSep()
			tsEl := ui.Text(c, shortTS).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
			if fullTS != "" && fullTS != shortTS {
				studioTooltip(c, tsEl, fullTS)
			}
		}
	})
}

func renderReportExpandedRuns(c *ui.Context, spec reportTableRowSpec, layout reportTableLayout, totalRuns int) {
	t := tokens(c)
	report := spec.report
	allDecode := reportSummaryAllDecode(report)
	multiBackend := len(reportSummaryBackends(report)) > 1
	cardMeta := newReportCardMeta(c, report)

	collapseReveal(c, spec.rowKey+"-extra-runs", spec.expanded, 0, func() {
		guideX := layout.padX + 14
		guideColor := t.Color.BorderDefault
		ui.Column(c).FillWidth().Background(t.Color.Sunken).Children(func() {
			cardDivider(c)
			for idx, run := range report.RunSummaries {
				if idx > 0 {
					ui.Box(c).FillWidth().Padding(0, layout.padX, 0, layout.padX+36).Draw(func(p *ui.Painter, r ui.Rect) {
						if r.H > 0 {
							p.Fill(ui.Rect{X: r.X + guideX, Y: r.Y, W: 2, H: r.H}, guideColor, 0)
						}
					}).Children(func() {
						cardDivider(c)
					})
				}
				renderReportSubRunRow(c, spec.rowKey, idx, totalRuns, cardMeta, allDecode, multiBackend, layout, run, spec.openRun)
			}
		})
	})
}
