package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func mustCanonicalDir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	canon, err := canonical(dir)
	if err != nil {
		t.Fatal(err)
	}
	return canon
}

func makeExecutableBinary(t *testing.T, path string) string {
	t.Helper()
	if runtime.GOOS == "windows" && filepath.Ext(path) == "" {
		path += ".exe"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	canon, err := canonical(path)
	if err != nil {
		t.Fatal(err)
	}
	return canon
}

func newReadOnlyAssetTestService(t *testing.T) (*Service, string, string, string, string) {
	t.Helper()
	tmp := t.TempDir()
	ws := mustCanonicalDir(t, filepath.Join(tmp, "dev-profile", "workspace"))
	results := mustCanonicalDir(t, filepath.Join(ws, "results"))
	devModels := mustCanonicalDir(t, filepath.Join(tmp, "dev-assets", "models"))
	devEngines := mustCanonicalDir(t, filepath.Join(tmp, "dev-assets", "engines"))
	roModels := mustCanonicalDir(t, filepath.Join(tmp, "prod-ws", "models"))
	roEngines := mustCanonicalDir(t, filepath.Join(tmp, "prod-ws", "engines"))
	cliBin := makeExecutableBinary(t, filepath.Join(tmp, "bin", "inferyard"))
	settingsDir := mustCanonicalDir(t, filepath.Join(tmp, "dev-profile"))

	paths := &BoundPaths{
		CLI: cliBin, Workspace: ws, Results: results,
		Models: devModels, Engines: devEngines,
		ReadOnlyModels:  []string{roModels},
		ReadOnlyEngines: []string{roEngines},
		Settings:        filepath.Join(settingsDir, "settings.json"),
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	svc, err := New(ctx, Options{
		Paths: paths,
		Execute: func(context.Context, string, ...string) (inferyard.Execution, error) {
			return inferyard.Execution{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, devModels, devEngines, roModels, roEngines
}

func TestReadOnlyProdAssetsScanAndBlockDeletion(t *testing.T) {
	svc, devModels, devEngines, roModels, roEngines := newReadOnlyAssetTestService(t)

	devModelPath := filepath.Join(devModels, "dev-model.gguf")
	roModelPath := filepath.Join(roModels, "prod-model.gguf")
	if err := os.WriteFile(devModelPath, []byte("GGUFdev"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(roModelPath, []byte("GGUFprod"), 0o644); err != nil {
		t.Fatal(err)
	}
	devEngPath := makeExecutableBinary(t, filepath.Join(devEngines, "llama-dev", "llama-server"))
	roEngPath := makeExecutableBinary(t, filepath.Join(roEngines, "llama-prod", "llama-server"))

	// Seed scanned models for both dev and read-only prod roots, and even add roModels to ExtraModelsRoots
	// to verify read-only protection still wins.
	scan := inferyard.AssetScan{
		Models: []inferyard.ScannedModel{
			{Name: "dev-model.gguf", Format: "gguf", Path: devModelPath, Available: true},
			{Name: "prod-model.gguf", Format: "gguf", Path: roModelPath, Available: true},
		},
	}
	rawScan, err := json.Marshal(scan)
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.settings.ExtraModelsRoots = []string{roModels}
	svc.assets.Snapshot, svc.assets.Parsed = rawScan, &scan
	svc.mu.Unlock()

	reg := svc.Registry()
	if !slices.Contains(reg.ModelRoots, roModels) {
		t.Fatalf("expected read-only model root in Registry.ModelRoots, got %v", reg.ModelRoots)
	}

	var devModel, prodModel *ModelAsset
	for i := range reg.Models {
		switch reg.Models[i].Path {
		case devModelPath:
			devModel = &reg.Models[i]
		case roModelPath:
			prodModel = &reg.Models[i]
		}
	}
	if devModel == nil || !devModel.Deletable {
		t.Fatalf("expected dev model to be deletable, got %+v", devModel)
	}
	if prodModel == nil || prodModel.Deletable {
		t.Fatalf("expected read-only prod model to be non-deletable, got %+v", prodModel)
	}
	if apiErr := svc.DeleteManagedAsset("model", prodModel.Name); apiErr == nil || apiErr.Code != "asset_not_deletable" {
		t.Fatalf("expected asset_not_deletable for prod model, got %+v", apiErr)
	}
	if _, err := os.Stat(roModelPath); err != nil {
		t.Fatalf("read-only prod model must remain on disk: %v", err)
	}

	var devEng, prodEng *EngineAsset
	for i := range reg.Engines {
		switch reg.Engines[i].Path {
		case devEngPath:
			devEng = &reg.Engines[i]
		case roEngPath:
			prodEng = &reg.Engines[i]
		}
	}
	if devEng == nil || !devEng.Deletable {
		t.Fatalf("expected dev engine to be deletable, got %+v", devEng)
	}
	if prodEng == nil || prodEng.Deletable {
		t.Fatalf("expected read-only prod engine to be non-deletable, got %+v", prodEng)
	}
	if apiErr := svc.DeleteManagedAsset("engine", prodEng.Name); apiErr == nil || apiErr.Code != "asset_not_deletable" {
		t.Fatalf("expected asset_not_deletable for prod engine, got %+v", apiErr)
	}
	if _, err := os.Stat(roEngPath); err != nil {
		t.Fatalf("read-only prod engine must remain on disk: %v", err)
	}
}

func TestReadOnlyProdManagedVenvEngineDiscoveredAndUpgradeBlocked(t *testing.T) {
	svc, _, _, _, roEngines := newReadOnlyAssetTestService(t)

	installDir := filepath.Join(roEngines, "mlx-lm-prod")
	venvBinDir := filepath.Join(installDir, "venv", "bin")
	if runtime.GOOS == "windows" {
		venvBinDir = filepath.Join(installDir, "venv", "Scripts")
	}
	pyExe := makeExecutableBinary(t, filepath.Join(venvBinDir, "python"))
	if err := writeManagedEngineReceipt(installDir, managedEngineReceipt{
		Family:      "mlx-lm",
		InstallMode: managedEngineVenvInstallMode,
		Version:     "0.20.0",
	}); err != nil {
		t.Fatal(err)
	}
	instJSON := filepath.Join(installDir, "installation.json")
	decl := map[string]any{
		"schema_version": 1,
		"family":         "mlx-lm",
		"executable":     pyExe,
		"python":         pyExe,
		"version":        "0.20.0",
	}
	rawDecl, err := json.Marshal(decl)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(instJSON, rawDecl, 0o644); err != nil {
		t.Fatal(err)
	}

	reg := svc.Registry()
	var prodMLX *EngineAsset
	for i := range reg.Engines {
		if reg.Engines[i].Family == "mlx-lm" {
			prodMLX = &reg.Engines[i]
			break
		}
	}
	if prodMLX == nil {
		t.Fatalf("expected read-only prod mlx-lm installation to be discovered, got %+v", reg.Engines)
	}
	if prodMLX.Deletable {
		t.Fatalf("expected read-only prod mlx-lm installation not to be deletable: %+v", prodMLX)
	}
	if apiErr := svc.DeleteManagedAsset("engine", prodMLX.Name); apiErr == nil || apiErr.Code != "asset_not_deletable" {
		t.Fatalf("expected asset_not_deletable for prod mlx-lm, got %+v", apiErr)
	}

	// Verify EngineUpdates downgrades in-place venv upgrade to drawer for read-only prod venv engines.
	svc.engineUpdater.mu.Lock()
	svc.engineUpdater.remote = map[string]remoteEngineRelease{
		"mlx-lm": {Family: "mlx-lm", Version: "0.99.0", ReleaseURL: "https://example.com/mlx"},
	}
	svc.engineUpdater.mu.Unlock()
	updates := svc.EngineUpdates()
	if info, ok := updates[prodMLX.Name]; ok && info.Action == EngineUpdateActionVenv {
		t.Fatalf("read-only prod venv engine must not advertise in-place venv upgrade: %+v", info)
	}
}
