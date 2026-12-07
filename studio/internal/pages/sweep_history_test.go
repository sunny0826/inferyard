package pages

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestSweepHistoryLookupSearchAndNavigation(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.Items[0].TaskID, rec.Items[0].RunID, rec.Items[0].RunPath = "task-sweep-0", "run-sweep-0", "/ws/results/run-sweep-0"
	rec.Items[0].PriorRunIDs, rec.Items[0].PriorRunPaths = []string{"run-prior-0"}, []string{"/ws/results/run-prior-0"}
	older := rec
	older.ID, older.Items = "older000011112222", []core.SweepItem{rec.Items[0]}
	older.Items[0].TaskID, older.Items[0].RunPath, older.Items[0].ReportPath = "task-older-0", "/ws/results/older-run-0", "/ws/reports/rep-older"
	older.Items[0].PriorRunIDs, older.Items[0].PriorRunPaths = nil, nil
	s.sweeps = []core.SweepRecord{rec, older}

	mkRun := func(id, path, status string, sealed bool) core.RunSummary {
		return core.RunSummary{
			RunId: id, Path: path, ModelName: ptr("tiny.gguf"), Engine: ptr("llama.cpp"),
			Bundle: ptr(core.SweepBundle), Status: status, Sealed: sealed,
		}
	}
	sweepRun := mkRun("run-sweep-0", "/ws/results/run-sweep-0", "complete", true)
	priorAttemptRun := mkRun("run-prior-0", "/ws/results/run-prior-0", "partial", false)
	olderPathRun := mkRun("run-sweep-0", "/ws/results/older-run-0", "complete", false)
	movedAmbiguousRun := mkRun("run-sweep-0", "/ws/results/moved-elsewhere", "complete", false)
	plainRun := mkRun("run-normal-1", "/ws/results/run-normal-1", "complete", false)
	s.history = core.RunHistoryResponse{StandaloneRuns: []core.RunSummary{sweepRun, priorAttemptRun, olderPathRun, plainRun}}

	for _, tc := range []struct {
		name string
		run  core.RunSummary
		want string
	}{
		{"sweepRun", sweepRun, rec.ID},
		{"priorAttemptRun", priorAttemptRun, rec.ID},
		{"olderPathRun", olderPathRun, older.ID},
		{"movedAmbiguousRun", movedAmbiguousRun, ""},
		{"plainRun", plainRun, ""},
	} {
		if got := s.findSweepIDForRun(tc.run); got != tc.want {
			t.Fatalf("%s matched %q, want %q", tc.name, got, tc.want)
		}
	}

	runPath, runID, olderPath, plainPath := sweepRun.Path, sweepRun.RunId, olderPathRun.Path, plainRun.Path
	if got := s.findSweepIDForTask(core.RunTask{TaskId: "task-sweep-0", RunPath: &runPath, RunId: &runID}); got != rec.ID {
		t.Fatalf("task matched %q, want %q", got, rec.ID)
	}
	for _, tc := range []struct {
		name string
		rep  core.ReportSummary
		want string
	}{
		{"single-sweep", core.ReportSummary{ReportId: "rep-0", Path: rec.Items[0].ReportPath, RunPaths: []*string{&runPath}}, rec.ID},
		{"mixed-batch", core.ReportSummary{ReportId: "rep-mix", Path: "/ws/reports/rep-mix", RunPaths: []*string{&runPath, &olderPath}}, ""},
		{"mixed-missing-path", core.ReportSummary{ReportId: "rep-mix-missing-path", Path: "/ws/reports/rep-mix-missing-path", RunIds: []string{runID, "run-other-batch"}, RunPaths: []*string{&runPath, nil}}, ""},
		{"sweep+plain", core.ReportSummary{ReportId: "rep-mix-plain", Path: "/ws/reports/rep-mix-plain", RunIds: []string{runID, plainRun.RunId}, RunPaths: []*string{&runPath, &plainPath}}, ""},
	} {
		if got := s.findSweepIDForReport(tc.rep); got != tc.want {
			t.Fatalf("%s report matched %q, want %q", tc.name, got, tc.want)
		}
	}
	if sid, ambiguous := s.sweepAttributionForRun(movedAmbiguousRun); sid != "" || !ambiguous {
		t.Fatalf("movedAmbiguousRun attribution = (%q, %v), want ('', true)", sid, ambiguous)
	}

	s.sweeps, s.sweepsPartial = []core.SweepRecord{rec}, true
	if got := s.findSweepIDForRun(olderPathRun); got != "" {
		t.Fatalf("partial index misattributed olderPathRun via RunID fallback to %q", got)
	}
	if got := s.findSweepIDForRun(sweepRun); got != rec.ID {
		t.Fatalf("exact path match should still work under sweepsPartial: got %q", got)
	}
	s.sweeps, s.sweepsPartial = []core.SweepRecord{rec, older}, false

	s.nodes.snapshots = twoNodeSnapshots("", "remote-1", "", true)
	s.nodes.activeID = "remote-1"
	if got := s.findSweepIDForRun(sweepRun); got != "" {
		t.Fatalf("remote view matched local sweep %q", got)
	}
	s.nodes.activeID = core.LocalNodeID

	s.historyQuery = "sweep"
	if filtered := s.filterHistoryRuns(s.historyRuns()); len(filtered) != 3 {
		t.Fatalf("query 'sweep' returned %d runs, want 3", len(filtered))
	}
	s.historyQuery = sweepShortID(older.ID)
	if filtered := s.filterHistoryRuns(s.historyRuns()); len(filtered) != 1 || filtered[0].Path != olderPathRun.Path {
		t.Fatalf("query short ID returned %+v", filtered)
	}
	s.historyQuery = ""

	s.benchmarksTab, s.historyDetailPath = benchmarksTabHistory, sweepRun.Path
	s.openSweepFromHistory(rec.ID, true)
	if s.historyDetailPath != "" || s.openedSweepID() != rec.ID || s.selected != "benchmarks" {
		t.Fatalf("openSweepFromHistory state wrong: detail=%q sweep=%q page=%q", s.historyDetailPath, s.openedSweepID(), s.selected)
	}
	s.openSweepReport(rec.ID, rec.Items[0].ReportPath)
	s.openSweep(rec.ID)
	s.closeSweep()
	if s.openedSweepID() != "" || s.benchmarksTab != benchmarksTabHistory || s.historyDetailPath != "" {
		t.Fatalf("closeSweep did not restore History tab: sweep=%q tab=%d detail=%q", s.openedSweepID(), s.benchmarksTab, s.historyDetailPath)
	}

	s.benchmarksTab = benchmarksTabHistory
	tt := testUI(func(c *ui.Context) {
		lookup := s.buildSweepRunLookup()
		s.historyView(c)
		s.historyOverlays(c)
		s.renderBenchmarkTaskRowWithLookup(c, core.RunTask{TaskId: "task-sweep-0", State: "done", RunPath: &runPath, RunId: &runID}, lookup)
		s.renderRecentReportRowWithLookup(c, core.ReportSummary{ReportId: "rep-0", Path: rec.Items[0].ReportPath, RunPaths: []*string{&runPath}}, lookup)
		s.renderRecentHistoryRunRowWithLookup(c, sweepRun, lookup)
		s.renderRecentHistoryRunRowWithLookup(c, plainRun, lookup)
	}, 1280, 1200)
	tt.Frame()
	s.historyDetailPath = sweepRun.Path
	tt.Frame()
	s.sweeps, s.sweepsError = nil, core.Err("io_error")
	tt.Frame()
}

func TestSweepHistoryBadgeEnterActivatesSweepNotDrawer(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.Items[0].RunID, rec.Items[0].RunPath = "run-sweep-kb", "/ws/results/run-sweep-kb"
	s.sweeps = []core.SweepRecord{rec}
	s.history = core.RunHistoryResponse{StandaloneRuns: []core.RunSummary{{
		RunId: "run-sweep-kb", Path: "/ws/results/run-sweep-kb",
		ModelName: ptr("tiny.gguf"), Engine: ptr("llama.cpp"), Bundle: ptr(core.SweepBundle), Status: "complete",
	}}}
	s.benchmarksTab = benchmarksTabHistory

	tt := testUI(func(c *ui.Context) { s.historyView(c) }, 1280, 900)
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
	if s.openedSweepID() != rec.ID || s.historyDetailPath != "" {
		t.Fatalf("Enter on Sweep badge: sweep=%q drawer=%q, want %q and empty", s.openedSweepID(), s.historyDetailPath, rec.ID)
	}

	s.nodes.snapshots = twoNodeSnapshots("", "remote-1", "", true)
	s.nodes.activeID = "remote-1"
	ttRemote := testUI(func(c *ui.Context) {
		s.renderBenchmarkTaskRowWithLookup(c, core.RunTask{TaskId: "remote-task-1", State: "done", Kind: "run"}, s.buildSweepRunLookup())
	}, 1000, 300)
	ttRemote.Frame()
	ttRemote.ClickAt(120, 40)
	if s.detailID != "remote-task-1" {
		t.Fatalf("remote task click blocked by local openedSweepID: detailID=%q", s.detailID)
	}
}

func TestSweepResultCancelDuringBusyErrorEvictionAndReportRetry(t *testing.T) {
	svc, dir := newTestService(t, core.UserSettings{}, nil)
	s := sweepLauncherState()
	s.service = svc
	rec := sweepResultFixture()
	s.sweeps = []core.SweepRecord{rec}

	s.busy = true
	s.sweepResultUI().cancellingID = ""
	s.cancelSweep(rec.ID)
	for deadline := time.Now().Add(2 * time.Second); s.sweepResultUI().cancellingID != "" && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if s.sweepResultUI().cancellingID != "" {
		t.Fatal("cancelSweep did not run/finish while s.busy was true")
	}

	s.openSweep(rec.ID)
	if s.sweepResult.loadError == nil || len(s.sweeps) != 0 {
		t.Fatalf("expected loadError and evicted stale sweep: err=%v len=%d", s.sweepResult.loadError, len(s.sweeps))
	}
	testUI(func(c *ui.Context) { s.sweepResultView(c) }, 1280, 900).Frame()

	writeTestFile(t, filepath.Join(dir, "service-presets.json"), []byte("{bad"))
	if saved, confirm, errMsg := s.saveSweepItemAsPreset(rec, rec.Items[0], "best-abcdef12", false); saved || confirm || errMsg == "" {
		t.Fatalf("corrupt preset file should fail cleanly: saved=%v confirm=%v err=%q", saved, confirm, errMsg)
	}

	s.sweeps = []core.SweepRecord{rec}
	s.openSweepReport(rec.ID, rec.Items[0].ReportPath)
	if s.reportReturnSweepID != rec.ID {
		t.Fatalf("reportReturnSweepID = %q, want %q", s.reportReturnSweepID, rec.ID)
	}
	s.retryOpenedReport()
	if s.reportReturnSweepID != rec.ID {
		t.Fatalf("report retry dropped reportReturnSweepID: %q", s.reportReturnSweepID)
	}

	contCtx, contCancel := context.WithCancel(context.Background())
	s.sweepResultUI().continuingID, s.sweepResultUI().continueCancel = rec.ID, contCancel
	s.failure = nil
	s.cancelSweep(rec.ID)
	if contCtx.Err() == nil || s.failure != nil {
		t.Fatalf("cancelSweep during continue: ctxErr=%v failure=%v", contCtx.Err(), s.failure)
	}

	s.ctx = context.Background()
	diskRec := rec
	diskRec.Items = []core.SweepItem{rec.Items[0]}
	rawRec, _ := json.Marshal(diskRec)
	writeTestFile(t, filepath.Join(dir, "sweeps", diskRec.ID, "sweep.json"), rawRec)
	s.openSweep(diskRec.ID)
	s.applyRefreshBatch(refreshBatch{epoch: s.settingsSequence(), cliGen: s.appliedCLIGen, sweeps: []core.SweepRecord{}})
	if s.sweepResultUI().loadError != nil {
		t.Fatalf("unexpected loadError after stale list refresh: %v", s.sweepResultUI().loadError)
	}
	if _, ok := s.findSweepRecord(diskRec.ID); !ok {
		t.Fatal("reloaded sweep discarded after stale list refresh")
	}

	ps := sweepLauncherState()
	ps.serviceParams.model, ps.serviceParams.engine, ps.serviceParams.portText, ps.serviceParams.extraArgsText = "tiny.gguf", "llama.cpp", "8080", `--alias "<model>"`
	modelAsset, hasModel := ps.findModelAsset("tiny.gguf")
	if previewCmd := ps.buildServiceParamsCommandPreview(modelAsset, hasModel, core.StandaloneStartRequest{Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 4096, Port: 8080}); !strings.Contains(previewCmd, `--alias '<model>'`) {
		t.Fatalf("literal <model> arg left unquoted in POSIX preview: %q", previewCmd)
	}

	repDir := filepath.Join(dir, "reports", "rep-recover")
	rawRep, err := os.ReadFile("../inferyard/testdata/studio-report.json")
	if err != nil {
		t.Fatal(err)
	}
	var repDoc map[string]any
	if err := json.Unmarshal(rawRep, &repDoc); err != nil {
		t.Fatal(err)
	}
	repRun := repDoc["runs"].([]any)[0].(map[string]any)
	repRun["source"].(map[string]any)["run_id"] = "run-recover"
	repQ := repRun["dashboard"].(map[string]any)["quality"].(map[string]any)
	repQ["complete"], repQ["reason"] = true, nil
	repBytes, _ := json.Marshal(repDoc)
	writeTestFile(t, filepath.Join(repDir, "studio.json"), repBytes)

	legacyRec := diskRec
	legacyRec.ID = "legacyrecover1"
	legacyRec.Items[0].RunID, legacyRec.Items[0].ReportPath = "run-recover", repDir
	legacyRec.Items[0].Metrics = &core.ReportCompareMetrics{Passed: ptr(int64(9)), Valid: ptr(int64(10))}
	legacyBytes, _ := json.Marshal(legacyRec)
	writeTestFile(t, filepath.Join(dir, "sweeps", legacyRec.ID, "sweep.json"), legacyBytes)
	s.openSweep(legacyRec.ID)
	s.sweeps, s.sweepResultUI().loadError = nil, core.Err("io_error")
	s.applyRefreshBatch(refreshBatch{epoch: s.settingsSequence(), cliGen: s.appliedCLIGen, sweeps: []core.SweepRecord{legacyRec}})
	if recovered, ok := s.findSweepRecord(legacyRec.ID); !ok || recovered.Items[0].Metrics == nil || recovered.Items[0].Metrics.QualityComplete == nil || !*recovered.Items[0].Metrics.QualityComplete {
		t.Fatalf("legacy sweep did not re-backfill QualityComplete: ok=%v metrics=%+v", ok, recovered.Items[0].Metrics)
	}
}
