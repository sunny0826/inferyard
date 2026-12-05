package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeStrataManagedInstall(t *testing.T, root string) (string, string) {
	t.Helper()
	engines := filepath.Join(root, "engines")
	outDir := filepath.Join(engines, "strata-v0.2.26")
	terminal := filepath.Join(outDir, "terminal", "0.1.74")
	if err := os.MkdirAll(filepath.Join(terminal, "python", "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(terminal, "serve"), 0o700); err != nil {
		t.Fatal(err)
	}
	python := filepath.Join(terminal, "python", "bin", "python")
	if err := os.WriteFile(python, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(terminal, "serve", "server.py"), []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	receipt, _ := json.Marshal(map[string]any{
		"definition": "strata-runtime.v1", "source": "https://example.invalid/strata-control-0.1.74-macos-arm64.tar.gz",
		"archive_sha256": strings.Repeat("c", 64), "feed": "https://example.invalid", "release_version": "v0.2.26", "terminal_version": "0.1.74",
	})
	if err := os.WriteFile(filepath.Join(outDir, ".inferyard-runtime.json"), receipt, 0o600); err != nil {
		t.Fatal(err)
	}
	installation, _ := json.Marshal(map[string]any{
		"schema_version": 3, "definition": "local-engine-installation.v1", "family": "strata",
		"executable": python, "working_directory": outDir, "runtime_roots": []string{terminal}, "environment": map[string]string{},
	})
	instPath := filepath.Join(outDir, "installation.json")
	if err := os.WriteFile(instPath, installation, 0o600); err != nil {
		t.Fatal(err)
	}
	return instPath, outDir
}

func TestStrataManagedInstallIsRecognizedAndVersioned(t *testing.T) {
	_, root := isolatedHomeAndBase(t)
	instPath, outDir := writeStrataManagedInstall(t, root)
	if !hasStrataRuntimeReceipt(outDir) {
		t.Fatal("Strata runtime receipt not recognized")
	}
	if dir, ok := managedStrataInstallDir(instPath, instPath, filepath.Join(root, "engines"), nil); !ok || dir != outDir {
		t.Fatalf("managed Strata install dir = %q ok=%v", dir, ok)
	}
	version := readInstallationVersion(instPath)
	if version != "v0.2.26" {
		t.Fatalf("managed Strata version = %q, want release version from receipt", version)
	}
	external := filepath.Join(t.TempDir(), "strata-v0.2.25")
	if err := os.MkdirAll(external, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := strataInstalledVersion([]string{external}); got != "v0.2.25" {
		t.Fatalf("versioned Strata directory version = %q", got)
	}
}

func TestStrataPrepareArgsMirrorManagedInstall(t *testing.T) {
	req := &StrataSetupRequest{
		DisplayVersion: "v0.2.26", TerminalURL: "https://example.invalid/terminal.tar.gz",
		TerminalSHA256: strings.Repeat("a", 64), FeedURL: "https://example.invalid/feed",
	}
	args := strataPrepareArgs("/out", "/data", req, true, "http://127.0.0.1:7890")
	joined := strings.Join(args, " ")
	for _, want := range []string{"engine prepare-strata", "--out /out", "--data-dir /data", "--terminal https://example.invalid/terminal.tar.gz", "--expected-sha256", "--feed https://example.invalid/feed", "--release-version v0.2.26", "--resume", "--proxy-origin http://127.0.0.1:7890"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %v", want, args)
		}
	}
	if strings.Contains(joined, "--engine-only") || strings.Contains(joined, "prepare-polystrata") {
		t.Fatalf("Strata install must not reuse PolyStrata arguments: %v", args)
	}
}

func TestStrataManagedEngineDeleteInspectAndRun(t *testing.T) {
	svc := testService(t, assetTestExec)
	_, ws := isolatedHomeAndBase(t)
	instPath, outDir := writeStrataManagedInstall(t, ws)
	canonInst, err := canonical(instPath)
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.settings.WorkspaceRoot = &ws
	svc.settings.EngineInstallations = []string{instPath}
	svc.mu.Unlock()
	svc.checkMu.Lock()
	svc.checks[canonInst] = engineCheckEntry{key: installationKey(canonInst), verified: true, result: EngineEligibility{State: EngineCheckEligible, Family: "strata"}}
	svc.checkNames = []engineCheckTarget{{name: "Strata", path: canonInst, key: installationKey(canonInst)}}
	svc.checkMu.Unlock()

	reg := svc.Registry()
	var eng EngineAsset
	for _, candidate := range reg.Engines {
		if candidate.Family == "strata" && strings.HasPrefix(candidate.Path, outDir) {
			eng = candidate
		}
	}
	if eng.Name == "" || !eng.Managed || eng.InstallMode != ManagedStrataInstallMode || eng.Version != "v0.2.26" || !eng.Deletable {
		t.Fatalf("managed Strata engine not exposed correctly: %+v", eng)
	}
	info, apiErr := svc.InspectDeleteAsset("engine", eng.Name)
	if apiErr != nil {
		t.Fatalf("inspect: %+v", apiErr)
	}
	if info.Scope != managedStrataScope || !sameFileOrPath(info.TargetPath, outDir) {
		t.Fatalf("unexpected delete inspection: %+v", info)
	}
	if apiErr := svc.DeleteManagedAssetVerified("engine", eng.Name, info.TargetPath, info.Fingerprint); apiErr != nil {
		t.Fatalf("delete: %+v", apiErr)
	}
	wait(t, func() bool { return !svc.Registry().Refreshing })
	if _, err := os.Stat(outDir); !os.IsNotExist(err) {
		t.Fatalf("managed Strata directory still present after delete")
	}
	if insts := svc.Settings().Settings.EngineInstallations; len(insts) != 0 {
		t.Fatalf("installation still registered after delete: %+v", insts)
	}
}

func TestManagedEngineDeleteTreatsDataDirInsideInstallAsDependency(t *testing.T) {
	installDir := t.TempDir()
	other := t.TempDir()
	declaration, _ := json.Marshal(map[string]any{
		"executable":        filepath.Join(other, "python", "bin", "python"),
		"working_directory": other,
		"runtime_roots":     []string{other},
		"data_dir":          filepath.Join(installDir, "Strata-data"),
	})
	instPath := filepath.Join(other, "installation.json")
	if err := os.WriteFile(instPath, declaration, 0o600); err != nil {
		t.Fatal(err)
	}
	engines := []registryEntry{
		{path: instPath, installation: instPath, family: "polystrata"},
		{path: filepath.Join(installDir, "installation.json"), installation: filepath.Join(installDir, "installation.json")},
	}
	if !managedVenvHasExternalDependents(installDir, engines[1].path, engines) {
		t.Fatal("another installation whose data_dir lives inside the install dir must block deletion")
	}
}
