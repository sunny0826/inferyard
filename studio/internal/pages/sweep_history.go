package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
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
	byPath       sweepUniqueIndex
	byRunID      sweepUniqueIndex
	byTaskID     sweepUniqueIndex
	byReportPath sweepUniqueIndex
}

func (s *viewState) buildSweepRunLookup() sweepRunLookup {
	lookup := sweepRunLookup{}
	if s.remoteView() || len(s.sweeps) == 0 {
		return lookup
	}
	for _, rec := range s.sweeps {
		if rec.ID == "" {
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
			lookup.byReportPath.add(cleanMatchPath(it.ReportPath), rec.ID)
		}
	}
	return lookup
}

func (l sweepRunLookup) sweepIDForRun(r core.RunSummary) string {
	if id := l.byPath.get(cleanMatchPath(r.Path)); id != "" {
		return id
	}
	return l.byRunID.get(strings.TrimSpace(r.RunId))
}

func (l sweepRunLookup) sweepIDForTask(task core.RunTask) string {
	if id := l.byPath.get(cleanMatchPath(emptyText(task.RunPath))); id != "" {
		return id
	}
	if id := l.byRunID.get(strings.TrimSpace(emptyText(task.RunId))); id != "" {
		return id
	}
	return l.byTaskID.get(strings.TrimSpace(task.TaskId))
}

func (l sweepRunLookup) sweepIDForReport(rep core.ReportSummary) string {
	if id := l.byReportPath.get(cleanMatchPath(rep.Path)); id != "" {
		return id
	}
	matched := ""
	addMatch := func(id string) bool {
		if id == "" {
			return true
		}
		if matched != "" && matched != id {
			matched = ""
			return false
		}
		matched = id
		return true
	}
	for _, rp := range rep.RunPaths {
		if !addMatch(l.byPath.get(cleanMatchPath(emptyText(rp)))) {
			return ""
		}
	}
	if matched != "" {
		return matched
	}
	for _, rid := range rep.RunIds {
		if !addMatch(l.byRunID.get(strings.TrimSpace(rid))) {
			return ""
		}
	}
	return matched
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

func (s *viewState) openSweepFromHistory(sweepID string, returnToHistory bool) {
	if strings.TrimSpace(sweepID) == "" {
		return
	}
	s.historyDetailPath = ""
	s.openSweep(sweepID)
	s.sweepResultUI().returnToHistory = returnToHistory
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
	if resultsRoot == "" && scannedAt == "" {
		return
	}
	t := tokens(c)
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		if resultsRoot != "" {
			disp := trf(c, "dashboard.history.results_root", "path", resultsRoot)
			pathTxt := ui.Text(c, disp).
				FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).
				MaxWidth(460).SingleLine().TruncateMiddle().Selectable()
			studioTooltipIfTruncated(c, pathTxt, disp, resultsRoot, t.Type.Caption, false)
		}
		if resultsRoot != "" && scannedAt != "" {
			ui.Text(c, "·").FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
		}
		if scannedAt != "" {
			ui.Text(c, trf(c, "dashboard.history.meta_scanned", "time", scannedAt)).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
		}
	})
}

func (s *viewState) renderRecentHistoryRunRow(c *ui.Context, r core.RunSummary) {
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
	sweepID := s.findSweepIDForRun(r)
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
	t := tokens(c)
	repCopy := rep
	sweepID := s.findSweepIDForReport(repCopy)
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
					components.Icon(c, reicon.FileText).Size(16, 16).TextColor(t.Color.FgSecondary)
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
