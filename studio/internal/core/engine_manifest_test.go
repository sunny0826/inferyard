package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func readManifestFileForTest(t *testing.T, enginesRoot string) enginesManifestFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(enginesRoot, enginesManifestFilename))
	if err != nil {
		t.Fatalf("read %s: %v", enginesManifestFilename, err)
	}
	var doc enginesManifestFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal %s: %v", enginesManifestFilename, err)
	}
	return doc
}

func TestEngineManifestRoundTripAndLegacySync(t *testing.T) {
	enginesRoot := filepath.Join(t.TempDir(), "engines")
	engineDir := filepath.Join(enginesRoot, "mlx-lm-0.32.2")
	want := managedEngineReceipt{
		Definition:  managedEngineDefinition,
		Family:      "mlx-lm",
		Version:     "0.32.2",
		ReleaseID:   "mlx-lm-0.32.2",
		BuildID:     "darwin-arm64-venv",
		InstallMode: managedEngineVenvInstallMode,
		SourceURL:   "https://user:secret@example.com/wheels/mlx_lm-0.32.2.whl?token=abc#frag",
		InstalledAt: "2026-12-08T10:00:00Z",
	}
	mustAPI(t, writeManagedEngineReceipt(engineDir, want))

	manifestPath := filepath.Join(enginesRoot, enginesManifestFilename)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(manifestPath)
		must(t, err)
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("manifest perm = %o, want 0600", info.Mode().Perm())
		}
	}

	doc := readManifestFileForTest(t, enginesRoot)
	if doc.Definition != enginesManifestDefinition || strings.TrimSpace(doc.UpdatedAt) == "" {
		t.Fatalf("unexpected manifest header: %+v", doc)
	}
	entry, ok := doc.Engines["mlx-lm-0.32.2"]
	if !ok {
		t.Fatalf("missing manifest entry: %+v", doc.Engines)
	}
	wantSanitizedURL := "https://example.com/wheels/mlx_lm-0.32.2.whl"
	if entry.SourceURL != wantSanitizedURL || entry.Family != "mlx-lm" || entry.Version != "0.32.2" {
		t.Fatalf("unexpected manifest entry: %+v", entry)
	}

	legacyRaw, err := os.ReadFile(filepath.Join(engineDir, managedEngineReceiptName))
	must(t, err)
	if strings.Contains(string(legacyRaw), "secret") || strings.Contains(string(legacyRaw), "token=abc") || strings.Contains(string(legacyRaw), "#frag") {
		t.Fatalf("legacy receipt leaked sensitive URL parts: %s", legacyRaw)
	}

	// Removing legacy receipt still resolves cleanly from engines.manifest.json.
	must(t, os.Remove(filepath.Join(engineDir, managedEngineReceiptName)))
	got, ok := readManagedEngineReceipt(engineDir)
	if !ok || got.Family != "mlx-lm" || got.Version != "0.32.2" || got.SourceURL != wantSanitizedURL {
		t.Fatalf("readManagedEngineReceipt from manifest failed: ok=%v got=%+v", ok, got)
	}

	// Manifest entry takes priority while missing fields merge from legacy receipt.
	mustWriteJSON(t, filepath.Join(engineDir, managedEngineReceiptName), managedEngineReceipt{
		Definition: managedEngineDefinition, Family: "mlx-lm", Version: "0.31.0",
		ReleaseID: "rel-legacy", BuildID: "build-legacy", InstallMode: managedEngineVenvInstallMode,
		SourceURL: "https://u:p@example.com/legacy.whl?sig=1#top", InstalledAt: "2026-12-01T00:00:00Z",
	}, 0o600)
	must(t, upsertEngineManifestEntry(engineDir, managedEngineReceipt{
		Family: "mlx-lm", Version: "0.32.2", InstallMode: managedEngineVenvInstallMode,
	}))
	merged, ok := readManagedEngineReceipt(engineDir)
	if !ok || merged.Version != "0.32.2" || merged.ReleaseID != "rel-legacy" || merged.BuildID != "build-legacy" ||
		merged.SourceURL != "https://example.com/legacy.whl" || merged.InstalledAt != "2026-12-01T00:00:00Z" {
		t.Fatalf("unexpected merged receipt: ok=%v got=%+v", ok, merged)
	}
}

func TestSanitizeReceiptSourceURL(t *testing.T) {
	cases := []struct {
		raw, want string
	}{
		{"", ""},
		{"   ", ""},
		{"https://user:secret@host/path?token=abc#frag", "https://host/path"},
		{"https://token@example.com:8443/a/b.tar.gz?sig=1&exp=2#sec", "https://example.com:8443/a/b.tar.gz"},
		{"http://user:pass@[::1]:8080/dl/bin?k=v#h", "http://[::1]:8080/dl/bin"},
		{"https://host/path?", "https://host/path"},
		{"file:///tmp/engine.tar.gz", "file:///tmp/engine.tar.gz"},
	}
	for _, tc := range cases {
		if got := sanitizeReceiptSourceURL(tc.raw); got != tc.want {
			t.Fatalf("sanitizeReceiptSourceURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestLegacyReadOnlyBackwardCompatibilityWithoutManifest(t *testing.T) {
	enginesRoot := filepath.Join(t.TempDir(), "engines")

	// 1. ONLY .inferyard-managed-engine.json
	managedOnlyDir := filepath.Join(enginesRoot, "legacy-managed")
	mustWriteJSON(t, filepath.Join(managedOnlyDir, managedEngineReceiptName), managedEngineReceipt{
		Definition: managedEngineDefinition, Family: "vllm", Version: "0.8.4",
		InstallMode: managedEngineVenvInstallMode, SourceURL: "https://u:p@example.com/vllm.whl?tok=1#f",
		InstalledAt: "2026-11-01T00:00:00Z",
	}, 0o600)
	if r, ok := readManagedEngineReceipt(managedOnlyDir); !ok || r.Family != "vllm" || r.Version != "0.8.4" ||
		r.InstallMode != managedEngineVenvInstallMode || r.SourceURL != "https://example.com/vllm.whl" {
		t.Fatalf("legacy .inferyard-managed-engine.json fallback failed: ok=%v r=%+v", ok, r)
	}

	// 2. ONLY engine-prepare.json
	prepareOnlyDir := filepath.Join(enginesRoot, "legacy-prepare")
	mustWriteJSON(t, filepath.Join(prepareOnlyDir, "engine-prepare.json"), map[string]any{
		"source_url":   "https://u:p@github.com/PrismML-Eng/llama.cpp/releases/download/prism-b10743-adfffbe/llama.tar.gz?token=xyz#top",
		"engine":       filepath.Join(prepareOnlyDir, "llama-server"),
		"retrieved_at": "2026-11-02T00:00:00Z",
	}, 0o600)
	if r, ok := readManagedEngineReceipt(prepareOnlyDir); !ok || r.Family != "llama-cpp" || r.Version != "prism-b10743-adfffbe" ||
		r.InstallMode != "binary" || strings.Contains(r.SourceURL, "token=xyz") || strings.Contains(r.SourceURL, "u:p@") {
		t.Fatalf("legacy engine-prepare.json fallback failed: ok=%v r=%+v", ok, r)
	}

	// 3. ONLY runtime-receipt.json
	runtimeOnlyDir := filepath.Join(enginesRoot, "legacy-runtime")
	mustWriteJSON(t, filepath.Join(runtimeOnlyDir, "runtime-receipt.json"), map[string]any{
		"kind": "community_runtime_receipt.v1", "mode": "cuda",
		"engine_release": "b8500", "engine_binary": "llama-server.exe",
	}, 0o600)
	if r, ok := readManagedEngineReceipt(runtimeOnlyDir); !ok || r.Family != "llama-cpp" || r.Version != "b8500" || r.InstallMode != "binary" {
		t.Fatalf("legacy runtime-receipt.json fallback failed: ok=%v r=%+v", ok, r)
	}

	// 4. ONLY installation.json (self-contained managed installation without receipt)
	installOnlyDir := filepath.Join(enginesRoot, "legacy-install")
	pyPath := managedEnginePython(filepath.Join(installOnlyDir, "venv"))
	mustWriteFile(t, pyPath, []byte("#!/bin/sh\n"), 0o755)
	writeTestInstallation(t, installOnlyDir, "mlx-lm", map[string]any{
		"version": "0.31.5", "executable": pyPath, "runtime_roots": []string{filepath.Join(installOnlyDir, "venv")},
	})
	if r, ok := readManagedEngineReceipt(installOnlyDir); !ok || r.Family != "mlx-lm" || r.Version != "0.31.5" || r.InstallMode != managedEngineVenvInstallMode {
		t.Fatalf("legacy installation.json fallback failed: ok=%v r=%+v", ok, r)
	}

	// External wrapper installation.json without receipt must NOT be misclassified as managed.
	extOnlyDir := filepath.Join(enginesRoot, "external-wrapper")
	writeTestInstallation(t, extOnlyDir, "llama-cpp", map[string]any{"executable": "/opt/homebrew/bin/llama-server"})
	if r, ok := readManagedEngineReceipt(extOnlyDir); ok {
		t.Fatalf("external installation.json must not be treated as managed: %+v", r)
	}

	// No engines.manifest.json should have been created by read-only fallback calls.
	mustNotExist(t, filepath.Join(enginesRoot, enginesManifestFilename))
}

func TestManagedEngineDeleteRemovesManifestEntryAndPreservesSiblings(t *testing.T) {
	_, workspace := isolatedHomeAndBase(t)
	s := testService(t, assetTestExec)
	enginesRoot := filepath.Join(workspace, "engines")

	dirA := filepath.Join(enginesRoot, "mlx-lm-0.31.0")
	createManagedPython(t, filepath.Join(dirA, "venv"))
	instA := writeTestInstallation(t, dirA, "mlx-lm", map[string]any{"executable": managedEnginePython(filepath.Join(dirA, "venv")), "environment": map[string]string{}})
	mustAPI(t, writeManagedEngineReceipt(dirA, managedEngineReceipt{
		Definition: managedEngineDefinition, Family: "mlx-lm", Version: "0.31.0", InstallMode: managedEngineVenvInstallMode,
	}))

	dirB := filepath.Join(enginesRoot, "mlx-lm-0.32.2")
	createManagedPython(t, filepath.Join(dirB, "venv"))
	instB := writeTestInstallation(t, dirB, "mlx-lm", map[string]any{"executable": managedEnginePython(filepath.Join(dirB, "venv")), "environment": map[string]string{}})
	mustAPI(t, writeManagedEngineReceipt(dirB, managedEngineReceipt{
		Definition: managedEngineDefinition, Family: "mlx-lm", Version: "0.32.2", InstallMode: managedEngineVenvInstallMode,
	}))

	configureTestService(s, workspace, "", instA, instB)
	var engA EngineAsset
	for _, eng := range s.Registry().Engines {
		if sameFileOrPath(eng.Path, instA) {
			engA = eng
			break
		}
	}
	if engA.Name == "" {
		t.Fatalf("missing engine A in registry: %+v", s.Registry().Engines)
	}
	info, apiErr := s.InspectDeleteAsset("engine", engA.Name)
	mustAPI(t, apiErr)
	mustAPI(t, s.DeleteManagedAssetVerified("engine", engA.Name, info.TargetPath, info.Fingerprint))
	mustNotExist(t, dirA)

	doc := readManifestFileForTest(t, enginesRoot)
	if _, exists := doc.Engines["mlx-lm-0.31.0"]; exists {
		t.Fatalf("deleted engine entry still present in manifest: %+v", doc.Engines)
	}
	if got, exists := doc.Engines["mlx-lm-0.32.2"]; !exists || got.Version != "0.32.2" {
		t.Fatalf("sibling engine entry missing or corrupted: %+v", doc.Engines)
	}

	// Idempotent remove on missing manifest or missing key returns nil.
	must(t, removeEngineManifestEntry(dirA))
	must(t, removeEngineManifestEntry(filepath.Join(t.TempDir(), "engines", "nonexistent")))
}

func TestBinaryReplaceCleanupUpdatesEngineManifest(t *testing.T) {
	_, workspace := isolatedHomeAndBase(t)
	s := testService(t, assetTestExec)
	configureTestService(s, workspace, "")
	enginesRoot := filepath.Join(workspace, "engines")

	oldDir := filepath.Join(enginesRoot, "llama-cpp-b8000")
	oldBin := filepath.Join(oldDir, "llama-server")
	mustWriteFile(t, oldBin, []byte("#!/bin/sh\n"), 0o755)
	mustAPI(t, writeManagedEngineReceipt(oldDir, managedBinaryReceipt("https://u:p@github.com/ggml-org/llama.cpp/releases/download/b8000/llama.tar.gz?tok=1#f")))

	newDir := filepath.Join(enginesRoot, "llama-cpp-b8500")
	newBin := filepath.Join(newDir, "llama-server")
	mustWriteFile(t, newBin, []byte("#!/bin/sh\n"), 0o755)
	mustAPI(t, writeManagedEngineReceipt(newDir, managedBinaryReceipt("https://u:p@github.com/ggml-org/llama.cpp/releases/download/b8500/llama.tar.gz?tok=2#f")))

	s.cleanupReplacedManagedBinaryEngine(&replacedEngineTarget{name: "llama-cpp-b8000", dir: oldDir, exePath: oldBin}, newDir)
	mustNotExist(t, oldDir)

	doc := readManifestFileForTest(t, enginesRoot)
	if _, exists := doc.Engines["llama-cpp-b8000"]; exists {
		t.Fatalf("replaced binary engine still present in manifest: %+v", doc.Engines)
	}
	gotNew, exists := doc.Engines["llama-cpp-b8500"]
	if !exists || gotNew.Version != "b8500" || gotNew.SourceURL != "https://github.com/ggml-org/llama.cpp/releases/download/b8500/llama.tar.gz" {
		t.Fatalf("new binary engine missing or unsanitized in manifest: exists=%v got=%+v", exists, gotNew)
	}
}

func TestEngineManifestConcurrentUpsertAndRemove(t *testing.T) {
	enginesRoot := filepath.Join(t.TempDir(), "engines")
	mustMkdir(t, enginesRoot)

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers*3)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			keepDir := filepath.Join(enginesRoot, fmt.Sprintf("keep-%02d", idx))
			dropDir := filepath.Join(enginesRoot, fmt.Sprintf("drop-%02d", idx))
			r := managedEngineReceipt{
				Family:      "llama-cpp",
				Version:     fmt.Sprintf("b%d", 8000+idx),
				InstallMode: "binary",
				SourceURL:   fmt.Sprintf("https://u:p@example.com/r/b%d?tok=%d#h", 8000+idx, idx),
			}
			if err := upsertEngineManifestEntry(keepDir, r); err != nil {
				errs <- err
				return
			}
			if err := upsertEngineManifestEntry(dropDir, r); err != nil {
				errs <- err
				return
			}
			if _, ok := readEngineManifestEntry(keepDir); !ok {
				errs <- fmt.Errorf("missing keep-%02d immediately after upsert", idx)
				return
			}
			if err := removeEngineManifestEntry(dropDir); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent manifest error: %v", err)
	}

	doc := readManifestFileForTest(t, enginesRoot)
	if len(doc.Engines) != workers {
		t.Fatalf("manifest entry count = %d, want %d (%+v)", len(doc.Engines), workers, doc.Engines)
	}
	for i := range workers {
		key := fmt.Sprintf("keep-%02d", i)
		entry, ok := doc.Engines[key]
		if !ok || entry.Version != fmt.Sprintf("b%d", 8000+i) || strings.Contains(entry.SourceURL, "tok=") {
			t.Fatalf("unexpected entry %s: ok=%v entry=%+v", key, ok, entry)
		}
	}
}
