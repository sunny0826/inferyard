package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	stdruntime "runtime"
	"strings"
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

func TestResolveResumeSourceCanonicalizesAliasParentPath(t *testing.T) {
	base := t.TempDir()
	realUser := filepath.Join(base, "real", "runneradmin")
	batchRoot := filepath.Join(realUser, "batch-alias")
	runDir := filepath.Join(batchRoot, "runs", "run-01")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canonRoot, err := canonicalResumePath(batchRoot, filepath.EvalSymlinks)
	if err != nil {
		t.Fatal(err)
	}
	canonRun, err := canonicalResumePath(runDir, filepath.EvalSymlinks)
	if err != nil {
		t.Fatal(err)
	}

	// Place symlink/junction in a separate directory so its name can never collide
	// with NTFS 8.3 short names (e.g. RUNNER~1) generated for sibling directories.
	linksDir := filepath.Join(base, "links")
	if err := os.MkdirAll(linksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	aliasUser := filepath.Join(linksDir, "profile-alias")
	if err := os.Symlink(realUser, aliasUser); err != nil {
		if stdruntime.GOOS == "windows" {
			if jErr := exec.Command("cmd", "/c", "mklink", "/J", aliasUser, realUser).Run(); jErr != nil {
				t.Fatalf("create alias symlink/junction: symlink=%v junction=%v", err, jErr)
			}
		} else {
			t.Fatalf("os.Symlink failed: %v", err)
		}
	}
	aliasFromRun := filepath.Join(aliasUser, "batch-alias", "runs", "run-01")
	wantRun := &analysis.BatchRun{
		Path: canonRun,
		Trial: &analysis.TrialData{
			Run: map[string]any{"run_id": "run-01", "trial_id": "t1"},
		},
	}
	hist := PlanHistory{Root: canonRoot, Runs: []*analysis.BatchRun{wantRun}}

	got, err := resolveResumeSource(hist, aliasFromRun)
	if err != nil || got != wantRun {
		t.Fatalf("resolveResumeSource failed for alias path %q (canon=%q): got=%+v err=%v", aliasFromRun, canonRun, got, err)
	}

	// Non-symlink short-name alias (mirroring Win32 8.3 short names where os.Lstat reports
	// ModeSymlink == 0 so evidence.ResolvePath leaves the short segment unexpanded, while
	// EvalSymlinks / GetFinalPathNameByHandle expands it to the canonical long path).
	shortUser := filepath.Join(base, "short-8dot3", "RUNNER_SHORT")
	shortRun := filepath.Join(shortUser, "batch-alias", "runs", "run-01")
	if err := os.MkdirAll(shortRun, 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedShort, err := canonicalResumePath(shortRun, nil)
	if err != nil {
		t.Fatal(err)
	}
	resolvedRealUser, err := canonicalResumePath(realUser, filepath.EvalSymlinks)
	if err != nil {
		t.Fatal(err)
	}
	resolvedShortUser := filepath.Dir(filepath.Dir(filepath.Dir(resolvedShort)))
	if _, err := resolveResumeSourceWithEval(hist, shortRun, nil); err == nil {
		t.Fatalf("expected resolveResumeSource without EvalSymlinks to reject unexpanded short path %q", shortRun)
	}
	win83Eval := func(p string) (string, error) {
		if p == resolvedShortUser || strings.HasPrefix(p, resolvedShortUser+string(os.PathSeparator)) {
			return resolvedRealUser + p[len(resolvedShortUser):], nil
		}
		return filepath.EvalSymlinks(p)
	}
	gotShort, err := resolveResumeSourceWithEval(hist, shortRun, win83Eval)
	if err != nil || gotShort != wantRun {
		t.Fatalf("resolveResumeSourceWithEval failed for non-symlink short path %q: got=%+v err=%v", shortRun, gotShort, err)
	}

	outsideRun := filepath.Join(base, "other-batch", "runs", "run-01")
	if err := os.MkdirAll(outsideRun, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveResumeSource(hist, outsideRun); err == nil {
		t.Fatal("expected resume_source_not_in_batch for outside run")
	}
}
