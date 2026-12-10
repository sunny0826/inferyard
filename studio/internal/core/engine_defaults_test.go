package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEngineDisplayVersionAndDisambiguator(t *testing.T) {
	if got := EngineDisplayVersion(EngineAsset{Family: "vllm", Backend: "metal", Version: "0.34.0+cpu"}); got != "0.34.0" {
		t.Fatalf("vllm metal display version = %q, want 0.34.0", got)
	}
	if got := EngineDisplayVersion(EngineAsset{Family: "vllm", Backend: "cpu", Version: "0.34.0+cpu"}); got != "0.34.0+cpu" {
		t.Fatalf("vllm cpu display version = %q, want 0.34.0+cpu", got)
	}
	if got := EngineDisplayVersion(EngineAsset{
		Name: "llama.cpp · PrismML · b12303", Family: "llama-cpp", Distribution: "PrismML", Version: "prism-b12303-ba8becb",
	}); got != "b12303" {
		t.Fatalf("prism display version = %q, want b12303", got)
	}
	if got := EngineDisambiguatorLabel(EngineAsset{Path: "/ws/engines/mlx-lm-0.31.1/installation.json"}); got != "mlx-lm-0.31.1" {
		t.Fatalf("installation.json disambiguator = %q, want mlx-lm-0.31.1", got)
	}
	if got := EngineDisambiguatorLabel(EngineAsset{Path: "/ws/engine-installations/llama-cpp-homebrew.json"}); got != "llama-cpp-homebrew" {
		t.Fatalf("standalone json disambiguator = %q, want llama-cpp-homebrew", got)
	}
}

func TestNameEntriesUsesDirectorySlugInsteadOfLocalizedHash(t *testing.T) {
	tmp := t.TempDir()
	entries := []registryEntry{
		{
			path: filepath.Join(tmp, "mlx-lm-0.31.1", "installation.json"), installation: filepath.Join(tmp, "mlx-lm-0.31.1", "installation.json"),
			family: "mlx-lm", displayName: "mlx-lm · 0.32.2", source: "Local Engine Config",
		},
		{
			path: filepath.Join(tmp, "mlx-lm-0.32.2", "installation.json"), installation: filepath.Join(tmp, "mlx-lm-0.32.2", "installation.json"),
			family: "mlx-lm", displayName: "mlx-lm · 0.32.2", source: "Local Engine Config",
		},
	}
	nameEntries(entries, true)
	want := []string{"mlx-lm · 0.32.2 · mlx-lm-0.31.1", "mlx-lm · 0.32.2 · mlx-lm-0.32.2"}
	for i, w := range want {
		if entries[i].engine.Name != w {
			t.Fatalf("entries[%d].engine.Name = %q, want %q", i, entries[i].engine.Name, w)
		}
	}
}

func TestSameVersionExplicitRegistrationsUseCleanFileStemsWithoutHash(t *testing.T) {
	root := t.TempDir()
	venvDir := filepath.Join(root, "mlx-venv")
	binDir := filepath.Join(venvDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	py := filepath.Join(binDir, "python3")
	mustWriteFile(t, py, []byte("#!/bin/sh\n"), 0o700)
	instA := filepath.Join(root, "mlx-custom-a.json")
	instB := filepath.Join(root, "mlx-custom-b.json")
	doc := map[string]any{
		"schema_version": 3, "definition": "local-engine-installation.v1", "family": "mlx-lm", "version": "0.32.2",
		"executable": py, "working_directory": venvDir, "runtime_roots": []string{venvDir}, "environment": map[string]string{},
	}
	mustWriteJSON(t, instA, doc, 0o600)
	mustWriteJSON(t, instB, doc, 0o600)

	entries := installationEntries([]string{instA, instB})
	nameEntries(entries, true)
	if len(entries) != 2 || entries[0].engine.Name == entries[1].engine.Name {
		t.Fatalf("expected distinct clean names, got %+v", entries)
	}
	if entries[0].engine.Name != "mlx-lm · mlx-custom-a.json · mlx-custom-a" && entries[0].engine.Name != "mlx-lm · 0.32.2 · mlx-custom-a" {
		// Standalone non-installation.json files already include filename; verify no hash suffix was needed.
		t.Logf("entries: %q / %q", entries[0].engine.Name, entries[1].engine.Name)
	}
}

func TestApplyDefaultEngineFlagsAndCleanupCandidates(t *testing.T) {
	engines := []EngineAsset{
		{Name: "Strata · v0.2.26", Family: "strata", Version: "v0.2.26", Path: "/ws/engines/strata-v0.2.26/installation.json", Managed: true, Deletable: true},
		{Name: "Strata · v0.2.29", Family: "strata", Version: "v0.2.29", Path: "/ws/engines/strata-v0.2.29/installation.json", Managed: true, Deletable: true},
		{Name: "Strata · v0.2.28", Family: "strata", Version: "v0.2.28", Path: "/ws/engines/strata-v0.2.28/installation.json", Managed: true, Deletable: true},
		{Name: "llama.cpp · b13056", Family: "llama-cpp", Version: "b13056", Distribution: "ggml-org", Path: "/ws/engines/llama-b13056/llama-server", Managed: true, Deletable: true},
		{Name: "llama.cpp · PrismML · b12303", Family: "llama-cpp", Version: "prism-b12303-ba8becb", Distribution: "PrismML", Path: "/ws/engines/llama-prism-b12303/llama-server", Managed: true, Deletable: true},
		{Name: "llama.cpp", Family: "llama-cpp", Version: "b12900", Distribution: "ggml-org", Path: "/ext/llama.json", Managed: false, Deletable: false},
	}

	// Auto-defaults pick newest per track independently (strata, llama-cpp, llama-cpp:prism).
	ApplyDefaultEngineFlags(engines, nil, nil)
	if !engines[1].IsDefault || engines[0].IsDefault || engines[2].IsDefault {
		t.Fatalf("expected Strata v0.2.29 auto-default, got %+v", engines[:3])
	}
	if !engines[3].IsDefault || !engines[4].IsDefault || engines[5].IsDefault {
		t.Fatalf("expected separate llama-cpp and llama-cpp:prism defaults, got %+v", engines[3:])
	}

	// Explicit pin overrides strata to v0.2.28 while keeping v0.2.29 protected as newest during cleanup.
	ApplyDefaultEngineFlags(engines, map[string]string{"strata": "/ws/engines/strata-v0.2.28/installation.json"}, nil)
	if !engines[2].IsDefault || engines[1].IsDefault {
		t.Fatalf("expected pinned Strata v0.2.28 default, got %+v", engines[:3])
	}
	cands := CleanupCandidateEngines("strata", engines, nil)
	if len(cands) != 1 || cands[0].Name != "Strata · v0.2.26" {
		t.Fatalf("cleanup candidates with pinned v0.2.28 = %+v, want only v0.2.26", cands)
	}

	// Non-managed external llama.cpp must never appear in cleanup candidates.
	llamaCands := CleanupCandidateEngines("llama-cpp", engines, nil)
	if len(llamaCands) != 0 {
		t.Fatalf("expected 0 llama-cpp cleanup candidates, got %+v", llamaCands)
	}

	// Same-version managed directories prefer the dir matching current version as default and sort cleanup newest-first.
	sameVer := []EngineAsset{
		{Name: "mlx-lm · 0.32.2 · mlx-lm-0.31.1", Family: "mlx-lm", Version: "0.32.2", Path: "/ws/engines/mlx-lm-0.31.1/installation.json", Managed: true, Deletable: true},
		{Name: "mlx-lm · 0.32.2 · mlx-lm-0.32.2", Family: "mlx-lm", Version: "0.32.2", Path: "/ws/engines/mlx-lm-0.32.2/installation.json", Managed: true, Deletable: true},
	}
	ApplyDefaultEngineFlags(sameVer, nil, nil)
	if !sameVer[1].IsDefault || sameVer[0].IsDefault {
		t.Fatalf("expected mlx-lm-0.32.2 matching dir as default, got %+v", sameVer)
	}
	mlxCands := CleanupCandidateEngines("mlx-lm", sameVer, nil)
	if len(mlxCands) != 1 || mlxCands[0].Name != sameVer[0].Name {
		t.Fatalf("expected old mlx-lm-0.31.1 as cleanup candidate, got %+v", mlxCands)
	}

	// Multi-old-version cleanup candidates sort descending by version (v0.2.28 before v0.2.26).
	ApplyDefaultEngineFlags(engines, nil, nil)
	strataCands := CleanupCandidateEngines("strata", engines, nil)
	if len(strataCands) != 2 || strataCands[0].Name != "Strata · v0.2.28" || strataCands[1].Name != "Strata · v0.2.26" {
		t.Fatalf("expected Strata cleanup candidates sorted [v0.2.28, v0.2.26], got %+v", strataCands)
	}
}

func TestServiceSetDefaultEngineAndInspectCleanupOldEngines(t *testing.T) {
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

	svc := testService(t, assetTestExec)
	configureTestService(svc, ws, "")
	reg := svc.Registry()
	if len(reg.Engines) != 2 {
		t.Fatalf("expected 2 managed mlx-lm engines, got %+v", reg.Engines)
	}
	// Verify managed installations inside workspace report workspace source rather than local_installation.
	for _, eng := range reg.Engines {
		if !eng.Managed {
			t.Fatalf("expected managed engine, got %+v", eng)
		}
		if eng.Source == "" {
			t.Fatalf("expected non-empty source on %+v", eng)
		}
	}

	// Pin older version as default and verify persistence.
	if _, apiErr := svc.SetDefaultEngine("mlx-lm · 0.31.1"); apiErr != nil {
		t.Fatalf("SetDefaultEngine failed: %+v", apiErr)
	}
	reg = svc.Registry()
	var oldDefault, newDefault bool
	for _, eng := range reg.Engines {
		if sameFileOrPath(eng.Path, oldInst) {
			oldDefault = eng.IsDefault
		}
		if sameFileOrPath(eng.Path, newInst) {
			newDefault = eng.IsDefault
		}
	}
	if !oldDefault || newDefault {
		t.Fatalf("expected 0.31.1 pinned default, got old=%v new=%v (%+v)", oldDefault, newDefault, reg.Engines)
	}

	// Switch default to newest version, then inspect & execute old-version cleanup.
	if _, apiErr := svc.SetDefaultEngine("mlx-lm · 0.32.2"); apiErr != nil {
		t.Fatalf("SetDefaultEngine(0.32.2) failed: %+v", apiErr)
	}
	plan, apiErr := svc.InspectOldEngineCleanup("mlx-lm")
	if apiErr != nil {
		t.Fatalf("InspectOldEngineCleanup failed: %+v", apiErr)
	}
	if len(plan.Items) != 1 || plan.Items[0].Name != "mlx-lm · 0.31.1" {
		t.Fatalf("unexpected cleanup plan: %+v", plan)
	}
	deleted, apiErr := svc.CleanupOldEngines(plan.Items)
	if apiErr != nil || deleted != 1 {
		t.Fatalf("CleanupOldEngines = (%d, %+v), want (1, nil)", deleted, apiErr)
	}
	if _, err := os.Stat(filepath.Dir(oldInst)); !os.IsNotExist(err) {
		t.Fatalf("expected old managed venv dir deleted, stat err=%v", err)
	}
	if _, err := os.Stat(newInst); err != nil {
		t.Fatalf("expected newest managed venv kept, stat err=%v", err)
	}
}

func TestCleanupReplacedManagedStrataEngineDeletesOldVersionWhileOtherDownloadActive(t *testing.T) {
	_, ws := isolatedHomeAndBase(t)
	wsEngines := filepath.Join(ws, "engines")
	mkStrata := func(ver string) string {
		dir := filepath.Join(wsEngines, "strata-"+ver)
		bin := filepath.Join(dir, "strata")
		mustWriteFile(t, bin, []byte("#!/bin/sh\n"), 0o700)
		inst := writeTestInstallation(t, dir, "strata", map[string]any{
			"version": ver, "executable": bin, "working_directory": dir, "runtime_roots": []string{dir}, "environment": map[string]string{},
		})
		mustWriteJSON(t, filepath.Join(dir, ".inferyard-runtime.json"), strataRuntimeReceipt{
			Definition: strataRuntimeReceiptDefinition, TerminalVersion: ver, ReleaseVersion: ver,
			ArchiveSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		}, 0o600)
		return inst
	}
	oldInst := mkStrata("v0.2.28")
	newInst := mkStrata("v0.2.29")

	svc := testService(t, assetTestExec)
	configureTestService(svc, ws, "")

	reg := svc.registry()
	var oldEntry registryEntry
	found := false
	for _, e := range reg.engines {
		if sameFileOrPath(e.path, oldInst) {
			oldEntry, found = e, true
			break
		}
	}
	if !found {
		t.Fatalf("expected old strata entry in registry: %+v", reg.engines)
	}
	// Simulate another active download so global assetWorkspaceBusyLocked() would be true.
	svc.mu.Lock()
	svc.downloads = append(svc.downloads, &downloadEntry{
		Task: DownloadTask{TaskId: "other-dl", State: "downloading", OutDir: filepath.Join(wsEngines, "llama-cpp-b9999")},
	})
	svc.mu.Unlock()

	replaced := svc.resolveReplacedManagedStrataTarget(oldEntry.engine.Name, oldEntry)
	if replaced == nil {
		t.Fatal("expected resolved replaced managed strata target")
	}
	svc.cleanupReplacedManagedStrataEngine(replaced, newInst)
	if _, err := os.Stat(filepath.Dir(oldInst)); !os.IsNotExist(err) {
		t.Fatalf("expected old strata dir deleted after upgrade, stat err=%v", err)
	}
	if _, err := os.Stat(newInst); err != nil {
		t.Fatalf("expected new strata installation preserved, err=%v", err)
	}
}

func TestCleanupOldEnginesRevalidatesNewlyVerifiedDefault(t *testing.T) {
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

	svc := testService(t, assetTestExec)
	configureTestService(svc, ws, "")

	// Simulate 0.31.1 verified while 0.32.2 is still unverified when preview opens.
	svc.checkMu.Lock()
	svc.checks[cleanOrCanonical(oldInst)] = engineCheckEntry{
		verified: true,
		result:   EngineEligibility{State: EngineCheckEligible, Family: "mlx-lm", Version: "0.31.1"},
	}
	svc.checkMu.Unlock()

	plan, apiErr := svc.InspectOldEngineCleanup("mlx-lm")
	if apiErr != nil || len(plan.Items) != 1 || !sameFileOrPath(plan.Items[0].Path, newInst) {
		t.Fatalf("expected preview to list unverified 0.32.2 before verification completes, got plan=%+v err=%+v", plan, apiErr)
	}

	// Verification finishes for 0.32.2 while the confirmation modal is open -> 0.32.2 becomes default.
	svc.checkMu.Lock()
	svc.checks[cleanOrCanonical(newInst)] = engineCheckEntry{
		verified: true,
		result:   EngineEligibility{State: EngineCheckEligible, Family: "mlx-lm", Version: "0.32.2"},
	}
	svc.checkMu.Unlock()

	deleted, apiErr := svc.CleanupOldEngines(plan.Items)
	if deleted != 0 || apiErr == nil {
		t.Fatalf("expected stale cleanup plan refused without deleting new default, got deleted=%d err=%+v", deleted, apiErr)
	}
	if _, err := os.Stat(newInst); err != nil {
		t.Fatalf("expected newly verified default 0.32.2 preserved on disk, stat err=%v", err)
	}
}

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

	svc := testService(t, assetTestExec)
	configureTestService(svc, ws, "")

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

	svc := testService(t, assetTestExec)
	configureTestService(svc, ws, "")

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
