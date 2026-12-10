package core

import (
	"context"
	"encoding/json"
	"inferyard/internal/platforms"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDeleteManagedAssetSingleGGUFFolderAndSiblings(t *testing.T) {
	_, base := isolatedHomeAndBase(t)
	modelsRoot := filepath.Join(base, "models")
	slugDir, sharedDir := filepath.Join(modelsRoot, "smol-slug"), filepath.Join(modelsRoot, "shared-slug")

	soleGGUF := filepath.Join(slugDir, "smol.gguf")
	mustWriteFile(t, soleGGUF, []byte("gguf"), 0o644)
	mustWriteFile(t, filepath.Join(slugDir, "source.json"), []byte("{}"), 0o644)
	mustWriteFile(t, filepath.Join(slugDir, "smol.gguf.part"), []byte("p"), 0o644)
	mustWriteFile(t, filepath.Join(slugDir, "model-assets.json"), []byte("{}"), 0o644)

	sharedGGUF, siblingFile := filepath.Join(sharedDir, "main.gguf"), filepath.Join(sharedDir, "notes.txt")
	mustWriteFile(t, sharedGGUF, []byte("gguf"), 0o644)
	mustWriteFile(t, siblingFile, []byte("keep"), 0o644)

	models := []inferyard.ScannedModel{
		{Path: soleGGUF, Name: "smol", Format: "gguf", SizeBytes: ptr(int64(4)), Available: true},
		{Path: sharedGGUF, Name: "main", Format: "gguf", SizeBytes: ptr(int64(4)), Available: true},
	}
	t.Cleanup(SetTestScanAssets(func(_ context.Context, _ platforms.ScanAssetsOptions) (*platforms.AssetScanExecution, error) {
		list := []inferyard.ScannedModel{}
		for _, m := range models {
			if _, err := os.Stat(m.Path); err == nil {
				list = append(list, m)
			}
		}
		return mockAssetScanExecution(list, nil), nil
	}))
	s := testService(t, assetTestExec)
	s.mu.Lock()
	s.settings.WorkspaceRoot = &base
	s.assets.Parsed = &inferyard.AssetScan{Definition: inferyard.AssetScanDefinition, Models: models, Engines: []inferyard.ScannedEngine{}}
	s.mu.Unlock()

	mustAPI(t, s.DeleteManagedAsset("model", "smol.gguf"))
	mustNotExist(t, slugDir)
	wait(t, func() bool { return !s.Registry().Refreshing })

	mustAPI(t, s.DeleteManagedAsset("model", "main.gguf"))
	mustNotExist(t, sharedGGUF)
	mustExist(t, siblingFile)
}

func TestDeleteManagedAssetRefusesBusyWorkspaceAndSafetyViolations(t *testing.T) {
	_, base := isolatedHomeAndBase(t)
	modelsRoot, resultsRoot := filepath.Join(base, "models"), filepath.Join(base, "results")
	safeGGUF, evidenceDir := filepath.Join(modelsRoot, "safe.gguf"), filepath.Join(modelsRoot, "run-evidence")
	mustMkdir(t, resultsRoot)
	mustWriteFile(t, safeGGUF, []byte("gguf"), 0o644)
	mustWriteFile(t, filepath.Join(evidenceDir, "manifest.json"), []byte("{}"), 0o644)

	s := testService(t, assetTestExec)
	s.mu.Lock()
	s.settings.WorkspaceRoot = &base
	s.assets.Parsed = &inferyard.AssetScan{
		Definition: inferyard.AssetScanDefinition,
		Models:     []inferyard.ScannedModel{{Path: safeGGUF, Name: "safe", Format: "gguf", Available: true}, {Path: evidenceDir, Name: "run-evidence", Format: "directory", Available: true}},
	}
	s.mu.Unlock()

	for _, tc := range []struct {
		label string
		set   func()
	}{
		{"downloading", func() { s.downloads = []*downloadEntry{{Task: DownloadTask{TaskId: "dl-1", State: "downloading"}}} }},
		{"running engine", func() { s.downloads = nil; s.engine = &engineEntry{state: EngineState{State: "running"}} }},
		{"active run", func() { s.engine = nil; s.runs = []*runEntry{{Task: RunTask{TaskId: "run-1", State: "running"}}} }},
	} {
		s.mu.Lock()
		tc.set()
		s.mu.Unlock()
		if err := s.DeleteManagedAsset("model", "safe.gguf"); err == nil || err.Code != "conflict" || err.Details["reason"] != "workspace_busy" {
			t.Fatalf("%s: expected workspace_busy conflict, got %+v", tc.label, err)
		}
	}
	s.mu.Lock()
	s.runs = nil
	s.mu.Unlock()
	if err := s.DeleteManagedAsset("model", "run-evidence"); err == nil || err.Code != "asset_not_deletable" {
		t.Fatalf("expected asset_not_deletable for sealed evidence marker, got %+v", err)
	}
	mustExist(t, filepath.Join(evidenceDir, "manifest.json"))

	overlapModel := filepath.Join(resultsRoot, "nested-model")
	mustMkdir(t, overlapModel)
	raw, _ := json.Marshal(inferyard.AssetScan{
		Definition: inferyard.AssetScanDefinition,
		Models:     []inferyard.ScannedModel{{Path: overlapModel, Name: "nested-model", Format: "directory", Available: true}},
		Engines:    []inferyard.ScannedEngine{},
	})
	s.mu.Lock()
	s.settings.ExtraModelsRoots, s.assets.Parsed, s.assets.Snapshot = []string{resultsRoot}, nil, raw
	s.mu.Unlock()
	if err := s.DeleteManagedAsset("model", "nested-model"); err == nil || err.Code != "asset_not_deletable" {
		t.Fatalf("expected asset_not_deletable for ResultsRoot overlap, got %+v", err)
	}
}

func TestDeleteManagedAssetInternalAndEscapingSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlinks not used on Windows test fixture")
	}
	_, base := isolatedHomeAndBase(t)
	ws, modelsRoot := filepath.Join(base, "ws"), filepath.Join(base, "models")
	outsideSecret := filepath.Join(base, "outside-secret.txt")
	mustMkdir(t, modelsRoot)
	mustWriteFile(t, outsideSecret, []byte("keep"), 0o644)

	safeEngineDir := filepath.Join(ws, "engines", "llama-safe")
	safeBin := filepath.Join(safeEngineDir, "bin", "llama-server")
	mustWriteFile(t, safeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	mustWriteFile(t, filepath.Join(safeEngineDir, "bin", "libfoo.0.dylib"), []byte("lib"), 0o644)
	mustWriteFile(t, filepath.Join(safeEngineDir, "engine-prepare.json"), []byte(`{"out":"`+filepath.ToSlash(safeEngineDir)+`"}`), 0o644)
	must(t, os.Symlink("libfoo.0.dylib", filepath.Join(safeEngineDir, "bin", "libfoo.dylib")))

	escapeEngineDir := filepath.Join(ws, "engines", "llama-escape")
	escapeBin := filepath.Join(escapeEngineDir, "bin", "llama-server")
	mustWriteFile(t, escapeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	mustWriteFile(t, filepath.Join(escapeEngineDir, "engine-prepare.json"), []byte(`{"out":"`+filepath.ToSlash(escapeEngineDir)+`"}`), 0o644)
	must(t, os.Symlink(outsideSecret, filepath.Join(escapeEngineDir, "bin", "escape.dylib")))

	t.Cleanup(SetTestScanAssets(func(_ context.Context, _ platforms.ScanAssetsOptions) (*platforms.AssetScanExecution, error) {
		engines := []inferyard.ScannedEngine{}
		for _, bin := range []string{safeBin, escapeBin} {
			if info, err := os.Stat(bin); err == nil {
				engines = append(engines, inferyard.ScannedEngine{Path: bin, ModifiedNs: info.ModTime().UnixNano()})
			}
		}
		return mockAssetScanExecution(nil, engines), nil
	}))
	s := testService(t, assetTestExec)
	s.mu.Lock()
	s.settings.WorkspaceRoot, s.settings.ExtraModelsRoots = &ws, []string{modelsRoot}
	s.mu.Unlock()

	var safeName, escapeName string
	for _, eng := range s.Registry().Engines {
		switch eng.Path {
		case safeBin:
			safeName = eng.Name
		case escapeBin:
			escapeName = eng.Name
		}
	}
	if safeName == "" || escapeName == "" || safeName == escapeName {
		t.Fatalf("expected distinct scanned engines, got %+v", s.Registry().Engines)
	}
	mustAPI(t, s.DeleteManagedAsset("engine", safeName))
	mustNotExist(t, safeEngineDir)
	wait(t, func() bool { return !s.Registry().Refreshing })
	if err := s.DeleteManagedAsset("engine", escapeName); err == nil || err.Code != "asset_not_deletable" {
		t.Fatalf("expected asset_not_deletable for escaping symlink, got %+v", err)
	}
	mustExist(t, escapeEngineDir)
	mustExist(t, outsideSecret)
}
