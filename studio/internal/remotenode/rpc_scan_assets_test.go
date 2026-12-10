package remotenode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/studio/internal/remote"
)

func callAssetsScanRPC(t *testing.T, peer remote.ControlV2Peer, params any) map[string]any {
	t.Helper()
	var out map[string]any
	if err := peer.Call(context.Background(), remote.MethodNodeAssetsScan, params, &out); err != nil {
		t.Fatalf("node.assets_scan failed: %v", err)
	}
	return out
}

func writeAssetsScanTestEngine(t *testing.T, engDir string, withPrepareReceipt bool) {
	t.Helper()
	binDir := filepath.Join(engDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "llama-server"
	if runtime.GOOS == "windows" {
		binName = "llama-server.exe"
	}
	if err := os.WriteFile(filepath.Join(binDir, binName), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if withPrepareReceipt {
		receipt := `{"family":"llama-cpp","engine":"bin/` + binName + `"}`
		if err := os.WriteFile(filepath.Join(engDir, "engine-prepare.json"), []byte(receipt), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func findScannedItemByBase(items []any, base string) map[string]any {
	for _, raw := range items {
		m, _ := raw.(map[string]any)
		if p, _ := m["path"].(string); filepath.Base(p) == base {
			return m
		}
	}
	return nil
}

func findScannedItemWithin(items []any, dir string) map[string]any {
	wantDir := resolvePathLikePython(dir)
	for _, raw := range items {
		m, _ := raw.(map[string]any)
		if p, _ := m["path"].(string); isPathStrictlyWithin(resolvePathLikePython(p), wantDir) {
			return m
		}
	}
	return nil
}

type assetsScanFixtures struct {
	managedModelDir string
	extModelDir     string
	managedEngDir   string
	unmanagedEngDir string
	customEngDir    string
}

func setupAssetsScanMetaFixtures(t *testing.T, ws string) assetsScanFixtures {
	t.Helper()
	f := assetsScanFixtures{
		managedModelDir: filepath.Join(ws, "models", "demo-pack"),
		extModelDir:     filepath.Join(t.TempDir(), "ext-models"),
		managedEngDir:   filepath.Join(ws, "engines", "llama-cpp-b9000"),
		unmanagedEngDir: filepath.Join(ws, "engines", "raw-llama"),
		customEngDir:    filepath.Join(t.TempDir(), "ext-engines", "llama-cpp-ext"),
	}
	writeDeviceCheckTestGGUF(t, filepath.Join(f.managedModelDir, "demo.gguf"), "Demo Pack GGUF")
	if err := os.WriteFile(filepath.Join(f.managedModelDir, "source.json"), []byte(`{"url":"https://example.invalid/demo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	writeDeviceCheckTestGGUF(t, filepath.Join(f.extModelDir, "ext.gguf"), "External GGUF")
	writeAssetsScanTestEngine(t, f.managedEngDir, true)
	writeAssetsScanTestEngine(t, f.unmanagedEngDir, false)
	writeAssetsScanTestEngine(t, f.customEngDir, true)
	return f
}

func assertScanWithoutMeta(t *testing.T, scan map[string]any) {
	t.Helper()
	if scan["definition"] != platforms.AssetScanDefinition {
		t.Fatalf("expected definition=%q, got %v", platforms.AssetScanDefinition, scan["definition"])
	}
	models, _ := scan["models"].([]any)
	demo := findScannedItemByBase(models, "demo.gguf")
	if demo == nil || demo["name"] != "Demo Pack GGUF" || demo["architecture"] != "llama" {
		t.Fatalf("unexpected demo GGUF without meta: %+v", demo)
	}
	if _, hasDel := demo["deletable"]; hasDel {
		t.Fatalf("expected no deletable annotation when include_engine_meta=false, got %+v", demo)
	}
	engines, _ := scan["engines"].([]any)
	if len(engines) != 3 {
		t.Fatalf("expected 3 engines without meta, got %d (%+v)", len(engines), engines)
	}
	firstEng, _ := engines[0].(map[string]any)
	if _, hasManaged := firstEng["managed"]; hasManaged {
		t.Fatalf("expected no managed field when include_engine_meta=false, got %+v", firstEng)
	}
}

func assertModelMetaFlags(t *testing.T, label string, item map[string]any, wantDeletable bool, wantDeletePath string) {
	t.Helper()
	if item == nil {
		t.Fatalf("%s: expected scanned model entry, got nil", label)
	}
	if item["deletable"] != wantDeletable {
		t.Fatalf("%s: expected deletable=%v, got %+v", label, wantDeletable, item)
	}
	if wantDeletePath == "" && item["delete_path"] != nil {
		t.Fatalf("%s: expected no delete_path, got %+v", label, item)
	}
	if wantDeletePath != "" && item["delete_path"] != wantDeletePath {
		t.Fatalf("%s: expected delete_path=%q, got %+v", label, wantDeletePath, item)
	}
}

func assertEngineMetaFlags(t *testing.T, label string, item map[string]any, wantManaged, wantDeletable bool, wantDeletePath string) {
	t.Helper()
	if item == nil {
		t.Fatalf("%s: expected scanned engine entry, got nil", label)
	}
	if item["managed"] != wantManaged || item["deletable"] != wantDeletable {
		t.Fatalf("%s: expected managed=%v deletable=%v, got %+v", label, wantManaged, wantDeletable, item)
	}
	if wantDeletePath != "" && item["delete_path"] != wantDeletePath {
		t.Fatalf("%s: expected delete_path=%q, got %+v", label, wantDeletePath, item)
	}
}

func assertScanWithMeta(t *testing.T, scan map[string]any, f assetsScanFixtures) {
	t.Helper()
	models, _ := scan["models"].([]any)
	assertModelMetaFlags(t, "managed model", findScannedItemByBase(models, "demo.gguf"), true, resolvePathLikePython(f.managedModelDir))
	assertModelMetaFlags(t, "external model", findScannedItemByBase(models, "ext.gguf"), false, "")

	engines, _ := scan["engines"].([]any)
	managedEng := findScannedItemWithin(engines, f.managedEngDir)
	assertEngineMetaFlags(t, "managed engine", managedEng, true, true, resolvePathLikePython(f.managedEngDir))
	if managedEng["family"] != "llama-cpp" {
		t.Fatalf("expected managed engine family=llama-cpp, got %+v", managedEng)
	}
	assertEngineMetaFlags(t, "unmanaged engine", findScannedItemWithin(engines, f.unmanagedEngDir), false, false, "")
	assertEngineMetaFlags(t, "external engine", findScannedItemWithin(engines, f.customEngDir), true, false, "")
}

func TestAssetsScanNativeGGUFAndEngineMetaWithoutPython(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("INFERYARD_PYTHON", "")
	h, _, peer := startNativeAgentForTest(t, "")
	ws := filepath.Join(h.stateDir, "workspace")
	f := setupAssetsScanMetaFixtures(t, ws)

	baseParams := map[string]any{
		"models_roots": []string{filepath.Join(ws, "models"), f.extModelDir},
		"engine_roots": []string{filepath.Join(ws, "engines"), filepath.Dir(f.customEngDir)},
	}
	baseParams["include_engine_meta"] = false
	assertScanWithoutMeta(t, callAssetsScanRPC(t, peer, baseParams))

	baseParams["include_engine_meta"] = true
	assertScanWithMeta(t, callAssetsScanRPC(t, peer, baseParams), f)
}

func TestAssetsScanNativeWorkspaceDefaultAndRelativeRootsWithoutPython(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("INFERYARD_PYTHON", "")
	h, _, peer := startNativeAgentForTest(t, "")

	ws := filepath.Join(h.stateDir, "workspace")
	writeDeviceCheckTestGGUF(t, filepath.Join(ws, "models", "ws.gguf"), "Workspace GGUF")
	writeAssetsScanTestEngine(t, filepath.Join(ws, "engines", "ws-llama"), true)

	defScan := callAssetsScanRPC(t, peer, map[string]any{})
	defModels, _ := defScan["models"].([]any)
	defEngines, _ := defScan["engines"].([]any)
	if findScannedItemByBase(defModels, "ws.gguf") == nil || len(defEngines) != 1 {
		t.Fatalf("expected default workspace model and engine, got models=%+v engines=%+v", defModels, defEngines)
	}

	cwdDir := t.TempDir()
	writeDeviceCheckTestGGUF(t, filepath.Join(cwdDir, "rel-models", "rel.gguf"), "Relative GGUF")
	writeAssetsScanTestEngine(t, filepath.Join(cwdDir, "rel-engines", "rel-llama"), false)
	t.Chdir(cwdDir)

	relScan := callAssetsScanRPC(t, peer, map[string]any{
		"models_roots": []string{"rel-models"},
		"engine_roots": []string{"rel-engines"},
	})
	relModels, _ := relScan["models"].([]any)
	relEngines, _ := relScan["engines"].([]any)
	if len(relModels) != 1 || findScannedItemByBase(relModels, "rel.gguf") == nil || len(relEngines) != 1 {
		t.Fatalf("expected cwd-relative model and engine, got models=%+v engines=%+v", relModels, relEngines)
	}

	emptyScan := callAssetsScanRPC(t, peer, map[string]any{
		"models_roots": []string{},
		"engine_roots": []string{},
	})
	if m, ok := emptyScan["models"].([]any); !ok || len(m) != 0 {
		t.Fatalf("expected empty models list, got %#v", emptyScan["models"])
	}
	if e, ok := emptyScan["engines"].([]any); !ok || len(e) != 0 {
		t.Fatalf("expected empty engines list, got %#v", emptyScan["engines"])
	}
}

func TestAssetsScanNativeCancelNonDirAndInvalidParams(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("INFERYARD_PYTHON", "")
	_, agent, peer := startNativeAgentForTest(t, "")

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, rpcErr := agent.handleAssetsScan(cancelledCtx, json.RawMessage(`{"models_roots":[],"engine_roots":[]}`)); rpcErr == nil || rpcErr.Code != "cancelled" {
		t.Fatalf("expected cancelled RPCError, got %+v", rpcErr)
	}
	if _, rpcErr := agent.handleAssetsScan(nil, json.RawMessage(`{"models_roots":[],"engine_roots":[]}`)); rpcErr != nil {
		t.Fatalf("expected nil context to fall back to Background, got %+v", rpcErr)
	}

	notADir := filepath.Join(t.TempDir(), "plain-file")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		params   any
		wantCode string
	}{
		{name: "non-dir models_roots", params: map[string]any{"models_roots": []string{notADir}, "engine_roots": []string{}}, wantCode: "operation_failed"},
		{name: "non-dir engine_roots", params: map[string]any{"models_roots": []string{}, "engine_roots": []string{notADir}}, wantCode: "operation_failed"},
		{name: "array params", params: []any{}, wantCode: "invalid_params"},
		{name: "non-list models_roots", params: map[string]any{"models_roots": "bad"}, wantCode: "invalid_params"},
		{name: "non-string models_roots item", params: map[string]any{"models_roots": []any{123}}, wantCode: "invalid_params"},
		{name: "non-list engine_roots", params: map[string]any{"engine_roots": 42}, wantCode: "invalid_params"},
		{name: "non-string engine_roots item", params: map[string]any{"engine_roots": []any{true}}, wantCode: "invalid_params"},
	} {
		var out map[string]any
		var rpcErr *remote.RPCError
		err := peer.Call(context.Background(), remote.MethodNodeAssetsScan, tc.params, &out)
		if !errors.As(err, &rpcErr) || rpcErr.Code != tc.wantCode {
			t.Fatalf("%s: expected %q, got %v", tc.name, tc.wantCode, err)
		}
	}
	if _, rpcErr := agent.handleAssetsScan(context.Background(), json.RawMessage(`{invalid`)); rpcErr == nil || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for malformed JSON, got %+v", rpcErr)
	}
}

func TestAssetsScanExecutionErrorMapping(t *testing.T) {
	errCases := []struct {
		name     string
		execRes  *platforms.AssetScanExecution
		err      error
		wantCode string
		wantSub  string
	}{
		{name: "canceled", err: context.Canceled, wantCode: "cancelled"},
		{name: "deadline exceeded", err: fmt.Errorf("wrap: %w", context.DeadlineExceeded), wantCode: "cancelled"},
		{name: "wrapped ContractError", err: fmt.Errorf("wrap: %w", &evidence.ContractError{Field: "models_roots", Reason: "invalid"}), wantCode: "invalid_params"},
		{name: "generic error", err: errors.New("scan boom"), wantCode: "operation_failed", wantSub: "scan boom"},
		{name: "nil result", execRes: nil, wantCode: "operation_failed"},
		{name: "invalid_input limitation", execRes: &platforms.AssetScanExecution{ExitCode: 2, Limitations: []string{"invalid_input"}}, wantCode: "invalid_params"},
		{name: "exit 4 io_error", execRes: &platforms.AssetScanExecution{ExitCode: 4, ErrReason: "io_error"}, wantCode: "operation_failed", wantSub: "io_error"},
		{name: "nil details", execRes: &platforms.AssetScanExecution{ExitCode: 0}, wantCode: "operation_failed"},
	}
	for _, tc := range errCases {
		_, rpcErr := assetsScanExecutionToRPC(tc.execRes, tc.err)
		if rpcErr == nil || rpcErr.Code != tc.wantCode {
			t.Fatalf("%s: expected %q, got %+v", tc.name, tc.wantCode, rpcErr)
		}
		if tc.wantSub != "" && !strings.Contains(rpcErr.Message, tc.wantSub) {
			t.Fatalf("%s: expected message containing %q, got %q", tc.name, tc.wantSub, rpcErr.Message)
		}
	}

	raw, rpcErr := assetsScanExecutionToRPC(&platforms.AssetScanExecution{
		ExitCode: 0,
		Details:  map[string]any{"b": 2, "a": 1},
	}, nil)
	if rpcErr != nil || string(raw) != `{"a":1,"b":2}` {
		t.Fatalf("expected compact canonical json.RawMessage, got raw=%q err=%+v", string(raw), rpcErr)
	}
}
