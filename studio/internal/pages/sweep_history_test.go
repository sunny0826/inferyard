package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func TestSweepHistoryLookupSearchAndNavigation(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.Items[0].RunID = "run-sweep-0"
	rec.Items[0].RunPath = "/ws/results/run-sweep-0"
	older := rec
	older.ID = "older000011112222"
	older.Items = []core.SweepItem{rec.Items[0]}
	older.Items[0].RunPath = "/ws/results/older-run-0"
	s.sweeps = []core.SweepRecord{rec, older}

	modelName := "tiny.gguf"
	bundle := core.SweepBundle
	engine := "llama.cpp"
	sweepRun := core.RunSummary{
		RunId:     "run-sweep-0",
		Path:      "/ws/results/run-sweep-0",
		ModelName: &modelName,
		Engine:    &engine,
		Bundle:    &bundle,
		Status:    "complete",
		Sealed:    true,
	}
	olderPathRun := core.RunSummary{
		RunId:     "run-sweep-0",
		Path:      "/ws/results/older-run-0",
		ModelName: &modelName,
		Engine:    &engine,
		Bundle:    &bundle,
		Status:    "complete",
	}
	plainRun := core.RunSummary{
		RunId:     "run-normal-1",
		Path:      "/ws/results/run-normal-1",
		ModelName: &modelName,
		Engine:    &engine,
		Bundle:    &bundle,
		Status:    "complete",
	}
	s.history = core.RunHistoryResponse{StandaloneRuns: []core.RunSummary{sweepRun, olderPathRun, plainRun}}

	// Exact path match takes precedence over RunID match, and normal runs do not match any sweep.
	if got := s.findSweepIDForRun(sweepRun); got != rec.ID {
		t.Fatalf("sweepRun matched %q, want %q", got, rec.ID)
	}
	if got := s.findSweepIDForRun(olderPathRun); got != older.ID {
		t.Fatalf("olderPathRun matched %q, want %q (path match should beat RunID)", got, older.ID)
	}
	if got := s.findSweepIDForRun(plainRun); got != "" {
		t.Fatalf("plainRun matched %q, want empty", got)
	}

	// Remote node view never misattributes local sweeps to remote runs.
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID}},
		{Record: core.NodeRecord{NodeID: "remote-1"}},
	}
	s.nodes.activeID = "remote-1"
	if got := s.findSweepIDForRun(sweepRun); got != "" {
		t.Fatalf("remote view matched local sweep %q", got)
	}
	s.nodes.activeID = core.LocalNodeID

	// Searching "sweep" or short batch ID filters matching sweep runs.
	s.historyQuery = "sweep"
	filtered := s.filterHistoryRuns(s.historyRuns())
	if len(filtered) != 2 {
		t.Fatalf("query 'sweep' returned %d runs, want 2", len(filtered))
	}
	s.historyQuery = sweepShortID(older.ID)
	filtered = s.filterHistoryRuns(s.historyRuns())
	if len(filtered) != 1 || filtered[0].Path != olderPathRun.Path {
		t.Fatalf("query short ID returned %+v", filtered)
	}
	s.historyQuery = ""

	// Opening sweep from history clears drawer, preserves returnToHistory across report view, and restores History tab on close.
	s.benchmarksTab = benchmarksTabHistory
	s.historyDetailPath = sweepRun.Path
	s.openSweepFromHistory(rec.ID, true)
	if s.historyDetailPath != "" || s.openedSweepID() != rec.ID || s.selected != "benchmarks" {
		t.Fatalf("openSweepFromHistory state wrong: detail=%q sweep=%q page=%q", s.historyDetailPath, s.openedSweepID(), s.selected)
	}
	s.openSweepReport(rec.ID, rec.Items[0].ReportPath)
	s.openSweep(rec.ID) // Returning from report to same sweep must keep returnToHistory.
	s.closeSweep()
	if s.openedSweepID() != "" || s.benchmarksTab != benchmarksTabHistory || s.historyDetailPath != "" {
		t.Fatalf("closeSweep did not restore History tab: sweep=%q tab=%d detail=%q", s.openedSweepID(), s.benchmarksTab, s.historyDetailPath)
	}

	// Render History table, History drawer, and Recent runs list with mixed sweep/non-sweep entries.
	s.benchmarksTab = benchmarksTabHistory
	tt := ui.NewTester(func(c *ui.Context) {
		s.historyView(c)
		s.historyOverlays(c)
		s.renderRecentHistoryRunRow(c, sweepRun)
		s.renderRecentHistoryRunRow(c, plainRun)
	}, 1280, 1200)
	tt.Frame()
	s.historyDetailPath = sweepRun.Path
	tt.Frame()
}
