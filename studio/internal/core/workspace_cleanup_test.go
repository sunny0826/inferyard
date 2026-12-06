package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func initTestWorkspaceMarker(t *testing.T, ws string) {
	t.Helper()
	mustWriteFile(t, filepath.Join(ws, "preparation.json"), []byte(`{"kind":"community_init.v1","schema_version":3}`), 0o644)
}

func newCleanupSvc(t *testing.T, root, ws string, extraModels ...string) *Service {
	t.Helper()
	svc := newTestService(t, Options{SettingsPath: filepath.Join(root, "settings.json")})
	rawWS, _ := json.Marshal(ws)
	patch := map[string]json.RawMessage{"workspace_root": rawWS}
	if len(extraModels) > 0 {
		rawExtra, _ := json.Marshal(extraModels)
		patch["extra_models_roots"] = rawExtra
	}
	_, apiErr := svc.UpdateSettings(patch)
	mustAPI(t, apiErr)
	return svc
}

func TestCleanWorkspaceArtifactsRemovesArtifactsAndPreservesAssets(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	initTestWorkspaceMarker(t, ws)
	for _, rel := range []string{
		"bundles/zh-core.json", "preflight/device-1/device-preflight.json",
		"models/qwen/model.gguf", "engines/llama/llama-server",
		"candidates/zh-core-1/preparation.json", "bound/zh-core-1/config.toml",
		"results/run-1/inputs.json", "reports/summary-1/studio.json",
		"logs/context-speed-tasks/t1.json", "logs/other/keep.log", exclusivitySidecarName,
	} {
		mustWriteFile(t, filepath.Join(ws, filepath.FromSlash(rel)), []byte(`{}`), 0o644)
	}
	svc := newCleanupSvc(t, root, ws)
	svc.mu.Lock()
	svc.runs = []*runEntry{{Task: RunTask{TaskId: "done-1", State: "done"}}}
	svc.mu.Unlock()

	res, apiErr := svc.CleanWorkspaceArtifacts()
	mustAPI(t, apiErr)
	if len(res.Removed) != 6 {
		t.Fatalf("expected 6 removed entries, got %d: %v", len(res.Removed), res.Removed)
	}
	for _, rel := range []string{"candidates/zh-core-1", "bound/zh-core-1", "results/run-1", "reports/summary-1", "logs/context-speed-tasks", exclusivitySidecarName} {
		if _, err := os.Lstat(filepath.Join(ws, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed, err=%v", rel, err)
		}
	}
	for _, dir := range []string{"candidates", "bound", "results", "reports"} {
		if st, err := os.Lstat(filepath.Join(ws, dir)); err != nil || !st.IsDir() {
			t.Fatalf("expected empty %s dir preserved, err=%v", dir, err)
		}
	}
	for _, rel := range []string{"preparation.json", "bundles/zh-core.json", "preflight/device-1/device-preflight.json", "models/qwen/model.gguf", "engines/llama/llama-server", "logs/other/keep.log"} {
		if _, err := os.Lstat(filepath.Join(ws, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected %s preserved, err=%v", rel, err)
		}
	}
	if tasks := svc.RunTasks(); len(tasks) != 0 {
		t.Fatalf("expected terminal run tasks cleared, got %d", len(tasks))
	}
}

func TestCleanWorkspaceArtifactsRejectsUninitializedDirectory(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "plain-dir")
	keep := filepath.Join(ws, "results", "user-data", "keep.txt")
	mustWriteFile(t, keep, []byte("keep"), 0o644)
	svc := newCleanupSvc(t, root, ws)
	if _, err := svc.CleanWorkspaceArtifacts(); err == nil || err.Code != "settings_incomplete" {
		t.Fatalf("expected settings_incomplete, got %+v", err)
	}
	mustExist(t, keep)
}

func TestCleanWorkspaceArtifactsRejectsActiveRun(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	initTestWorkspaceMarker(t, ws)
	runDir := filepath.Join(ws, "results", "run-1")
	mustMkdir(t, runDir)
	svc := newCleanupSvc(t, root, ws)
	svc.mu.Lock()
	svc.runs = []*runEntry{{Task: RunTask{TaskId: "r1", State: "running"}}}
	svc.mu.Unlock()
	if _, err := svc.CleanWorkspaceArtifacts(); err == nil || err.Code != "run_active" {
		t.Fatalf("expected run_active, got %+v", err)
	}
	mustExist(t, runDir)
}

func TestCleanWorkspaceArtifactsRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	ws, outside := filepath.Join(root, "workspace"), filepath.Join(root, "outside")
	initTestWorkspaceMarker(t, ws)
	keep := filepath.Join(outside, "keep.txt")
	mustWriteFile(t, keep, []byte("keep"), 0o644)
	requireSymlink(t, outside, filepath.Join(ws, "results"))
	svc := newCleanupSvc(t, root, ws)
	if _, err := svc.CleanWorkspaceArtifacts(); err == nil {
		t.Fatal("expected error when results is a symlink")
	}
	mustExist(t, keep)
}

func TestCleanWorkspaceArtifactsRejectsProtectedOverlap(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	initTestWorkspaceMarker(t, ws)
	resultsDir := filepath.Join(ws, "results")
	model := filepath.Join(resultsDir, "model.gguf")
	mustWriteFile(t, model, []byte("weights"), 0o644)
	svc := newCleanupSvc(t, root, ws, resultsDir)
	if _, err := svc.CleanWorkspaceArtifacts(); err == nil {
		t.Fatal("expected error when results overlaps model root")
	}
	mustExist(t, model)
}

func TestCleanWorkspaceArtifactsRejectsRegisteredEngineOverlap(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	initTestWorkspaceMarker(t, ws)
	engineDir := filepath.Join(ws, "results", "custom-engine")
	exe := filepath.Join(engineDir, "server")
	mustWriteFile(t, exe, []byte("bin"), 0o755)
	instPath := filepath.Join(root, "installation.json")
	mustWriteJSON(t, instPath, map[string]any{"executable": exe, "working_directory": engineDir}, 0o644)
	svc := newTestService(t, Options{SettingsPath: filepath.Join(root, "settings.json")})
	configureTestService(svc, ws, "", instPath)
	if _, err := svc.CleanWorkspaceArtifacts(); err == nil {
		t.Fatal("expected error when results contains registered local engine")
	}
	mustExist(t, exe)
}
