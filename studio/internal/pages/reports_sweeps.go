package pages

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) findSweepIDForReportRun(reference string, run core.ReportRun) string {
	nodeID := core.LocalNodeID
	if nid, _, ok := remoteReportReferenceParts(reference); ok {
		nodeID = nid
	}
	lookup := s.buildSweepRunLookupForNode(nodeID)
	return findSweepIDForRunWithLookup(lookup, run)
}

func findSweepIDForRunWithLookup(lookup sweepRunLookup, run core.ReportRun) string {
	if id := lookup.byPath.get(cleanMatchPath(run.Source.Path)); id != "" {
		return id
	}
	if !lookup.partial {
		if id := lookup.byRunID.get(strings.TrimSpace(run.Source.RunID)); id != "" {
			return id
		}
	}
	return ""
}

func (s *viewState) findSweepIDForOpenedReport() string {
	report := s.openedReport
	if report == nil {
		return ""
	}
	ref := strings.TrimSpace(report.reference)
	nodeID := core.LocalNodeID
	if nid, _, ok := remoteReportReferenceParts(ref); ok {
		nodeID = nid
	}
	lookup := s.buildSweepRunLookupForNode(nodeID)
	for _, urep := range s.reportSummaries() {
		if urep.ReportRef == ref || (!urep.IsRemote && nodeID == core.LocalNodeID && (urep.ReportId == ref || cleanMatchPath(urep.Path) == cleanMatchPath(ref))) {
			if id := lookup.sweepIDForUnifiedReport(urep); id != "" {
				return id
			}
			break
		}
	}
	if id := lookup.byReportPath.get(normalizeReportLookupKey(ref)); id != "" {
		return id
	}
	if !lookup.partial && nodeID == core.LocalNodeID {
		if id := lookup.byReportID.get(displayName(ref)); id != "" {
			return id
		}
	}
	if report.index != nil && report.run >= 0 && report.run < len(report.index.Runs) {
		return findSweepIDForRunWithLookup(lookup, report.index.Runs[report.run])
	}
	return ""
}

func (s *viewState) openNewSweepBenchmark() {
	if s.remoteView() {
		if !s.activeNode().Online || s.busy {
			return
		}
		if s.sweepResult != nil {
			s.sweepResult.returnToReports = false
			s.sweepResult.returnReportRef = ""
			s.sweepResult.returnReportRun = 0
		}
		s.closeSweep()
		s.closeOpenedReport()
		s.openRemoteNewBenchmark()
		s.navigateToNow("benchmarks", "")
		w := s.ensureSpeedWorkspace()
		w.selected, w.sweep = false, true
		w.typeTab, w.typeTabSeen = 2, 2
		return
	}
	if s.newTaskEntryHint() != "" {
		return
	}
	s.newBenchmark()
	w := s.ensureSpeedWorkspace()
	w.selected, w.sweep = false, true
	w.typeTab, w.typeTabSeen = 2, 2
}

func sweepEffectiveRecommendation(rec core.SweepRecord) *core.SweepRecommendation {
	if rec.Recommendation != nil {
		return rec.Recommendation
	}
	if rec.State == core.SweepStateCompleted && len(rec.Items) > 0 {
		r := core.RecommendSweep(rec.Items, rec.SpeedFloorTPS)
		return &r
	}
	return nil
}

func (s *viewState) sweepsReportsTabView(c *ui.Context) {
	t := tokens(c)
	if s.sweepsError != nil {
		errorRecoveryBanner(c, s.sweepsError, func() {
			refreshIconButton(c, tr(c, "reports.list.retry_load"), false).OnClick(s.refreshAction)
		})
		if len(s.sweeps) == 0 {
			return
		}
	}
	if !s.loaded || s.hydrating {
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Card.Padding), materialCard).Children(func() {
			activitySpinner(c, tr(c, "reports.list.loading"))
			ui.Text(c, tr(c, "reports.list.loading")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})
		return
	}
	if len(s.sweeps) == 0 {
		canStart := (!s.remoteView() && s.newTaskEntryHint() == "") || (s.remoteView() && s.activeNode().Online && !s.busy)
		var emptyAction func()
		if canStart {
			emptyAction = func() {
				primaryButton(c, tr(c, "sweep.action.start")).OnClick(s.openNewSweepBenchmark)
			}
		}
		emptyGuideCard(c, emptyGuideOptions{
			Icon:        remixicon.SlidersHorizontal,
			Title:       tr(c, "reports.sweeps.empty_title"),
			Description: tr(c, "reports.sweeps.empty_description"),
			Surface:     emptyCard,
			Action:      emptyAction,
		})
		return
	}

	multiNode := len(s.nodes.snapshots) > 1
	if !multiNode {
		for _, rec := range s.sweeps {
			if cmp.Or(strings.TrimSpace(rec.NodeID), core.LocalNodeID) != core.LocalNodeID {
				multiNode = true
				break
			}
		}
	}
	list := ui.Column(c).FillWidth().Gap(t.Density.Stack)
	items := beginStaggerList(c, list, t.Density.Stack)
	list.Children(func() {
		for _, rec := range s.sweeps {
			recCopy := rec
			items.item("report-sweep-"+recCopy.ID, func() {
				s.renderReportSweepCard(c, recCopy, multiNode)
			})
		}
	})
	items.end()
}

func (s *viewState) renderReportSweepCard(c *ui.Context, rec core.SweepRecord, multiNode bool) {
	t := tokens(c)
	r := s.sweepResultUI()
	done, failed, excluded, skipped, active := sweepProgressCounts(rec)
	total := len(rec.Items)
	finished := done + failed + excluded + skipped
	title := sweepRecordTitle(rec)
	multiEngineCombo := rec.IsCombo() && len(rec.Combo.Engines) > 1
	singleEngine := strings.TrimSpace(rec.Base.Engine)
	if singleEngine == "" && rec.IsCombo() && len(rec.Combo.Engines) == 1 {
		singleEngine = strings.TrimSpace(rec.Combo.Engines[0])
	}
	nodeID := cmp.Or(strings.TrimSpace(rec.NodeID), core.LocalNodeID)
	openBatch := func() { s.openSweepFromReports(rec.ID, "") }

	cardBox := applyMaterial(c, ui.Column(c.Key("reports-sweep-card-"+rec.ID)).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Padding(t.Card.PaddingY, t.Card.PaddingX), materialCard)
	if cardBox.Hovered() && !c.Preferences().HighContrast {
		cardBox.Border(t.Card.Edge, t.Color.BorderStrong)
	}
	iconR := concentricRadius(t.Radius.Surface, t.Card.Padding)
	cardBox.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
			headerBtn := ui.Row(c.Key("open-report-sweep-"+rec.ID)).Grow(1).MinWidth(200).AlignItems(ui.Center).Gap(t.Density.Stack).
				Padding(t.Density.Hairline, t.Density.Tight).Radius(t.Radius.Control).
				Role(ui.RoleButton).Focusable().Label(title).OnClick(openBatch)
			if headerBtn.Pressed() {
				headerBtn.Background(t.Color.SurfacePressed)
			} else if headerBtn.Hovered() {
				headerBtn.Background(t.Color.SurfaceHover)
			}
			headerBtn.Children(func() {
				if multiEngineCombo {
					ui.Box(c).Size(40, 40).Radius(iconR).Shrink(0).
						Background(brandIconTileBg(c)).Border(1, t.Color.BorderSubtle).
						AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						components.Icon(c, remixicon.SlidersHorizontal).Size(18, 18).TextColor(t.Color.FgPrimary)
					})
				} else {
					engineIconBox(c, s.engineIconHint(cmp.Or(singleEngine, rec.Family)), 40, iconR)
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						ui.Text(c, title).Bold().FontSize(t.Type.CardTitle).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
						modeKey := "sweep.mode.params"
						if rec.IsCombo() {
							modeKey = "sweep.mode.combo"
						}
						inlineBadge(c, tr(c, modeKey), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
						if !multiEngineCombo && singleEngine != "" && nodeID == core.LocalNodeID {
							computeBackendBadge(c, s.engineComputeBackendByName(singleEngine))
						}
						if multiNode || nodeID != core.LocalNodeID {
							nodeLabel := tr(c, "nodes.reports.local")
							nodeKind := stateNeutral
							if nodeID != core.LocalNodeID {
								nodeKind = stateInfo
								if node, ok := s.findNode(nodeID); ok {
									nodeLabel = s.nodeName(c, node)
								} else {
									nodeLabel = s.remoteNodeDisplayName(nodeID)
								}
							}
							inlineBadge(c, nodeLabel, nodeKind, badgeOptions{Size: sizeSM})
						}
						if r.staleIDs[rec.ID] {
							inlineBadge(c, tr(c, "sweep.result.stale"), stateWarning, badgeOptions{Size: sizeSM})
						}
					})
					meta := []string{
						trf(c, "sweep.result.counts", "done", done, "total", total, "failed", failed, "excluded", excluded),
						trf(c, "sweep.result.floor", "tps", reportDecimal(rec.SpeedFloorTPS)),
						trf(c, "sweep.result.elapsed", "duration", sweepElapsedText(rec, time.Now)),
					}
					ui.Text(c, strings.Join(meta, " · ")).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
				})
			})
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
				inlineBadge(c, sweepStateLabelFor(c, rec.State), sweepStateKind(rec.State), badgeOptions{Size: sizeSM, Style: badgeDot}).
					MinWidth(sweepStateBadgeMinWidth(c))
				if rec.State == core.SweepStateInterrupted && !s.sweepContinueBlocked(rec) {
					outlineIconButton(c, remixicon.Play, tr(c, "sweep.action.continue")).
						AlignSelf(ui.Center).
						Disabled(s.busy || s.activeSweepID() != "").
						OnClick(func() { s.continueSweep(rec.ID, false) })
				} else {
					ui.Box(c).Size(t.Control.MD, t.Control.MD).Shrink(0)
				}
				outlineIconButton(c, remixicon.Eye, tr(c, "sweep.history.open_batch")).
					AlignSelf(ui.Center).
					Label(trf(c, "reports.sweeps.open_aria", "id", sweepShortID(rec.ID))).
					OnClick(openBatch)
			})
		})

		rc := sweepEffectiveRecommendation(rec)
		showProgress := rec.State == core.SweepStateRunning && total > 0
		collapseReveal(c, "reports-sweep-footer-"+rec.ID, showProgress || rc != nil, 0, func() {
			ui.Column(c).FillWidth().MinWidth(0).MinHeight(40).Justify(ui.Center).
				Transition(sizeHeightTransition(c)).Children(func() {
				if showProgress {
					progressBar(c, float64(finished)/float64(total), trf(c, "sweep.result.progress", "finished", finished, "total", total, "remaining", active)).Height(5)
					return
				}
				if rc.Index != nil {
					if winner, ok := rec.ItemByIndex(*rc.Index); ok {
						s.renderReportSweepWinnerStrip(c, rec, winner)
						return
					}
				}
				cardInsetWell(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
					Padding(t.Density.Row, t.Density.Stack)).Children(func() {
					components.Icon(c, remixicon.TriangleAlert).Size(14, 14).Shrink(0).TextColor(stateColor(c, stateWarning))
					noneText := tr(c, "sweep.recommend.none_title") + " · " + trf(c, "sweep.recommend.none_message", "tps", reportDecimal(rec.SpeedFloorTPS))
					noneEl := ui.Text(c, noneText).
						FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, noneEl, noneText, noneText, t.Type.Caption, false)
				})
			})
		})
	})
}

func (s *viewState) renderReportSweepWinnerStrip(c *ui.Context, rec core.SweepRecord, winner core.SweepItem) {
	t := tokens(c)
	scale := stateScale(c, stateSuccess)
	comboText := sweepItemCombo(winner)
	if !rec.IsCombo() {
		comboText = sweepItemParamSummary(rec, winner)
		if comboText == "" {
			comboText = fmt.Sprintf("#%d", winner.Index+1)
		}
	}
	paramSub := ""
	if rec.IsCombo() && len(winner.Values) > 0 {
		paramSub = sweepItemParamSummary(rec, winner)
	}
	metric := core.SweepDisplayMetric(rec)
	metricLabel := tr(c, "sweep.table.col.throughput")
	if metric == core.SweepSpeedDecode {
		metricLabel = tr(c, "sweep.table.col.decode")
	}
	speedStr := formatSweepSpeed(winner.Metrics, metric)
	passStr := formatSweepPassRate(winner.Metrics)
	memStr := formatSweepPeakMemory(winner.Metrics)

	cardInsetWell(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack)).Children(func() {
		components.Icon(c, remixicon.Star).Size(14, 14).Shrink(0).TextColor(semanticAccentColor(c, scale))
		inlineBadge(c, tr(c, "sweep.recommend.title"), stateSuccess, badgeOptions{Size: sizeSM, Style: badgeSoft})
		comboEl := ui.Text(c, comboText).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
		studioTooltipIfTruncated(c, comboEl, comboText, comboText, t.Type.Caption, true)
		if paramSub != "" {
			dispParam := "· " + paramSub
			paramEl := ui.Text(c, dispParam).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
			studioTooltipIfTruncated(c, paramEl, dispParam, paramSub, t.Type.Caption, false)
		}
		ui.Box(c).Grow(1)
		ui.Row(c).Shrink(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if passStr != "—" {
				ui.Text(c, passStr).FontSize(t.Type.Caption).Bold().FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
			}
			if speedStr != "—" {
				inlineBadge(c, metricLabel+" "+speedStr, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
			}
			if memStr != "—" {
				ui.Text(c, memStr).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
			}
		})
	})
}

func (s *viewState) reportSourceView(c *ui.Context, report *reportViewState, run core.ReportRun, sweepID string) {
	t := tokens(c)
	var trailing func()
	if sweepID != "" {
		ref := ""
		if report != nil {
			ref = report.reference
		}
		trailing = func() {
			outlineIconButton(c, remixicon.SlidersHorizontal, tr(c, "sweep.history.open_batch")).
				Label(trf(c, "reports.sweeps.open_aria", "id", sweepShortID(sweepID))).
				OnClick(func() { s.openSweepFromReports(sweepID, ref) })
		}
	}
	var remoteSummary *core.UnifiedReportSummary
	if report != nil && strings.TrimSpace(report.reference) != "" {
		ref := strings.TrimSpace(report.reference)
		for _, urep := range s.reportSummaries() {
			if urep.ReportRef == ref && urep.IsRemote {
				cp := urep
				remoteSummary = &cp
				break
			}
		}
	}
	reportSectionCard(c, remixicon.Server, tr(c, "reports.detail.source.title"), trailing, func() {
		ui.Column(c).FillWidth().Gap(0).Children(func() {
			if remoteSummary != nil {
				parts := []string{unifiedReportNodeName(c, *remoteSummary)}
				if remoteSummary.VerifiedFromRaw {
					parts = append(parts, tr(c, "nodes.reports.verified"))
				} else {
					parts = append(parts, tr(c, "nodes.reports.unverified"))
				}
				if !remoteSummary.SourceOnline {
					parts = append(parts, tr(c, "nodes.remote.offline"))
				}
				reportKVRow(c, tr(c, "reports.detail.source.machine"), strings.Join(parts, " · "), false, false, false)
				reportKVDivider(c)
			}
			reportKVRow(c, tr(c, "reports.detail.source.run"), reportText(run.Source.RunID), true, run.Source.RunID == "", false)
			if sweepID != "" {
				reportKVDivider(c)
				reportKVRow(c, tr(c, "reports.detail.source.batch"), trf(c, "sweep.history.mode", "id", sweepShortID(sweepID)), true, false, false)
			}
			reportKVDivider(c)
			label := tr(c, "reports.detail.source.stop_reason")
			val := stopReasonLabelFor(c, run.Summary.StopReason)
			if compactLayout(c) {
				ui.Column(c).FillWidth().Gap(2).Padding(t.Density.Tight, 0).Children(func() {
					ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					if run.Summary.StopReason == "" {
						ui.Text(c, val).TextColor(t.Color.FgTertiary)
					} else {
						inlineBadge(c, val, stopReasonStateKind(run.Summary.StopReason), badgeOptions{Size: sizeSM, Style: badgeDot})
					}
				})
			} else {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).Padding(t.Density.Tight+1, 0).Children(func() {
					ui.Box(c).Width(c.Theme().Rem(9)).Shrink(0).Children(func() {
						ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					})
					if run.Summary.StopReason == "" {
						ui.Text(c, val).TextColor(t.Color.FgTertiary)
					} else {
						inlineBadge(c, val, stopReasonStateKind(run.Summary.StopReason), badgeOptions{Size: sizeSM, Style: badgeDot})
					}
				})
			}
			if srcPath := strings.TrimSpace(run.Source.Path); srcPath != "" {
				reportKVDivider(c)
				pathKeyValueRow(c, tr(c, "dashboard.history.run_path_label"), srcPath)
			}
		})
	})
}
