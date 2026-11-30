package pages

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
)

func (s *viewState) renderPreparingSweepRow(c *ui.Context, activeID string) {
	t := tokens(c)
	r := s.sweepResultUI()
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-sweep-prep-"+activeID)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading:   func() { engineIconBox(c, s.engineIconHint(s.engine), 32, iconR) },
			Title:     tr(c, "sweep.tab"),
			Subtitle:  tr(c, "sweep.state.preparing"),
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					inlineBadge(c, tr(c, "sweep.state.preparing"), stateActive, badgeOptions{Size: sizeSM, Style: badgeDot})
					if outlineIconButton(c, reicon.Square, tr(c, "sweep.action.cancel")).Disabled(r.cancellingID == activeID).Clicked() {
						s.cancelSweep(activeID)
					}
				})
			},
		})
	})
}

func (s *viewState) renderReadOnlySweepsFallback(c *ui.Context) {
	if s.sweepsError != nil {
		errorView(c, s.sweepsError)
	}
	if len(s.sweeps) == 0 {
		return
	}
	section(c, tr(c, "sweep.list.saved_group"), func() {
		for _, rec := range s.sweeps {
			s.renderSweepListRow(c, rec)
		}
	})
}

// renderSweepListRow renders one sweep batch row inside the Benchmarks list.
func (s *viewState) renderSweepListRow(c *ui.Context, rec core.SweepRecord) {
	t := tokens(c)
	done, failed, excluded, skipped, _ := sweepProgressCounts(rec)
	total := len(rec.Items)
	finished := done + failed + excluded + skipped
	recCopy := rec
	title := rec.Base.Model + " · " + rec.Base.Engine
	sub := trf(c, "sweep.list.subtitle", "done", done, "total", total, "elapsed", sweepElapsedText(rec, time.Now))
	cardEl, rowR := compactCard(c, ui.Column(c.Key("bench-sweep-"+rec.ID)).FillWidth(), t.Density.Tight)
	iconR := concentricRadius(rowR, t.Density.Row)
	cardEl.Children(func() {
		listRow(c, listRowOptions{
			Radius:    rowR,
			BoldTitle: true,
			Leading:   func() { engineIconBox(c, s.engineIconHint(recCopy.Base.Engine), 32, iconR) },
			Title:     title,
			Subtitle:  sub,
			Trailing: func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					inlineBadge(c, tr(c, "sweep.tab"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
					inlineBadge(c, sweepStateLabel(recCopy.State), sweepStateKind(recCopy.State), badgeOptions{Size: sizeSM, Style: badgeDot})
					if recCopy.State == core.SweepStateInterrupted && !s.environmentMissing() {
						if outlineIconButton(c, reicon.Play, tr(c, "sweep.action.continue")).Disabled(s.busy || s.activeSweepID() != "").Clicked() {
							s.continueSweep(recCopy.ID, false)
						}
					}
				})
			},
			OnClick: func() { s.openSweep(recCopy.ID) },
		})
		if recCopy.State == core.SweepStateRunning && total > 0 {
			ui.Box(c).FillWidth().Padding(0, t.Density.Stack, t.Density.Tight, t.Density.Stack).Children(func() {
				progressBar(c, float64(finished)/float64(total), title).Height(4)
			})
		}
	})
}

func (s *viewState) renderRunningSweeps(c *ui.Context) bool {
	activeID := s.activeSweepID()
	found, listedActive := false, false
	for _, rec := range s.sweeps {
		if rec.State != core.SweepStateRunning {
			continue
		}
		found = true
		if rec.ID == activeID {
			listedActive = true
		}
		s.renderSweepListRow(c, rec)
	}
	if activeID != "" && !listedActive {
		found = true
		s.renderPreparingSweepRow(c, activeID)
	}
	return found
}

func (s *viewState) renderInterruptedSweepsSection(c *ui.Context) {
	var interrupted []core.SweepRecord
	for _, rec := range s.sweeps {
		if rec.State == core.SweepStateInterrupted {
			interrupted = append(interrupted, rec)
		}
	}
	if len(interrupted) == 0 {
		return
	}
	section(c, tr(c, "sweep.list.interrupted_group"), func() {
		for _, rec := range interrupted {
			s.renderSweepListRow(c, rec)
		}
	})
}

func sweepNeedsQualityBackfill(rec core.SweepRecord) bool {
	for _, it := range rec.Items {
		if it.Metrics != nil && it.Metrics.QualityComplete == nil && strings.TrimSpace(it.ReportPath) != "" {
			return true
		}
	}
	return false
}

func preserveSweepQualityBackfill(next *core.SweepRecord, prev core.SweepRecord) {
	if next == nil || next.ID != prev.ID || len(next.Items) != len(prev.Items) {
		return
	}
	for i := range next.Items {
		cur, old := &next.Items[i], prev.Items[i]
		if cur.Metrics == nil || cur.Metrics.QualityComplete != nil || old.Metrics == nil || old.Metrics.QualityComplete == nil {
			continue
		}
		if cur.RunID != old.RunID || cur.ReportPath != old.ReportPath {
			continue
		}
		v := *old.Metrics.QualityComplete
		cur.Metrics.QualityComplete = &v
		if !v {
			cur.Metrics.Rate = nil
		} else if cur.Metrics.Rate == nil && old.Metrics.Rate != nil {
			r := *old.Metrics.Rate
			cur.Metrics.Rate = &r
		}
	}
}
