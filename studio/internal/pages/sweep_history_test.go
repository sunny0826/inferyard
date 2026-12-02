package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestSweepHistoryLookupSearchAndNavigation(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.Items[0].TaskID = "task-sweep-0"
	rec.Items[0].RunID = "run-sweep-0"
	rec.Items[0].RunPath = "/ws/results/run-sweep-0"
	rec.Items[0].PriorRunIDs = []string{"run-prior-0"}
	rec.Items[0].PriorRunPaths = []string{"/ws/results/run-prior-0"}
	older := rec
	older.ID = "older000011112222"
	older.Items = []core.SweepItem{rec.Items[0]}
	older.Items[0].TaskID = "task-older-0"
	older.Items[0].RunPath = "/ws/results/older-run-0"
	older.Items[0].PriorRunIDs = nil
	older.Items[0].PriorRunPaths = nil
	older.Items[0].ReportPath = "/ws/reports/rep-older"
	s.sweeps = []core.SweepRecord{rec, older}

	modelName := "tiny.gguf"
	bundle := core.SweepBundle
	engine := "llama.cpp"
	sweepRun := core.RunSummary{
		RunId: "run-sweep-0", Path: "/ws/results/run-sweep-0",
		ModelName: &modelName, Engine: &engine, Bundle: &bundle, Status: "complete", Sealed: true,
	}
	priorAttemptRun := core.RunSummary{
		RunId: "run-prior-0", Path: "/ws/results/run-prior-0",
		ModelName: &modelName, Engine: &engine, Bundle: &bundle, Status: "partial",
	}
	olderPathRun := core.RunSummary{
		RunId: "run-sweep-0", Path: "/ws/results/older-run-0",
		ModelName: &modelName, Engine: &engine, Bundle: &bundle, Status: "complete",
	}
	movedAmbiguousRun := core.RunSummary{
		RunId: "run-sweep-0", Path: "/ws/results/moved-elsewhere",
		ModelName: &modelName, Engine: &engine, Bundle: &bundle, Status: "complete",
	}
	plainRun := core.RunSummary{
		RunId: "run-normal-1", Path: "/ws/results/run-normal-1",
		ModelName: &modelName, Engine: &engine, Bundle: &bundle, Status: "complete",
	}
	s.history = core.RunHistoryResponse{StandaloneRuns: []core.RunSummary{sweepRun, priorAttemptRun, olderPathRun, plainRun}}

	// Exact path match works; prior restarted attempt retains sweep attribution; ambiguous RunID never guesses wrong batch.
	if got := s.findSweepIDForRun(sweepRun); got != rec.ID {
		t.Fatalf("sweepRun matched %q, want %q", got, rec.ID)
	}
	if got := s.findSweepIDForRun(priorAttemptRun); got != rec.ID {
		t.Fatalf("priorAttemptRun matched %q, want %q", got, rec.ID)
	}
	if got := s.findSweepIDForRun(olderPathRun); got != older.ID {
		t.Fatalf("olderPathRun matched %q, want %q", got, older.ID)
	}
	if got := s.findSweepIDForRun(movedAmbiguousRun); got != "" {
		t.Fatalf("ambiguous moved RunID matched %q, want empty", got)
	}
	if got := s.findSweepIDForRun(plainRun); got != "" {
		t.Fatalf("plainRun matched %q, want empty", got)
	}

	// Tasks and Reports in Recent section also attribute to their sweep batch; mixed-batch reports stay unattributed.
	runPath := sweepRun.Path
	runID := sweepRun.RunId
	if got := s.findSweepIDForTask(core.RunTask{TaskId: "task-sweep-0", RunPath: &runPath, RunId: &runID}); got != rec.ID {
		t.Fatalf("task matched %q, want %q", got, rec.ID)
	}
	if got := s.findSweepIDForReport(core.ReportSummary{ReportId: "rep-0", Path: rec.Items[0].ReportPath, RunPaths: []*string{&runPath}}); got != rec.ID {
		t.Fatalf("single-sweep report matched %q, want %q", got, rec.ID)
	}
	olderPath := olderPathRun.Path
	if got := s.findSweepIDForReport(core.ReportSummary{ReportId: "rep-mix", Path: "/ws/reports/rep-mix", RunPaths: []*string{&runPath, &olderPath}}); got != "" {
		t.Fatalf("mixed-batch report matched %q, want empty", got)
	}
	// Mixed report where second batch's run directory was removed (nil path, RunID still present) or mixed with standalone run.
	if got := s.findSweepIDForReport(core.ReportSummary{
		ReportId: "rep-mix-missing-path", Path: "/ws/reports/rep-mix-missing-path",
		RunIds: []string{sweepRun.RunId, "run-other-batch"}, RunPaths: []*string{&runPath, nil},
	}); got != "" {
		t.Fatalf("mixed report with missing path matched %q, want empty", got)
	}
	plainPath := plainRun.Path
	if got := s.findSweepIDForReport(core.ReportSummary{
		ReportId: "rep-mix-plain", Path: "/ws/reports/rep-mix-plain",
		RunIds: []string{sweepRun.RunId, plainRun.RunId}, RunPaths: []*string{&runPath, &plainPath},
	}); got != "" {
		t.Fatalf("sweep+standalone report matched %q, want empty", got)
	}
	// Ambiguous RunID sets ambiguous=true so the detail drawer displays unknown attribution instead of standalone.
	if sid, ambiguous := s.sweepAttributionForRun(movedAmbiguousRun); sid != "" || !ambiguous {
		t.Fatalf("movedAmbiguousRun attribution = (%q, %v), want ('', true)", sid, ambiguous)
	}
	// When sweepsPartial is true (another batch was corrupt), RunID fallback must NOT misattribute to another batch.
	s.sweeps = []core.SweepRecord{rec}
	s.sweepsPartial = true
	if got := s.findSweepIDForRun(olderPathRun); got != "" {
		t.Fatalf("partial index misattributed olderPathRun via RunID fallback to %q", got)
	}
	if got := s.findSweepIDForRun(sweepRun); got != rec.ID {
		t.Fatalf("exact path match should still work under sweepsPartial: got %q", got)
	}
	s.sweeps = []core.SweepRecord{rec, older}
	s.sweepsPartial = false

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
	if len(filtered) != 3 {
		t.Fatalf("query 'sweep' returned %d runs, want 3", len(filtered))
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

	// Render History table, History drawer, Recent task/report/history rows, and sweepsError fallback cleanly.
	s.benchmarksTab = benchmarksTabHistory
	tt := ui.NewTester(func(c *ui.Context) {
		s.historyView(c)
		s.historyOverlays(c)
		s.renderBenchmarkTaskRow(c, core.RunTask{TaskId: "task-sweep-0", State: "done", RunPath: &runPath, RunId: &runID})
		s.renderRecentReportRow(c, core.ReportSummary{ReportId: "rep-0", Path: rec.Items[0].ReportPath, RunPaths: []*string{&runPath}})
		s.renderRecentHistoryRunRow(c, sweepRun)
		s.renderRecentHistoryRunRow(c, plainRun)
	}, 1280, 1200)
	tt.Frame()
	s.historyDetailPath = sweepRun.Path
	tt.Frame()
	s.sweeps = nil
	s.sweepsError = core.Err("io_error")
	tt.Frame()
}

func TestSweepHistoryBadgeEnterActivatesSweepNotDrawer(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.Items[0].RunID = "run-sweep-kb"
	rec.Items[0].RunPath = "/ws/results/run-sweep-kb"
	s.sweeps = []core.SweepRecord{rec}
	modelName, bundle, engine := "tiny.gguf", core.SweepBundle, "llama.cpp"
	s.history = core.RunHistoryResponse{StandaloneRuns: []core.RunSummary{{
		RunId: "run-sweep-kb", Path: "/ws/results/run-sweep-kb",
		ModelName: &modelName, Engine: &engine, Bundle: &bundle, Status: "complete",
	}}}
	s.benchmarksTab = benchmarksTabHistory

	tt := ui.NewTester(func(c *ui.Context) { s.historyView(c) }, 1280, 900)
	tt.Frame()
	focusedBadge := false
	for range 30 {
		tt.Key(0, ui.KeyTab)
		if info, ok := tt.AccessByRole(ui.RoleButton, l10n.TR("sweep.history.badge")); ok && info.Focused {
			focusedBadge = true
			break
		}
	}
	if !focusedBadge {
		t.Fatal("could not focus Sweep badge button via Tab")
	}
	tt.Key(0, ui.KeyEnter)
	if s.openedSweepID() != rec.ID {
		t.Fatalf("Enter on focused Sweep badge did not open sweep %q, got %q (drawer=%q)", rec.ID, s.openedSweepID(), s.historyDetailPath)
	}
	if s.historyDetailPath != "" {
		t.Fatalf("Enter on focused Sweep badge unexpectedly opened history drawer %q", s.historyDetailPath)
	}

	// Switching to a remote node while a local sweep was opened must not block clicking remote task rows.
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID}},
		{Record: core.NodeRecord{NodeID: "remote-1"}},
	}
	s.nodes.activeID = "remote-1"
	remoteTask := core.RunTask{TaskId: "remote-task-1", State: "done", Kind: "run"}
	ttRemote := ui.NewTester(func(c *ui.Context) { s.renderBenchmarkTaskRow(c, remoteTask) }, 1000, 300)
	ttRemote.Frame()
	ttRemote.ClickAt(120, 40)
	if s.detailID != "remote-task-1" {
		t.Fatalf("remote task click blocked by local openedSweepID: detailID=%q", s.detailID)
	}
}
