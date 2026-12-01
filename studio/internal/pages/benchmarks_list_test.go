package pages

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestBenchmarksListRemoteSweepFoldingAndWindowsTitles(t *testing.T) {
	s := sweepLauncherState()
	nodeID := "node-win-4060"
	bundle := core.SweepBundle
	winRunPath := `C:\Users\AI\.inferyard\node\jobs\aa4a86d93fe1497f963224805af820d4\results\20261201-215627-zh-core`
	winStandalonePath := `C:\Users\AI\.inferyard\node\jobs\1111222233334444\results\20261201-214000-zh-core`
	started := "2026-12-01T13:56:27Z"
	finished := "2026-12-01T13:57:10Z"
	total := int64(120)
	curCase := "case-7"

	sweepRec := core.SweepRecord{
		SchemaVersion: 1,
		ID:            "sweepwincombo01",
		NodeID:        nodeID,
		State:         core.SweepStateRunning,
		CreatedAt:     "2026-12-01T13:48:00Z",
		UpdatedAt:     "2026-12-01T13:56:27Z",
		Bundle:        core.SweepBundle,
		Mode:          core.SweepModeCombo,
		Combo: &core.SweepCombo{
			Engines: []string{"polystrata-cuda", "llama-cuda"},
			Models:  []string{"Qwen3-8B-Q4_K_M.gguf", "Qwen3-4B-Q4_K_M.gguf", "Gemma3-4B-Q4_K_M.gguf"},
		},
		Items: []core.SweepItem{
			{
				SweepPlanItem: core.SweepPlanItem{
					Index:   0,
					Family:  "llama-cpp",
					Request: core.StandaloneStartRequest{Model: "Qwen3-4B-Q4_K_M.gguf", Engine: "llama-cuda"},
					Status:  core.SweepItemDone,
				},
				TaskID:     "job-sweep-done-1",
				RunID:      "20261201-215627-zh-core",
				RunPath:    winRunPath,
				ReportPath: core.RemoteReportReference(nodeID, "report-job-sweep-done-1"),
			},
			{
				SweepPlanItem: core.SweepPlanItem{
					Index:   1,
					Family:  "llama-cpp",
					Request: core.StandaloneStartRequest{Model: "Qwen3-8B-Q4_K_M.gguf", Engine: "llama-cuda"},
					Status:  core.SweepItemRunning,
				},
				TaskID: "job-sweep-live-2",
			},
		},
	}

	s.sweeps = []core.SweepRecord{sweepRec}
	s.nodes.activeID = nodeID
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "Local"}},
		{
			Record: core.NodeRecord{NodeID: nodeID, DisplayName: "San3an-win", Platform: "windows/amd64"},
			Online: true,
			Jobs: []core.RemoteNodeJob{
				{
					Task: core.RunTask{
						TaskId:       "job-sweep-live-2",
						Kind:         "run",
						State:        "starting",
						Bundle:       &bundle,
						ModelName:    "Qwen3-8B-Q4_K_M.gguf",
						EngineName:   "llama-cuda",
						EngineFamily: "llama-cpp",
						Backend:      "cuda",
						Exclusivity:  core.ExclusivityExclusive,
						StartedAt:    &started,
					},
					Progress: &core.RunProgress{Done: 6, Total: &total, CurrentCaseId: &curCase},
				},
				{
					Task: core.RunTask{
						TaskId:       "job-sweep-done-1",
						Kind:         "run",
						State:        "done",
						Bundle:       &bundle,
						ModelName:    "Qwen3-4B-Q4_K_M.gguf",
						EngineName:   "llama-cuda",
						EngineFamily: "llama-cpp",
						Backend:      "cuda",
						Exclusivity:  core.ExclusivityExclusive,
						RunPath:      &winRunPath,
						StartedAt:    &started,
						FinishedAt:   &finished,
					},
					RemoteReportID: "report-job-sweep-done-1",
				},
				{
					Task: core.RunTask{
						TaskId:       "job-standalone-win",
						Kind:         "run",
						State:        "done",
						Bundle:       &bundle,
						ModelName:    "Gemma3-4B-Q4_K_M.gguf",
						EngineName:   "llama-cuda",
						EngineFamily: "llama-cpp",
						Backend:      "cuda",
						RunPath:      &winStandalonePath,
						StartedAt:    &started,
						FinishedAt:   &finished,
					},
					RemoteReportID: "report-job-standalone-win",
				},
			},
		},
	}
	s.nodes.reportsLoaded = true
	s.nodes.unifiedReports = []core.UnifiedReportSummary{
		{
			NodeID:         nodeID,
			RemoteReportID: "report-job-sweep-done-1",
			ReportRef:      core.RemoteReportReference(nodeID, "report-job-sweep-done-1"),
			ReportSummary:  core.ReportSummary{ReportId: "report-job-sweep-done-1"},
		},
		{
			NodeID:         nodeID,
			RemoteReportID: "report-job-standalone-win",
			ReportRef:      core.RemoteReportReference(nodeID, "report-job-standalone-win"),
			ReportSummary:  core.ReportSummary{ReportId: "report-job-standalone-win"},
		},
	}

	tt := ui.NewTester(func(c *ui.Context) { s.benchmarksListView(c) }, 1200, 900)
	tt.Frame()

	// Active sweep child trial is folded into the sweep card with model/engine, live case count, and running state.
	if !tt.HasText("Qwen3-8B-Q4_K_M.gguf") || !tt.HasText("llama-cuda") {
		t.Fatal("active sweep card missing nested trial model or engine name")
	}
	if tt.HasText(l10n.TR("common.state.starting")) {
		t.Fatal("active trial with case progress should display running, not starting")
	}
	if tt.HasText(l10n.TR("sweep.history.badge")) {
		t.Fatal("sweep child tasks should not render as separate sibling rows with Sweep badges on the tasks overview")
	}

	// Empty Queued section is omitted when nothing is queued.
	if tt.HasText(l10n.TR("benchmarks.group.queued_empty")) {
		t.Fatal("empty queued section should be hidden when no tasks are queued")
	}

	// Completed sweep child trials and raw Windows paths never leak into Recently Completed.
	if tt.HasText(`C:\Users\AI`) {
		t.Fatal("raw Windows file path leaked into benchmarks list")
	}
	if tt.HasText("Qwen3-4B-Q4_K_M.gguf") {
		t.Fatal("completed sweep child trial should not flood Recently Completed")
	}

	// Standalone remote completed task shows clean model · bundle title without duplicating its synced report.
	if !tt.HasText("Gemma3-4B-Q4_K_M.gguf · zh-core") {
		t.Fatal("standalone remote completed task missing readable model · bundle title")
	}
	if tt.HasText(l10n.TR("benchmarks.badge.report")) {
		t.Fatal("synced report already represented by standalone remote task or sweep should not be duplicated in Recently Completed")
	}

	// Clicking the nested active trial opens the live task detail; clicking the sweep header opens the sweep batch.
	trialLabel := l10n.TRf("sweep.list.current_trial", "item", "Qwen3-8B-Q4_K_M.gguf · llama-cuda")
	trialInfo, ok := tt.AccessByRole(ui.RoleButton, trialLabel)
	if !ok {
		t.Fatalf("missing accessible button for nested active trial %q", trialLabel)
	}
	tt.ClickAt(trialInfo.Bounds.X+16, trialInfo.Bounds.Y+16)
	if s.detailID != "job-sweep-live-2" {
		t.Fatalf("clicking nested trial set detailID=%q, want job-sweep-live-2", s.detailID)
	}
	s.detailID = ""
	sweepTitle := sweepRecordTitle(sweepRec)
	sweepInfo, ok := tt.AccessByRole(ui.RoleButton, sweepTitle)
	if !ok {
		t.Fatalf("missing accessible button for sweep header %q", sweepTitle)
	}
	tt.ClickAt(sweepInfo.Bounds.X+16, sweepInfo.Bounds.Y+16)
	if s.openedSweepID() != sweepRec.ID {
		t.Fatalf("clicking sweep header opened %q, want %q", s.openedSweepID(), sweepRec.ID)
	}
}

func TestBenchmarkTaskTitleNeverShowsRawWindowsPath(t *testing.T) {
	winPath := `C:\Users\AI\.inferyard\node\jobs\aa4a86d9\results\20261201-215627-zh-core`
	bundle := core.SweepBundle
	var gotWithModel, gotWithEngine, gotPathOnly string
	tt := ui.NewTester(func(c *ui.Context) {
		gotWithModel = benchmarkTaskTitle(c, core.RunTask{
			Kind: "run", ModelName: "Qwen3-8B.gguf", EngineName: "llama-cuda", Bundle: &bundle, RunPath: &winPath,
		})
		gotWithEngine = benchmarkTaskTitle(c, core.RunTask{
			Kind: "run", EngineName: "llama-cuda", Bundle: &bundle, RunPath: &winPath,
		})
		gotPathOnly = benchmarkTaskTitle(c, core.RunTask{
			Kind: "run", RunPath: &winPath,
		})
	}, 600, 200)
	tt.Frame()

	if gotWithModel != "Qwen3-8B.gguf · zh-core" {
		t.Fatalf("gotWithModel = %q, want Qwen3-8B.gguf · zh-core", gotWithModel)
	}
	if gotWithEngine != "llama-cuda · zh-core" {
		t.Fatalf("gotWithEngine = %q, want llama-cuda · zh-core", gotWithEngine)
	}
	if strings.Contains(gotPathOnly, `\`) || gotPathOnly != "20261201-215627-zh-core" {
		t.Fatalf("gotPathOnly = %q, want 20261201-215627-zh-core without backslashes", gotPathOnly)
	}
}
