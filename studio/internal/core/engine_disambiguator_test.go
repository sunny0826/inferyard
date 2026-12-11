package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanupOldEnginesDeletesMultipleSameVersionDirs(t *testing.T) {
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
	dupA := mkManagedVenv("mlx-lm-0.32.2-a", "0.32.2")
	dupB := mkManagedVenv("mlx-lm-0.32.2-b", "0.32.2")
	newest := mkManagedVenv("mlx-lm-0.33.0", "0.33.0")

	svc := testService(t)
	configureTestService(svc, ws)

	plan, apiErr := svc.InspectOldEngineCleanup("mlx-lm")
	if apiErr != nil || len(plan.Items) != 2 {
		t.Fatalf("expected 2 same-version old mlx-lm dirs in cleanup plan, got plan=%+v err=%+v", plan, apiErr)
	}
	deleted, apiErr := svc.CleanupOldEngines(plan.Items)
	if apiErr != nil || deleted != 2 {
		t.Fatalf("CleanupOldEngines = (%d, %+v), want (2, nil)", deleted, apiErr)
	}
	for _, removed := range []string{dupA, dupB} {
		if _, err := os.Stat(filepath.Dir(removed)); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted, stat err=%v", removed, err)
		}
	}
	if _, err := os.Stat(newest); err != nil {
		t.Fatalf("expected newest 0.33.0 preserved, stat err=%v", err)
	}
}

func TestEngineDisambiguatorLabelWindowsRemotePaths(t *testing.T) {
	oldWin := EngineAsset{
		Name: "llama.cpp · b13056 · old", Family: "llama-cpp", Version: "b13056", Managed: true,
		Path: `C:\Users\dev\.inferyard\engines\llama-b12900\llama-server.exe`,
	}
	newWin := EngineAsset{
		Name: "llama.cpp · b13056 · new", Family: "llama-cpp", Version: "b13056", Managed: true,
		Path: `C:\Users\dev\.inferyard\engines\llama-b13056\llama-server.exe`,
	}
	if got := EngineDisambiguatorLabel(oldWin); got != "llama-b12900" {
		t.Fatalf("EngineDisambiguatorLabel(oldWin) = %q, want llama-b12900", got)
	}
	if got := EngineDisambiguatorLabel(newWin); got != "llama-b13056" {
		t.Fatalf("EngineDisambiguatorLabel(newWin) = %q, want llama-b13056", got)
	}
	engines := []EngineAsset{oldWin, newWin}
	ApplyDefaultEngineFlags(engines, nil, nil)
	if engines[0].IsDefault || !engines[1].IsDefault {
		t.Fatalf("expected matching Windows directory llama-b13056 selected as default, got %+v", engines)
	}
}
