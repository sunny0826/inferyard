package runtime

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/reporting"
)

func TestOverheadCancellationMidRun(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	planDir := writeTestBatchPlanFromEnv(t, env, 1, false)
	trialID := firstTrialIDFromPlan(t, planDir)
	lockPath := filepath.Join(env.lockDir, hostlock.LockFileName)
	statePath := filepath.Join(env.lockDir, hostlock.StateFileName)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var once sync.Once
	env.server.onChat = func(w http.ResponseWriter, r *http.Request, _ map[string]any) bool {
		if env.server.chatCount >= 3 {
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"half\"},\"finish_reason\":null}]}\n\n"))
			if fl != nil {
				fl.Flush()
			}
			once.Do(cancel)
			<-r.Context().Done()
			return true
		}
		return false
	}

	outRoot := filepath.Join(t.TempDir(), "overhead-cancel")
	res := ExecuteOverhead(ctx, OverheadOptions{
		PlanPath:          planDir,
		TrialID:           trialID,
		ToleranceRatio:    0.5,
		MaxWallSeconds:    60.0,
		OutputRoot:        outRoot,
		LockPath:          lockPath,
		StatePath:         statePath,
		PreflightFn:       env.mockPreflight(),
		ResourceCollector: overheadTestCollector,
		ProcRoot:          env.fakeLinuxProcRoot(t),
		EnvironmentFn:     mockEnvSnapshot,
		DisableGPU:        true,
		DisableSensors:    true,
	})
	if res.ExitCode != 130 || res.Status != "interrupted" || res.Completeness != "incomplete" {
		t.Fatalf("expected exit 130 interrupted incomplete, got %+v", res)
	}
	if len(res.Limitations) != 1 || res.Limitations[0] != "cancelled" {
		t.Fatalf("expected limitations=[cancelled], got %v", res.Limitations)
	}
	if res.EvidenceDir == nil {
		t.Fatalf("expected EvidenceDir on mid-run cancel")
	}
	resultDoc, err := evidence.ReadJSONObject(filepath.Join(*res.EvidenceDir, "result.json"))
	if err != nil {
		t.Fatalf("read result.json: %v", err)
	}
	if ec, ok := strictInt64(resultDoc["execution_exit_code"]); !ok || ec != 130 {
		t.Fatalf("result.json execution_exit_code = %v, want 130", resultDoc["execution_exit_code"])
	}
	replayed, err := reporting.ReadOverhead(context.Background(), *res.EvidenceDir, reporting.ReadOverheadOptions{})
	if err != nil {
		t.Fatalf("ReadOverhead on cancelled run: %v", err)
	}
	if asString(replayed["status"]) != "incomplete" {
		t.Fatalf("replayed status = %v, want incomplete", replayed["status"])
	}
}

func TestOverheadPreCancelledAndWindowsRejection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	outRoot := filepath.Join(t.TempDir(), "never-created")
	res := ExecuteOverhead(ctx, OverheadOptions{
		PlanPath:       "/nonexistent/plan.json",
		TrialID:        "t1",
		ToleranceRatio: 0.1,
		MaxWallSeconds: 10.0,
		OutputRoot:     outRoot,
	})
	if res.ExitCode != 130 || res.Status != "interrupted" || len(res.Limitations) != 1 || res.Limitations[0] != "cancelled" {
		t.Fatalf("pre-cancelled overhead unexpected: %+v", res)
	}
	if _, err := os.Stat(outRoot); !os.IsNotExist(err) {
		t.Fatalf("output dir should not be created on pre-cancelled ctx")
	}

	winRes := ExecuteOverhead(context.Background(), OverheadOptions{
		PlanPath:       "/nonexistent/plan.json",
		TrialID:        "t1",
		ToleranceRatio: 0.1,
		MaxWallSeconds: 10.0,
		OutputRoot:     outRoot,
		PlatformOS:     "windows",
	})
	if winRes.ExitCode != 2 || winRes.Status != "blocked" || len(winRes.Limitations) != 1 || winRes.Limitations[0] != "windows_phase2_live_not_supported" {
		t.Fatalf("windows rejection unexpected: %+v", winRes)
	}
}

func TestOverheadOutputDirAndValidationErrors(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	planDir := writeTestBatchPlanFromEnv(t, env, 1, false)
	trialID := firstTrialIDFromPlan(t, planDir)

	// Existing empty output directory must be rejected.
	existingDir := filepath.Join(t.TempDir(), "already-exists")
	if err := os.Mkdir(existingDir, 0o700); err != nil {
		t.Fatal(err)
	}
	res := ExecuteOverhead(context.Background(), OverheadOptions{
		PlanPath:          planDir,
		TrialID:           trialID,
		ToleranceRatio:    0.1,
		MaxWallSeconds:    10.0,
		OutputRoot:        existingDir,
		PreflightFn:       env.mockPreflight(),
		ResourceCollector: overheadTestCollector,
		ProcRoot:          env.fakeLinuxProcRoot(t),
	})
	if res.ExitCode != 4 || res.Status != "error" || len(res.Limitations) != 1 || res.Limitations[0] != "io_error" {
		t.Fatalf("existing dir expected exit 4 io_error, got %+v", res)
	}

	// Symlink output path must be rejected before resolving.
	symParent := t.TempDir()
	symOut := filepath.Join(symParent, "out-link")
	if err := os.Symlink(filepath.Join(symParent, "target"), symOut); err != nil {
		t.Fatal(err)
	}
	symRes := ExecuteOverhead(context.Background(), OverheadOptions{
		PlanPath:          planDir,
		TrialID:           trialID,
		ToleranceRatio:    0.1,
		MaxWallSeconds:    10.0,
		OutputRoot:        symOut,
		PreflightFn:       env.mockPreflight(),
		ResourceCollector: overheadTestCollector,
		ProcRoot:          env.fakeLinuxProcRoot(t),
	})
	if symRes.ExitCode != 4 || len(symRes.Limitations) != 1 || symRes.Limitations[0] != "unsafe_evidence_symlink" {
		t.Fatalf("symlink output expected unsafe_evidence_symlink, got %+v", symRes)
	}

	// Conflicting observer flags.
	bothRes := ExecuteOverhead(context.Background(), OverheadOptions{
		PlanPath:          planDir,
		TrialID:           trialID,
		ToleranceRatio:    0.1,
		MaxWallSeconds:    10.0,
		OutputRoot:        filepath.Join(t.TempDir(), "both"),
		CommonObserver:    true,
		BoundaryObserver:  true,
		PreflightFn:       env.mockPreflight(),
		ResourceCollector: overheadTestCollector,
		ProcRoot:          env.fakeLinuxProcRoot(t),
	})
	if bothRes.ExitCode != 4 || len(bothRes.Limitations) != 1 || bothRes.Limitations[0] != "invalid_overhead_observer_mode" {
		t.Fatalf("conflicting observers unexpected: %+v", bothRes)
	}

	// Extra contract requires boundary observer.
	feTol := 0.1
	extraRes := ExecuteOverhead(context.Background(), OverheadOptions{
		PlanPath:                 planDir,
		TrialID:                  trialID,
		ToleranceRatio:           0.1,
		FirstEventToleranceRatio: &feTol,
		MaxWallSeconds:           10.0,
		OutputRoot:               filepath.Join(t.TempDir(), "extra"),
		PreflightFn:              env.mockPreflight(),
		ResourceCollector:        overheadTestCollector,
		ProcRoot:                 env.fakeLinuxProcRoot(t),
	})
	if extraRes.ExitCode != 4 || len(extraRes.Limitations) != 1 || extraRes.Limitations[0] != "first_event_overhead_requires_boundary_observer" {
		t.Fatalf("extra without boundary unexpected: %+v", extraRes)
	}
}

func TestOverheadRejectsDurationWorkloadAndWallBudget(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	srcDir := t.TempDir()
	cfgRaw, _ := os.ReadFile(env.configPath)
	bndRaw, _ := os.ReadFile(env.bundlePath)
	_ = os.WriteFile(filepath.Join(srcDir, "config.json"), cfgRaw, 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "bundle.json"), bndRaw, 0o644)
	exp := map[string]any{
		"schema_version": int64(3), "experiment_id": "exp-dur", "name": "Duration Test",
		"definition_versions": map[string]any{"measurement": "phase2.v1", "scoring": "phase2.v3", "comparison": "phase2.v1"},
		"execution":           map[string]any{"concurrency": int64(1), "automatic_retries": int64(0), "order": "fixed", "seed": nil, "service_transition": "operator_verified"},
		"comparison":          map[string]any{"mode": "model", "factor": nil},
		"budget":              map[string]any{"max_requests": int64(50), "max_wall_seconds": int64(5000), "min_disk_bytes": int64(1024), "min_available_memory_bytes": int64(1024)},
		"workloads": []any{map[string]any{
			"workload_id": "wl-dur", "purpose": "stability",
			"config": map[string]any{"path": "config.json", "sha256": evidence.SHA256Bytes(cfgRaw)},
			"bundle": map[string]any{"path": "bundle.json", "sha256": evidence.SHA256Bytes(bndRaw)},
			"protocol": map[string]any{
				"kind": "duration", "case_ids": []any{"math-01"},
				"duration_seconds": int64(60), "max_requests": int64(5),
				"window_seconds": int64(60), "min_completed_per_case_per_window": int64(1),
				"drain_timeout_seconds": int64(30),
			},
			"repeats": int64(1), "timeout_seconds": int64(30),
			"overhead_budget_seconds": int64(60), "input_target_tokens": nil, "output_budget_tokens": int64(64),
		}},
	}
	expBytes, _ := canonicaljson.MarshalCompact(exp)
	expPath := filepath.Join(srcDir, "experiment.json")
	_ = os.WriteFile(expPath, expBytes, 0o644)
	durPlan := filepath.Join(t.TempDir(), "dur-plan")
	if _, err := config.WritePlan(expPath, durPlan, ""); err != nil {
		t.Fatalf("WritePlan duration: %v", err)
	}
	durTrial := firstTrialIDFromPlan(t, durPlan)
	durRes := ExecuteOverhead(context.Background(), OverheadOptions{
		PlanPath:          durPlan,
		TrialID:           durTrial,
		ToleranceRatio:    0.1,
		MaxWallSeconds:    10.0,
		OutputRoot:        filepath.Join(t.TempDir(), "dur-out"),
		PreflightFn:       env.mockPreflight(),
		ResourceCollector: overheadTestCollector,
		ProcRoot:          env.fakeLinuxProcRoot(t),
	})
	if durRes.ExitCode != 4 || len(durRes.Limitations) != 1 || durRes.Limitations[0] != "overhead_requires_fixed_workload" {
		t.Fatalf("duration workload expected overhead_requires_fixed_workload, got %+v", durRes)
	}

	// Wall budget exhaustion stops before 4 arms complete -> exit 3 incomplete.
	fixedPlan := writeTestBatchPlanFromEnv(t, env, 1, false)
	fixedTrial := firstTrialIDFromPlan(t, fixedPlan)
	env.server.onChat = func(w http.ResponseWriter, r *http.Request, _ map[string]any) bool {
		time.Sleep(45 * time.Millisecond)
		return false
	}
	wallRes := ExecuteOverhead(context.Background(), OverheadOptions{
		PlanPath:          fixedPlan,
		TrialID:           fixedTrial,
		ToleranceRatio:    0.5,
		MaxWallSeconds:    0.12,
		OutputRoot:        filepath.Join(t.TempDir(), "wall-out"),
		LockPath:          filepath.Join(env.lockDir, hostlock.LockFileName),
		StatePath:         filepath.Join(env.lockDir, hostlock.StateFileName),
		PreflightFn:       env.mockPreflight(),
		ResourceCollector: overheadTestCollector,
		ProcRoot:          env.fakeLinuxProcRoot(t),
		EnvironmentFn:     mockEnvSnapshot,
		DisableGPU:        true,
		DisableSensors:    true,
	})
	if wallRes.ExitCode != 3 || wallRes.Status != "not_passed" || wallRes.Completeness != "incomplete" {
		t.Fatalf("wall budget exhaustion unexpected: %+v", wallRes)
	}
}
