package runtime

import (
	"context"
	"path/filepath"
	"testing"

	"inferyard/internal/analysis"
)

func TestNextTrialSelectionHandoffStopsAndResume(t *testing.T) {
	planDir := writeTestFrozenPlan(t, 1, true, false)
	outRoot := filepath.Join(t.TempDir(), "batch-sel")
	state, err := OpenOrCreateBatchState(planDir, outRoot, "")
	if err != nil {
		t.Fatal(err)
	}
	trials := asMapSlice(state.Plan["trials"])

	// 1. Fresh batch selects first workload trial.
	hist, err := LoadPlanHistory(state)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := NextTrialSelection(state.Plan, hist, HandoffOptions{Workloads: state.Workloads})
	if err != nil || dec.State != "ready" || dec.ExitCode != 0 || dec.WorkloadID != "wl-a" {
		t.Fatalf("fresh selection = %+v, err=%v", dec, err)
	}

	// 2. Complete wl-a -> switching to wl-b without handoff flags yields awaiting_handoff (exit 3).
	sealBatchRunFixture(t, state, trials[0], "run-wla-1", 40.0, true)
	hist, err = LoadPlanHistory(state)
	if err != nil {
		t.Fatal(err)
	}
	dec, err = NextTrialSelection(state.Plan, hist, HandoffOptions{Workloads: state.Workloads})
	if err != nil || dec.State != "awaiting_handoff" || dec.ExitCode != 3 {
		t.Fatalf("expected awaiting_handoff exit 3, got %+v err=%v", dec, err)
	}
	pid := 4321
	dec, err = NextTrialSelection(state.Plan, hist, HandoffOptions{
		WorkloadID: "wl-b", EndpointURL: "http://127.0.0.1:8080", ServerPID: &pid,
		HandoffNote: "switched service", Workloads: state.Workloads,
	})
	if err != nil || dec.State != "ready" || dec.ExitCode != 0 || dec.WorkloadID != "wl-b" {
		t.Fatalf("handoff with flags failed: %+v err=%v", dec, err)
	}

	// 3. Interrupted run triggers resume_required, and resume mode selects remaining cases.
	interruptedDir := sealBatchRunFixture(t, state, trials[1], "run-wlb-part", 10.0, false)
	hist, err = LoadPlanHistory(state)
	if err != nil {
		t.Fatal(err)
	}
	dec, err = NextTrialSelection(state.Plan, hist, HandoffOptions{Workloads: state.Workloads})
	if err != nil || dec.State != "resume_required" || dec.ExitCode != 3 {
		t.Fatalf("expected resume_required exit 3, got %+v err=%v", dec, err)
	}
	dec, err = NextTrialSelection(state.Plan, hist, HandoffOptions{
		Resume: true, FromRun: interruptedDir, Workloads: state.Workloads,
	})
	if err != nil || dec.State != "ready" || len(dec.ResumeCaseIDs) == 0 {
		t.Fatalf("expected ready resume selection, got %+v err=%v", dec, err)
	}

	// 4. Synthetic stop gates: comparison_stop, capacity_scan_stopped, duration_requires_new_window.
	compDec, err := NextTrialSelection(state.Plan, PlanHistory{ComparisonStop: map[string]any{"reason": "comparison_history_failed"}}, HandoffOptions{})
	if err != nil || compDec.State != "comparison_history_stopped" || compDec.ExitCode != 3 {
		t.Fatalf("expected comparison_history_stopped, got %+v err=%v", compDec, err)
	}
	capPlan, _ := deepCopyAny(state.Plan).(map[string]any)
	asMap(capPlan["experiment"])["capacity_stop"] = "first_failed_request"
	capDec, err := NextTrialSelection(capPlan, hist, HandoffOptions{})
	if err != nil || capDec.State != "capacity_scan_stopped" || capDec.ExitCode != 3 {
		t.Fatalf("expected capacity_scan_stopped, got %+v err=%v", capDec, err)
	}
	durHist := PlanHistory{
		Runs: []*analysis.BatchRun{{
			Path: interruptedDir,
			Trial: &analysis.TrialData{
				Run:     map[string]any{"trial_id": trials[0]["trial_id"], "run_id": "run-dur-1"},
				Summary: map[string]any{"stop_reason": "duration_window_interrupted", "duration": map[string]any{"window_completed": false}},
			},
		}},
	}
	durDec, err := NextTrialSelection(state.Plan, durHist, HandoffOptions{})
	if err != nil || durDec.State != "duration_requires_new_window" || durDec.ExitCode != 3 {
		t.Fatalf("expected duration_requires_new_window, got %+v err=%v", durDec, err)
	}
}

func TestNextTrialSelectionFreshProcessAndBindService(t *testing.T) {
	planDir := writeTestFrozenPlan(t, 2, false, true)
	outRoot := filepath.Join(t.TempDir(), "batch-fresh")
	state, err := OpenOrCreateBatchState(planDir, outRoot, "")
	if err != nil {
		t.Fatal(err)
	}
	trials := asMapSlice(state.Plan["trials"])
	sealBatchRunFixture(t, state, trials[0], "run-fresh-1", 20.0, true)
	hist, err := LoadPlanHistory(state)
	if err != nil {
		t.Fatal(err)
	}
	// Same workload with require_fresh_process=true still requires handoff flags.
	dec, err := NextTrialSelection(state.Plan, hist, HandoffOptions{Workloads: state.Workloads})
	if err != nil || dec.State != "awaiting_handoff" || dec.ExitCode != 3 || !dec.FreshProcess {
		t.Fatalf("expected awaiting_handoff for require_fresh_process, got %+v err=%v", dec, err)
	}
	pid := 9999
	dec, err = NextTrialSelection(state.Plan, hist, HandoffOptions{
		WorkloadID: "wl-a", EndpointURL: "http://127.0.0.1:8081", ServerPID: &pid,
		HandoffNote: "restarted process", Workloads: state.Workloads,
	})
	if err != nil || dec.State != "ready" || len(dec.SelectedTrials) != 1 {
		t.Fatalf("expected 1 trial when fresh_process=true, got %+v err=%v", dec, err)
	}

	// BindService updates endpoint, PID, start_ticks, and startup_args.
	bound, binding, err := BindService(context.Background(), state.Workloads["wl-a"], ServiceBindOptions{
		EndpointURL:       "http://127.0.0.1:9099",
		ServerPID:         &pid,
		ProcessStartTicks: func(int) (int64, error) { return 77777, nil },
	})
	if err != nil {
		t.Fatalf("BindService: %v", err)
	}
	if binding["source"] != "operator_binding" || asMap(bound.Config["endpoint"])["process_start_ticks"] != int64(77777) {
		t.Fatalf("unexpected BindService output: %#v", binding)
	}
	if _, _, err := BindService(context.Background(), state.Workloads["wl-a"], ServiceBindOptions{
		EndpointURL: "http://127.0.0.1:9099",
	}); err == nil {
		t.Fatal("expected service_binding_requires_endpoint_and_pid")
	}
}
