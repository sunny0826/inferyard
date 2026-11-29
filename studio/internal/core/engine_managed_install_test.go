package core

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func createManagedPython(t *testing.T, venvDir string) {
	t.Helper()
	python := managedEnginePython(venvDir)
	mustWriteFile(t, python, []byte("python"), 0o755)
}

func TestManagedVenvRegistryInspectAndDelete(t *testing.T) {
	_, workspace := isolatedHomeAndBase(t)
	s := testService(t, assetTestExec)
	s.settings.WorkspaceRoot = &workspace
	installDir := filepath.Join(workspace, "engines", "mlx-lm-0.32.2")
	installationPath := filepath.Join(installDir, "installation.json")
	createManagedPython(t, filepath.Join(installDir, "venv"))
	declaration := []byte(`{"schema_version":3,"definition":"local-engine-installation.v1","family":"mlx-lm","executable":"python","environment":{}}`)
	mustWriteFile(t, installationPath, declaration, 0o600)
	if failure := writeManagedEngineReceipt(installDir, managedEngineReceipt{
		Definition: managedEngineDefinition, Family: "mlx-lm", Version: "0.32.2", InstallMode: managedEngineVenvInstallMode,
	}); failure != nil {
		t.Fatal(failure)
	}
	externalPath := filepath.Join(workspace, "external", "installation.json")
	mustWriteFile(t, externalPath, declaration, 0o600)
	discoveredDir := filepath.Join(workspace, "engines", "mlx-lm-discovered")
	discoveredPath := filepath.Join(discoveredDir, "installation.json")
	mustWriteFile(t, discoveredPath, declaration, 0o600)
	if failure := writeManagedEngineReceipt(discoveredDir, managedEngineReceipt{
		Definition: managedEngineDefinition, Family: "mlx-lm", Version: "0.32.2", InstallMode: managedEngineVenvInstallMode,
	}); failure != nil {
		t.Fatal(failure)
	}
	s.settings.EngineInstallations = []string{installationPath, externalPath}

	var managed *EngineAsset
	discovered := false
	for _, eng := range s.Registry().Engines {
		if eng.Path == discoveredPath && eng.Managed && eng.Deletable {
			discovered = true
		}
		if eng.Path == installationPath {
			managed = &eng
		}
		if eng.Path == externalPath && (eng.Managed || eng.Deletable || eng.InstallMode != "external") {
			t.Fatalf("external engine marked managed: %+v", eng)
		}
	}
	if !discovered {
		t.Fatal("unregistered managed installation was not discovered")
	}
	if managed == nil || !managed.Managed || !managed.Deletable || managed.InstallMode != managedEngineVenvInstallMode || managed.Version != "0.32.2" {
		t.Fatalf("managed registry entry = %+v", managed)
	}
	info, failure := s.InspectDeleteAsset("engine", managed.Name)
	if failure != nil || info.Scope != "managed_venv_engine" || info.TargetPath != installDir || info.ReclaimableBytes == nil {
		t.Fatalf("inspect = %+v, %+v", info, failure)
	}
	if failure := s.DeleteManagedAssetVerified("engine", managed.Name, info.TargetPath, info.Fingerprint); failure != nil {
		t.Fatalf("delete: %+v", failure)
	}
	if _, err := os.Stat(installDir); !os.IsNotExist(err) {
		t.Fatalf("managed install still exists: %v", err)
	}
	remaining := s.userSettings().EngineInstallations
	if slices.Contains(remaining, installationPath) || !slices.Contains(remaining, externalPath) {
		t.Fatalf("unexpected registrations after delete: %+v", remaining)
	}
}

func TestManagedVenvDeleteBlockedByExternalWizardDependent(t *testing.T) {
	_, workspace := isolatedHomeAndBase(t)
	s := testService(t, assetTestExec)
	s.settings.WorkspaceRoot = &workspace
	installDir := filepath.Join(workspace, "engines", "mlx-lm-0.32.2")
	venvDir := filepath.Join(installDir, "venv")
	createManagedPython(t, venvDir)
	py := managedEnginePython(venvDir)
	instPath := filepath.Join(installDir, "installation.json")
	decl := []byte(`{"schema_version":3,"definition":"local-engine-installation.v1","family":"mlx-lm","executable":"` + filepath.ToSlash(py) + `","working_directory":"` + filepath.ToSlash(installDir) + `","runtime_roots":["` + filepath.ToSlash(venvDir) + `"],"environment":{}}`)
	mustWriteFile(t, instPath, decl, 0o600)
	if failure := writeManagedEngineReceipt(installDir, managedEngineReceipt{
		Definition: managedEngineDefinition, Family: "mlx-lm", Version: "0.32.2", InstallMode: managedEngineVenvInstallMode,
	}); failure != nil {
		t.Fatal(failure)
	}
	wizardInst := filepath.Join(workspace, "engine-installations", "mlx-lm-venv.json")
	mustWriteFile(t, wizardInst, decl, 0o600)
	s.settings.EngineInstallations = []string{instPath, wizardInst}

	var managed *EngineAsset
	for _, eng := range s.Registry().Engines {
		if eng.Path == instPath {
			managed = &eng
			break
		}
	}
	if managed == nil {
		t.Fatal("expected managed installation in registry")
	}
	if managed.Deletable {
		t.Fatalf("expected managed venv with external wizard dependent to be non-deletable: %+v", managed)
	}
	if _, err := s.InspectDeleteAsset("engine", managed.Name); err == nil || err.Code != "asset_not_deletable" {
		t.Fatalf("expected asset_not_deletable, got %+v", err)
	}
}

func TestManualWorkspaceInstallationWithoutReceiptIsNotManaged(t *testing.T) {
	_, workspace := isolatedHomeAndBase(t)
	s := testService(t, assetTestExec)
	s.settings.WorkspaceRoot = &workspace
	manualPath := filepath.Join(workspace, "engines", "custom-mlx", "installation.json")
	decl := []byte(`{"schema_version":3,"definition":"local-engine-installation.v1","family":"mlx-lm","executable":"python","environment":{}}`)
	mustWriteFile(t, manualPath, decl, 0o600)
	s.settings.EngineInstallations = []string{manualPath}

	var found *EngineAsset
	for _, eng := range s.Registry().Engines {
		if eng.Path == manualPath {
			found = &eng
			break
		}
	}
	if found == nil {
		t.Fatal("expected manual installation in registry")
	}
	if found.Managed || found.Deletable || found.InstallMode != "external" {
		t.Fatalf("manual installation without receipt should remain external/linked: %+v", found)
	}
}
