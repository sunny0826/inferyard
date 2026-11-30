package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

type sweepRunLookup struct {
	byPath  map[string]string
	byRunID map[string]string
}

func (s *viewState) buildSweepRunLookup() sweepRunLookup {
	lookup := sweepRunLookup{}
	if s.remoteView() || len(s.sweeps) == 0 {
		return lookup
	}
	lookup.byPath = make(map[string]string)
	lookup.byRunID = make(map[string]string)
	for _, rec := range s.sweeps {
		if rec.ID == "" {
			continue
		}
		for _, it := range rec.Items {
			if p := cleanMatchPath(it.RunPath); p != "" {
				if _, exists := lookup.byPath[p]; !exists {
					lookup.byPath[p] = rec.ID
				}
			}
			if id := strings.TrimSpace(it.RunID); id != "" {
				if _, exists := lookup.byRunID[id]; !exists {
					lookup.byRunID[id] = rec.ID
				}
			}
		}
	}
	return lookup
}

func (l sweepRunLookup) sweepIDForRun(r core.RunSummary) string {
	if p := cleanMatchPath(r.Path); p != "" {
		if id := l.byPath[p]; id != "" {
			return id
		}
	}
	if id := strings.TrimSpace(r.RunId); id != "" {
		return l.byRunID[id]
	}
	return ""
}

func (s *viewState) findSweepIDForRun(r core.RunSummary) string {
	return s.buildSweepRunLookup().sweepIDForRun(r)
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
	c.Key(key)
	label := tr(c, "sweep.history.badge")
	btn := inlineBadge(c, label, stateInfo, badgeOptions{Size: sizeSM, Style: badgeOutline}).
		Role(ui.RoleButton).Focusable().Label(label)
	return btn.Clicked()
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
