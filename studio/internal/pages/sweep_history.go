package pages

import (
	"cmp"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

type sweepUniqueIndex struct {
	values    map[string]string
	ambiguous map[string]bool
}

func (idx *sweepUniqueIndex) add(key, sweepID string) {
	if key == "" || sweepID == "" {
		return
	}
	if idx.values == nil {
		idx.values = make(map[string]string)
	}
	if idx.ambiguous[key] {
		return
	}
	if prev, ok := idx.values[key]; ok && prev != sweepID {
		delete(idx.values, key)
		if idx.ambiguous == nil {
			idx.ambiguous = make(map[string]bool)
		}
		idx.ambiguous[key] = true
		return
	}
	idx.values[key] = sweepID
}

func (idx sweepUniqueIndex) get(key string) string {
	if key == "" || idx.ambiguous[key] {
		return ""
	}
	return idx.values[key]
}

type sweepRunLookup struct {
	partial      bool
	byPath       sweepUniqueIndex
	byRunID      sweepUniqueIndex
	byTaskID     sweepUniqueIndex
	byReportPath sweepUniqueIndex
	byReportID   sweepUniqueIndex
}

func normalizeReportLookupKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "remote://") {
		return trimmed
	}
	return cleanMatchPath(trimmed)
}

func (s *viewState) buildSweepRunLookup() sweepRunLookup {
	return s.buildSweepRunLookupForNode(s.activeNodeID())
}

func (s *viewState) buildSweepRunLookupForNode(nodeID string) sweepRunLookup {
	targetNode := cmp.Or(strings.TrimSpace(nodeID), core.LocalNodeID)
	lookup := sweepRunLookup{partial: s.sweepsPartial || s.sweepsError != nil}
	for _, rec := range s.sweeps {
		if rec.ID == "" || cmp.Or(strings.TrimSpace(rec.NodeID), core.LocalNodeID) != targetNode {
			continue
		}
		for _, it := range rec.Items {
			lookup.byPath.add(cleanMatchPath(it.RunPath), rec.ID)
			for _, p := range it.PriorRunPaths {
				lookup.byPath.add(cleanMatchPath(p), rec.ID)
			}
			lookup.byRunID.add(strings.TrimSpace(it.RunID), rec.ID)
			for _, rid := range it.PriorRunIDs {
				lookup.byRunID.add(strings.TrimSpace(rid), rec.ID)
			}
			lookup.byTaskID.add(strings.TrimSpace(it.TaskID), rec.ID)
			for _, tid := range it.PriorTaskIDs {
				lookup.byTaskID.add(strings.TrimSpace(tid), rec.ID)
			}
			repKey := normalizeReportLookupKey(it.ReportPath)
			lookup.byReportPath.add(repKey, rec.ID)
			if repKey != "" && !strings.HasPrefix(repKey, "remote://") {
				if base := filepath.Base(repKey); base != "" && base != "." && base != "/" {
					lookup.byReportID.add(base, rec.ID)
				}
			}
		}
	}
	return lookup
}

func (l sweepRunLookup) sweepAttributionForRun(r core.RunSummary) (string, bool) {
	if id := l.byPath.get(cleanMatchPath(r.Path)); id != "" {
		return id, false
	}
	if l.partial {
		return "", false
	}
	rid := strings.TrimSpace(r.RunId)
	if rid != "" && l.byRunID.ambiguous[rid] {
		return "", true
	}
	return l.byRunID.get(rid), false
}

func (l sweepRunLookup) sweepIDForRun(r core.RunSummary) string {
	id, _ := l.sweepAttributionForRun(r)
	return id
}

func (l sweepRunLookup) sweepIDForTask(task core.RunTask) string {
	if id := l.byPath.get(cleanMatchPath(emptyText(task.RunPath))); id != "" {
		return id
	}
	if !l.partial {
		if id := l.byRunID.get(strings.TrimSpace(emptyText(task.RunId))); id != "" {
			return id
		}
	}
	return l.byTaskID.get(strings.TrimSpace(task.TaskId))
}

func (l sweepRunLookup) sweepIDForReport(rep core.ReportSummary) string {
	runCount := max(len(rep.RunIds), len(rep.RunPaths), len(rep.RunSummaries))
	if runCount <= 1 {
		if id := l.byReportPath.get(normalizeReportLookupKey(rep.Path)); id != "" {
			return id
		}
		if !l.partial {
			if id := l.byReportID.get(strings.TrimSpace(rep.ReportId)); id != "" {
				return id
			}
		}
	}
	if runCount == 0 {
		return ""
	}
	matched := ""
	for i := range runCount {
		id := ""
		if i < len(rep.RunPaths) {
			id = l.byPath.get(cleanMatchPath(emptyText(rep.RunPaths[i])))
		}
		if id == "" && !l.partial && i < len(rep.RunIds) {
			id = l.byRunID.get(strings.TrimSpace(rep.RunIds[i]))
		}
		if id == "" && !l.partial && i < len(rep.RunSummaries) {
			id = l.byRunID.get(strings.TrimSpace(rep.RunSummaries[i].RunID))
		}
		if id == "" {
			return ""
		}
		if matched != "" && matched != id {
			return ""
		}
		matched = id
	}
	return matched
}

func (l sweepRunLookup) sweepIDForUnifiedReport(urep core.UnifiedReportSummary) string {
	if id := l.byReportPath.get(normalizeReportLookupKey(urep.ReportRef)); id != "" {
		return id
	}
	if urep.IsRemote && len(urep.RemoteRunPaths) > 0 {
		rep := urep.ReportSummary
		hasPath := false
		for _, rp := range rep.RunPaths {
			if strings.TrimSpace(emptyText(rp)) != "" {
				hasPath = true
				break
			}
		}
		if !hasPath {
			rep.RunPaths = make([]*string, len(urep.RemoteRunPaths))
			for i := range urep.RemoteRunPaths {
				p := urep.RemoteRunPaths[i]
				rep.RunPaths[i] = &p
			}
			return l.sweepIDForReport(rep)
		}
	}
	return l.sweepIDForReport(urep.ReportSummary)
}

func (s *viewState) enrichTaskForDisplay(task core.RunTask) core.RunTask {
	if strings.TrimSpace(task.ModelName) != "" && strings.TrimSpace(task.EngineName) != "" {
		return task
	}
	taskID := strings.TrimSpace(task.TaskId)
	runID := strings.TrimSpace(emptyText(task.RunId))
	runPath := cleanMatchPath(emptyText(task.RunPath))
	for _, rec := range s.sweeps {
		if !s.sweepOnActiveNode(rec) {
			continue
		}
		for _, it := range rec.Items {
			matched := (taskID != "" && strings.TrimSpace(it.TaskID) == taskID) ||
				(runPath != "" && cleanMatchPath(it.RunPath) == runPath) ||
				(runID != "" && strings.TrimSpace(it.RunID) == runID)
			if !matched {
				continue
			}
			if strings.TrimSpace(task.ModelName) == "" {
				task.ModelName = strings.TrimSpace(it.Request.Model)
			}
			if strings.TrimSpace(task.EngineName) == "" {
				task.EngineName = strings.TrimSpace(it.Request.Engine)
			}
			if strings.TrimSpace(task.EngineFamily) == "" {
				if it.Family != "" {
					task.EngineFamily = it.Family
				} else {
					task.EngineFamily = rec.Family
				}
			}
			return task
		}
	}
	return task
}

func (s *viewState) sweepAttributionForRun(r core.RunSummary) (string, bool) {
	return s.buildSweepRunLookup().sweepAttributionForRun(r)
}

func (s *viewState) findSweepIDForRun(r core.RunSummary) string {
	return s.buildSweepRunLookup().sweepIDForRun(r)
}

func (s *viewState) findSweepIDForTask(task core.RunTask) string {
	return s.buildSweepRunLookup().sweepIDForTask(task)
}

func (s *viewState) findSweepIDForReport(rep core.ReportSummary) string {
	return s.buildSweepRunLookup().sweepIDForReport(rep)
}

func (s *viewState) findSweepIDForUnifiedReport(urep core.UnifiedReportSummary) string {
	return s.buildSweepRunLookupForNode(urep.NodeID).sweepIDForUnifiedReport(urep)
}

func (s *viewState) openSweepFromHistory(sweepID string, returnToHistory bool) {
	if strings.TrimSpace(sweepID) == "" {
		return
	}
	s.historyDetailPath = ""
	s.openSweep(sweepID)
	r := s.sweepResultUI()
	r.returnToHistory = returnToHistory
	r.returnToReports = false
	r.returnReportRef = ""
	r.returnReportRun = 0
}

func sweepHistoryBadgeClicked(c *ui.Context, key string) bool {
	t := tokens(c)
	scale := stateScale(c, stateInfo)
	label := tr(c, "sweep.history.badge")
	btn := ui.ButtonBase(c).Key(key).Label(label).Shrink(0).AlignSelf(ui.Center).
		AlignItems(ui.Center).Justify(ui.Center).
		Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Full).
		Background(t.Color.Surface).Border(1, scale.Border)
	if btn.Hovered() {
		btn.Background(t.Color.SurfaceHover)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(c.Theme().Rem(.86)).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
	})
	enter := btn.Shortcut(0, ui.KeyEnter)
	return btn.Clicked() || enter
}

func (s *viewState) renderHistoryMetadataFooter(c *ui.Context) {
	resultsRoot := strings.TrimSpace(emptyText(s.history.ResultsRoot))
	if resultsRoot == "" {
		resultsRoot = strings.TrimSpace(emptyText(s.settings.Effective.ResultsRoot))
	}
	scannedAt := strings.TrimSpace(formatTimestamp(s.history.ScannedAt))
	t := tokens(c)
	ui.Row(c.Key("history-metadata-footer")).FillWidth().MinHeight(captionLineHeight(c)).
		Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Transition(sizeHeightTransition(c)).Children(func() {
		if resultsRoot == "" && scannedAt == "" {
			return
		}
		if resultsRoot != "" {
			disp := trf(c, "dashboard.history.results_root", "path", resultsRoot)
			pathTxt := ui.Text(c, disp).
				FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).
				MinWidth(0).MaxWidth(460).SingleLine().TruncateMiddle().Selectable()
			studioTooltipIfTruncated(c, pathTxt, disp, resultsRoot, t.Type.Caption, false)
		}
		if resultsRoot != "" && scannedAt != "" {
			ui.Text(c, "·").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
		}
		if scannedAt != "" {
			ui.Text(c, trf(c, "dashboard.history.meta_scanned", "time", scannedAt)).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
		}
	})
}

func (s *viewState) renderRecentHistoryRunRow(c *ui.Context, r core.RunSummary) {
	s.renderRecentHistoryRunRowWithLookup(c, r, s.buildSweepRunLookup())
}

func (s *viewState) renderRecentHistoryRunRowWithLookup(c *ui.Context, r core.RunSummary, lookup sweepRunLookup) {
	t := tokens(c)
	loc := contextLocale(c)
	modelTitle := historyModel(r)
	title := modelTitle
	if b := strings.TrimSpace(emptyText(r.Bundle)); b != "" {
		title = modelTitle + " · " + b
	}
	subParts := []string{runScore(r)}
	if started := historyStarted(r); started != "—" {
		subParts = append(subParts, started)
	}
	runPath := r.Path
	sweepID := lookup.sweepIDForRun(r)
	openedSweep := false
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-recent-run-"+runPath)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			Selected:  s.historyDetailPath != "" && s.historyDetailPath == runPath,
			BoldTitle: true,
			Leading:   func() { modelIconBox(c, s.modelIconHint(modelTitle), 32, iconR) },
			Title:     title,
			Subtitle:  strings.Join(subParts, " · "),
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					if sweepID != "" {
						if sweepHistoryBadgeClicked(c, "bench-recent-sweep-"+runPath) {
							openedSweep = true
							s.openSweepFromHistory(sweepID, false)
						}
					}
					if s.canResumeHistoryRun(r) {
						inlineBadge(c, tr(c, "dashboard.history.badge_resumable"), stateWarning, badgeOptions{Size: sizeSM})
					}
					inlineBadge(c, stateLabelFor(loc, r.Status), historyStatusKind(r.Status), badgeOptions{Size: sizeSM, Style: badgeDot})
				})
			},
			OnClick: func() {
				if !openedSweep && s.openedSweepID() == "" {
					s.openHistoryRunDetail(runPath)
				}
			},
		})
	})
}

func (s *viewState) renderRecentReportRow(c *ui.Context, rep core.ReportSummary) {
	s.renderRecentReportRowWithLookup(c, rep, s.buildSweepRunLookup())
}

func (s *viewState) renderRecentReportRowWithLookup(c *ui.Context, rep core.ReportSummary, lookup sweepRunLookup) {
	t := tokens(c)
	repCopy := rep
	sweepID := lookup.sweepIDForReport(repCopy)
	openedSweep := false
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-recent-rep-"+rep.ReportId)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading: func() {
				ui.Box(c).Size(32, 32).Radius(iconR).Shrink(0).AlignSelf(ui.Center).
					Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					components.Icon(c, remixicon.FileText).Size(16, 16).TextColor(t.Color.FgSecondary)
				})
			},
			Title:    reportHeadingFor(c, repCopy),
			Subtitle: reportSubheadingFor(c, repCopy),
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					if sweepID != "" {
						if sweepHistoryBadgeClicked(c, "bench-recent-rep-sweep-"+repCopy.ReportId) {
							openedSweep = true
							s.openSweepFromHistory(sweepID, false)
						}
					}
					if !repCopy.Unreadable {
						exclusivityBadge(c, s.reportExclusivity(repCopy.ReportId))
					}
					inlineBadge(c, tr(c, "benchmarks.badge.report"), stateSuccess, badgeOptions{Size: sizeSM})
				})
			},
			OnClick: func() {
				if !openedSweep && s.openedSweepID() == "" {
					s.openReport(repCopy.ReportId)
				}
			},
		})
	})
}
