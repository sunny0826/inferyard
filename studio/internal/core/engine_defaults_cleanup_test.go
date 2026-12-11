package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanupOldEnginesPreservesRetryingCheckEngine(t *testing.T) {
	_, ws := isolatedHomeAndBase(t)
	wsEngines := filepath.Join(ws, "engines")
	mkManagedVenv := func(dirName, ver string) string {
		dir := filepath.Join(wsEngines, dirName)
		venvDir := filepath.Join(dir, "venv")
		createManagedPython(t, venvDir)
		py := managedEnginePython(venvDir)
		inst := writeTestInstallation(t, dir, "mlx-lm", map[string]any{
			"version": ver, "executable": py, "runtime_roots": []string{venvDir}, "environment": map[string]string{},
		})
		writeManagedReceiptFixture(t, dir, "mlx-lm", ver, managedEngineVenvInstallMode, "")
		return inst
	}
	oldInst := mkManagedVenv("mlx-lm-0.31.1", "0.31.1")
	newInst := mkManagedVenv("mlx-lm-0.32.2", "0.32.2")

	svc := testService(t)
	configureTestService(svc, ws)

	// Simulate 0.31.1 verified while 0.32.2 previously failed/timed out (cached unknown).
	svc.checkMu.Lock()
	svc.checks[cleanOrCanonical(oldInst)] = engineCheckEntry{
		verified: true,
		result:   EngineEligibility{State: EngineCheckEligible, Family: "mlx-lm", Version: "0.31.1"},
	}
	svc.checks[cleanOrCanonical(newInst)] = engineCheckEntry{
		verified: false,
		result:   EngineEligibility{State: EngineCheckUnknown, Reason: "engine_check_error"},
	}
	svc.checkMu.Unlock()

	stalePlan, apiErr := svc.InspectOldEngineCleanup("mlx-lm")
	if apiErr != nil || len(stalePlan.Items) != 1 || !sameFileOrPath(stalePlan.Items[0].Path, newInst) {
		t.Fatalf("expected stale plan before retry to list 0.32.2, got plan=%+v err=%+v", stalePlan, apiErr)
	}

	// Now retry starts: VerifyEngines marks 0.32.2 inflight while keeping the stale failed cache.
	svc.checkMu.Lock()
	svc.checkInflight[cleanOrCanonical(newInst)] = true
	svc.checkMu.Unlock()

	livePlan, apiErr := svc.InspectOldEngineCleanup("mlx-lm")
	if apiErr != nil || len(livePlan.Items) != 0 {
		t.Fatalf("expected retrying 0.32.2 excluded from cleanup preview, got plan=%+v err=%+v", livePlan, apiErr)
	}
	deleted, apiErr := svc.CleanupOldEngines(stalePlan.Items)
	if deleted != 0 || apiErr == nil {
		t.Fatalf("expected stale cleanup refused while 0.32.2 is retrying check, got deleted=%d err=%+v", deleted, apiErr)
	}
	if _, err := os.Stat(newInst); err != nil {
		t.Fatalf("expected retrying 0.32.2 preserved on disk, stat err=%v", err)
	}
}
