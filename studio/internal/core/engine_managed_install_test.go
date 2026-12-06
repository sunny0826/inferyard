package core

import (
	"path/filepath"
	"slices"
	"testing"
)

func createManagedPython(t *testing.T, venvDir string) {
	t.Helper()
	mustWriteFile(t, managedEnginePython(venvDir), []byte("python"), 0o755)
}

func writeManagedReceiptFixture(t *testing.T, dir, family, version, mode, sourceURL string) {
	t.Helper()
	mustWriteJSON(t, filepath.Join(dir, managedEngineReceiptName), managedEngineReceipt{
		Definition: managedEngineDefinition, Family: family, Version: version, InstallMode: mode, SourceURL: sourceURL, InstalledAt: "2026-12-03T04:00:00Z",
	}, 0o600)
}

func TestManagedVenvRegistryInspectAndDelete(t *testing.T) {
	_, workspace := isolatedHomeAndBase(t)
	s := testService(t, assetTestExec)
	installDir := filepath.Join(workspace, "engines", "mlx-lm-0.32.2")
	createManagedPython(t, filepath.Join(installDir, "venv"))
	installationPath := writeTestInstallation(t, installDir, "mlx-lm", map[string]any{"executable": "python", "environment": map[string]string{}})
	writeManagedReceiptFixture(t, installDir, "mlx-lm", "0.32.2", managedEngineVenvInstallMode, "")

	externalPath := writeTestInstallation(t, filepath.Join(workspace, "external"), "mlx-lm", map[string]any{"executable": "python", "environment": map[string]string{}})
	discoveredDir := filepath.Join(workspace, "engines", "mlx-lm-discovered")
	discoveredPath := writeTestInstallation(t, discoveredDir, "mlx-lm", map[string]any{"executable": "python", "environment": map[string]string{}})
	writeManagedReceiptFixture(t, discoveredDir, "mlx-lm", "0.32.2", managedEngineVenvInstallMode, "")
	configureTestService(s, workspace, "", installationPath, externalPath)

	var managed *EngineAsset
	discovered := false
	for _, eng := range s.Registry().Engines {
		switch eng.Path {
		case discoveredPath:
			discovered = eng.Managed && eng.Deletable
		case installationPath:
			cp := eng
			managed = &cp
		case externalPath:
			if eng.Managed || eng.Deletable || eng.InstallMode != "external" {
				t.Fatalf("external engine marked managed: %+v", eng)
			}
		}
	}
	if !discovered || managed == nil || !managed.Managed || !managed.Deletable || managed.InstallMode != managedEngineVenvInstallMode || managed.Version != "0.32.2" {
		t.Fatalf("unexpected managed/discovered registry: discovered=%v managed=%+v", discovered, managed)
	}
	info, apiErr := s.InspectDeleteAsset("engine", managed.Name)
	if apiErr != nil || info.Scope != "managed_venv_engine" || info.TargetPath != installDir || info.ReclaimableBytes == nil {
		t.Fatalf("inspect = %+v, %+v", info, apiErr)
	}
	mustAPI(t, s.DeleteManagedAssetVerified("engine", managed.Name, info.TargetPath, info.Fingerprint))
	mustNotExist(t, installDir)
	if rem := s.userSettings().EngineInstallations; slices.Contains(rem, installationPath) || !slices.Contains(rem, externalPath) {
		t.Fatalf("unexpected registrations after delete: %+v", rem)
	}
}

func TestManagedVenvDeleteBlockedByExternalWizardDependent(t *testing.T) {
	_, workspace := isolatedHomeAndBase(t)
	s := testService(t, assetTestExec)
	installDir := filepath.Join(workspace, "engines", "mlx-lm-0.32.2")
	venvDir := filepath.Join(installDir, "venv")
	createManagedPython(t, venvDir)
	extra := map[string]any{"executable": filepath.ToSlash(managedEnginePython(venvDir)), "runtime_roots": []string{filepath.ToSlash(venvDir)}, "environment": map[string]string{}}
	instPath := writeTestInstallation(t, installDir, "mlx-lm", extra)
	writeManagedReceiptFixture(t, installDir, "mlx-lm", "0.32.2", managedEngineVenvInstallMode, "")
	wizardInst := filepath.Join(workspace, "engine-installations", "mlx-lm-venv.json")
	mustWriteJSON(t, wizardInst, map[string]any{
		"schema_version": 3, "definition": "local-engine-installation.v1", "family": "mlx-lm",
		"executable": extra["executable"], "working_directory": filepath.ToSlash(installDir),
		"runtime_roots": extra["runtime_roots"], "environment": map[string]string{},
	}, 0o600)
	configureTestService(s, workspace, "", instPath, wizardInst)

	var managed *EngineAsset
	for _, eng := range s.Registry().Engines {
		if eng.Path == instPath {
			cp := eng
			managed = &cp
			break
		}
	}
	if managed == nil || managed.Deletable {
		t.Fatalf("expected non-deletable managed venv, got %+v", managed)
	}
	if _, err := s.InspectDeleteAsset("engine", managed.Name); err == nil || err.Code != "asset_not_deletable" {
		t.Fatalf("expected asset_not_deletable, got %+v", err)
	}
}

func TestManualWorkspaceInstallationWithoutReceiptIsNotManaged(t *testing.T) {
	_, workspace := isolatedHomeAndBase(t)
	s := testService(t, assetTestExec)
	manualPath := writeTestInstallation(t, filepath.Join(workspace, "engines", "custom-mlx"), "mlx-lm", map[string]any{"executable": "python", "environment": map[string]string{}})
	configureTestService(s, workspace, "", manualPath)
	for _, eng := range s.Registry().Engines {
		if eng.Path == manualPath {
			if eng.Managed || eng.Deletable || eng.InstallMode != "external" {
				t.Fatalf("manual installation without receipt should remain external: %+v", eng)
			}
			return
		}
	}
	t.Fatal("expected manual installation in registry")
}

func TestCLIManagedEngineReceiptsAreAutoDiscoveredAndDeletable(t *testing.T) {
	_, workspace := isolatedHomeAndBase(t)
	s := testService(t, assetTestExec)
	configureTestService(s, workspace, "")

	vllmDir := filepath.Join(workspace, "engines", "vllm-0.31.0")
	vllmVenv := filepath.Join(vllmDir, "venv")
	createManagedPython(t, vllmVenv)
	vllmInst := writeTestInstallation(t, vllmDir, "vllm", map[string]any{"version": "0.31.0+cpu", "executable": filepath.ToSlash(managedEnginePython(vllmVenv)), "runtime_roots": []string{filepath.ToSlash(vllmVenv)}, "environment": map[string]string{}})
	writeManagedReceiptFixture(t, vllmDir, "vllm", "0.31.0+cpu", managedEngineVenvInstallMode, "")

	ninferDir := filepath.Join(workspace, "engines", "ninfer-0.4.2")
	ninferBin := filepath.Join(ninferDir, "ninfer-serve")
	mustWriteFile(t, ninferBin, []byte("bin"), 0o755)
	ninferInst := writeTestInstallation(t, ninferDir, "ninfer", map[string]any{"executable": filepath.ToSlash(ninferBin), "runtime_roots": []string{filepath.ToSlash(ninferDir)}, "environment": map[string]string{}})
	writeManagedReceiptFixture(t, ninferDir, "ninfer", "v0.4.2", "binary", "https://github.com/kvmem/kvmem/releases/download/v0.4.2/ninfer.tar.gz")

	ninferUnverDir := filepath.Join(workspace, "engines", "ninfer")
	ninferUnverBin := filepath.Join(ninferUnverDir, "ninfer-serve")
	mustWriteFile(t, ninferUnverBin, []byte("bin"), 0o755)
	ninferUnverInst := writeTestInstallation(t, ninferUnverDir, "ninfer", map[string]any{"executable": filepath.ToSlash(ninferUnverBin), "runtime_roots": []string{filepath.ToSlash(ninferUnverDir)}, "environment": map[string]string{}})
	writeManagedReceiptFixture(t, ninferUnverDir, "ninfer", "", "binary", "https://example.invalid/ninfer.tar.gz")

	extWrapInst := writeTestInstallation(t, filepath.Join(workspace, "engines", "llama-cpp-upstream-1.1.0"), "llama-cpp", map[string]any{"executable": "/opt/homebrew/bin/llama-server", "environment": map[string]string{}})

	byPath := map[string]EngineAsset{}
	for _, eng := range s.Registry().Engines {
		byPath[eng.Path] = eng
	}
	for _, tc := range []struct{ path, fam, mode, ver string }{
		{vllmInst, "vllm", managedEngineVenvInstallMode, "0.31.0+cpu"},
		{ninferInst, "ninfer", "binary", "v0.4.2"},
		{ninferUnverInst, "ninfer", "binary", ""},
	} {
		eng, ok := byPath[tc.path]
		if !ok || !eng.Managed || !eng.Deletable || eng.Family != tc.fam || eng.InstallMode != tc.mode || (tc.ver != "" && eng.Version != tc.ver) {
			t.Fatalf("%s mismatch: ok=%v eng=%+v", tc.path, ok, eng)
		}
	}
	if _, found := byPath[extWrapInst]; found {
		t.Fatal("unreceipted external wrapper in engines/ should not be auto-discovered")
	}
}
