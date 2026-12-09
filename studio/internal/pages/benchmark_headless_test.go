package pages

import (
	"context"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestBenchmarkHeadlessCancelConfirmFailedStartAndTwoBundleQueue(t *testing.T) {
	s := readyState("benchmarks")
	s.ctx = t.Context()
	s.serveSupported = true
	s.benchFlowOpen = true
	s.model = "Qwen3-4B-Q4_K_M.gguf"
	s.engine = "llama.cpp · b12232"
	s.registry = core.Registry{
		Models:  []core.ModelAsset{{Name: s.model, Format: "gguf", Available: true, Path: "/models/qwen.gguf"}},
		Engines: []core.EngineAsset{{Name: s.engine, Family: "llama-cpp", Path: "/engines/llama-server"}},
	}
	s.checks = eligibleChecks(s.registry.Engines...)
	s.progress = &inferyard.WorkspaceProgress{
		NextAction: "prepare_candidate",
		Bundles: []inferyard.BundleProgress{
			{Bundle: inferyard.DefaultBundleCore, Phase: "candidate_missing", NextAction: "prepare_candidate"},
			{Bundle: inferyard.DefaultBundlePelican, Phase: "candidate_missing", NextAction: "prepare_candidate"},
		},
	}

	tt := renderThemed(s.view, 1240, 2200)
	tt.Frame()
	if got := s.checkedBundles(); len(got) != 1 || got[0] != inferyard.DefaultBundleCore {
		t.Fatalf("expected default checked bundles [%s], got %v", inferyard.DefaultBundleCore, got)
	}
	requireTexts(t, tt, inferyard.DefaultBundleCore, inferyard.DefaultBundlePelican)
	click(t, tt, inferyard.DefaultBundlePelican)
	tt.Frame()
	if got := s.checkedBundles(); len(got) != 2 {
		t.Fatalf("expected 2 checked bundles after toggling pelican, got %v", got)
	}

	// Simulate active 2-bundle queue (1 running + 1 waiting) and verify sidebar pill + cancel confirm.
	s.benchFlowOpen = true
	s.task.stage = "run"
	s.task.bundles = []string{inferyard.DefaultBundleCore, inferyard.DefaultBundlePelican}
	s.tasks = []core.RunTask{
		{TaskId: "task-core-1", Kind: "run", State: "running", Bundle: ptr(inferyard.DefaultBundleCore)},
		{TaskId: "task-pelican-2", Kind: "run", State: "queued", Bundle: ptr(inferyard.DefaultBundlePelican)},
	}
	s.runProgress = &core.RunProgress{Done: 18, Total: ptr(int64(120)), Phase: ptr("formal"), CurrentCaseId: ptr("case-019")}
	s.engineState = core.EngineState{State: "running", EngineName: s.engine, ModelName: s.model, Port: 48857}
	tt.Frame()
	queueWaitingLabel := l10n.TRf("sidebar.status.queue_running_waiting", "running", 1, "waiting", 1)
	if q := s.queueActivity(); q != (queueActivity{running: 1, waiting: 1}) {
		t.Fatalf("expected 1 running + 1 waiting, got %+v", q)
	}
	requireFind(t, tt, queueWaitingLabel)

	click(t, tt, l10n.TR("common.confirm.cancel_run.label"))
	tt.Frame()
	settleMotion(tt)
	requireTexts(t, tt, l10n.TR("common.confirm.cancel_run.confirm"))
	if s.pendingDestructive.kind != string(destructiveCancelRun) {
		t.Fatalf("expected cancel run confirmation open, got %+v", s.pendingDestructive)
	}
	click(t, tt, l10n.TR("common.confirm.cancel_run.confirm"))
	tt.Frame()
	if s.pendingDestructive.kind != "" {
		t.Fatalf("expected cancel confirmation dismissed after confirm, got %+v", s.pendingDestructive)
	}

	// Failed engine state surfaces start recovery action on Services page.
	s.task = benchmarkTask{}
	s.tasks, s.runProgress = nil, nil
	s.engineState = core.EngineState{State: "failed", EngineName: s.engine, ModelName: s.model}
	s.selected = "services"
	tt.Frame()
	requireTexts(t, tt, l10n.TR("common.action.start_model"))
}

func TestBenchmarkHeadlessSpeedHistoryDiagnosticsFoldAndBack(t *testing.T) {
	s := readyState("reports")
	s.ctx = t.Context()
	s.reportsTab = reportsTabSpeed
	s.nodes.snapshots = twoNodeSnapshots("Local Mac", "node-speed", "Win-4090", true)
	s.speed = &speedWorkspace{
		context: inferyard.ContextSpeed128K,
		history: []*speedTask{{
			id:      "speed-128k-gap",
			nodeID:  "node-speed",
			model:   "Qwen3-4B-Q4_K_M.gguf",
			engine:  "llama.cpp · b12232",
			context: inferyard.ContextSpeed128K,
			stage:   speedDone,
		}},
	}
	missingReason := "missing_stage_timing"
	s.nodes.readContextSpeedFn = func(_ context.Context, nodeID, taskID string) (inferyard.ContextSpeedResult, *core.ApiError) {
		if nodeID != "node-speed" || taskID != "speed-128k-gap" {
			t.Fatalf("unexpected remote speed read (%q, %q)", nodeID, taskID)
		}
		return inferyard.ContextSpeedResult{
			ReadState: "complete",
			Measurement: inferyard.SpeedMeasurement{
				Status:  "partial",
				Reasons: []string{missingReason},
			},
			Samples: []inferyard.SpeedSample{{
				TrialID: "t-1", RepeatIndex: 1, CaseID: "ctx-128k-1", ExecutionState: "completed",
				Columns: inferyard.SpeedColumns{
					Context:      inferyard.SpeedValue[int64]{Value: ptr(int64(131072))},
					PromptLength: inferyard.SpeedValue[int64]{Value: ptr(int64(130000))},
					Time:         inferyard.SpeedValue[float64]{Value: ptr(28.4)},
					Prefill:      inferyard.SpeedValue[float64]{MissingReason: &missingReason},
					Decode:       inferyard.SpeedValue[float64]{MissingReason: &missingReason},
				},
			}},
		}, nil
	}
	drain := withWindowUpdates(s, 4)

	tt := renderThemed(s.view, 1240, 2200)
	tt.Frame()
	click(t, tt, "speed-128k-gap")
	tt.Frame()
	click(t, tt, l10n.TR("speed.history.open_result"))
	drain(t, 1)
	tt.Frame()
	if s.speed.opened == nil || s.speed.opened.id != "speed-128k-gap" || s.speed.opened.result == nil {
		t.Fatalf("expected speed-128k-gap opened with result, got %+v", s.speed.opened)
	}
	click(t, tt, l10n.TR("speed.result.diagnostics_fold"))
	tt.Frame()
	wantDiag := speedReasonsLabel(l10n.LanguageZhHans, s.speed.opened.result.Measurement.Reasons)
	if wantDiag == "" || !tt.HasText(wantDiag) {
		t.Fatalf("expected missing timing diagnostic %q in %v", wantDiag, tt.Texts())
	}
	click(t, tt, l10n.TR("speed.action.back_history"))
	tt.Frame()
	if s.speed.opened != nil {
		t.Fatal("expected back_history to return to speed history table")
	}
}
