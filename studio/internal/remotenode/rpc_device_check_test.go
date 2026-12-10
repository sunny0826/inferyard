package remotenode

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/studio/internal/remote"
)

func writeDeviceCheckTestGGUF(t *testing.T, path, name string) {
	t.Helper()
	kvs := map[string]any{
		"general.name":            name,
		"general.architecture":    "llama",
		"llama.context_length":    uint32(4096),
		"tokenizer.chat_template": "{{ messages }}",
	}
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(8))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(kvs)))
	writeStr := func(s string) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(s)))
		buf.WriteString(s)
	}
	for k, v := range kvs {
		writeStr(k)
		switch val := v.(type) {
		case string:
			_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
			writeStr(val)
		case uint32:
			_ = binary.Write(&buf, binary.LittleEndian, uint32(4))
			_ = binary.Write(&buf, binary.LittleEndian, val)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func callDeviceCheckRPC(t *testing.T, peer remote.ControlV2Peer, params any) map[string]any {
	t.Helper()
	var out map[string]any
	if err := peer.Call(context.Background(), remote.MethodNodeDeviceCheck, params, &out); err != nil {
		t.Fatalf("node.device_check failed: %v", err)
	}
	return out
}

func TestDeviceCheckNativeEmptyModelsRootsWithoutPython(t *testing.T) {
	t.Setenv("PATH", "")
	h, _, peer := startNativeAgentForTest(t, "")

	dev := callDeviceCheckRPC(t, peer, map[string]any{"models_roots": []string{}})
	if dev["kind"] != platforms.PreflightKind {
		t.Fatalf("expected kind=%q, got %v", platforms.PreflightKind, dev["kind"])
	}
	hw, ok := dev["hardware"].(map[string]any)
	if !ok {
		t.Fatalf("expected hardware object, got %T", dev["hardware"])
	}
	if _, hasModelsDisk := hw["models_disk_path"]; hasModelsDisk {
		t.Fatalf("expected models_disk_path omitted for models_roots=[], got %v", hw["models_disk_path"])
	}
	wantWorkspace := resolvePathLikePython(filepath.Join(h.stateDir, "workspace"))
	if gotDisk, _ := hw["disk_path"].(string); resolvePathLikePython(gotDisk) != wantWorkspace {
		t.Fatalf("expected hardware.disk_path=%q, got %q", wantWorkspace, gotDisk)
	}
	if models, ok := dev["models"].([]any); !ok || len(models) != 0 {
		t.Fatalf("expected empty models list, got %#v", dev["models"])
	}
}

func TestDeviceCheckNativeDefaultModelsRootsWithoutPython(t *testing.T) {
	t.Setenv("PATH", "")
	_, _, peer := startNativeAgentForTest(t, "")

	// Default omitted models_roots returns blocked (exit 2) payload cleanly without Python.
	defDev := callDeviceCheckRPC(t, peer, map[string]any{})
	if defDev["kind"] != platforms.PreflightKind {
		t.Fatalf("expected default kind=%q, got %v", platforms.PreflightKind, defDev["kind"])
	}
	rec, _ := defDev["recommendation"].(map[string]any)
	if rec["status"] != "blocked" || rec["reason"] != "no_local_model" {
		t.Fatalf("expected blocked/no_local_model for empty default workspace, got %+v", rec)
	}
	defHW, _ := defDev["hardware"].(map[string]any)
	if gotModelsDisk, _ := defHW["models_disk_path"].(string); gotModelsDisk == "" {
		t.Fatalf("expected models_disk_path populated for default models_roots, got %+v", defHW)
	}
}

func TestDeviceCheckNativeExplicitAndRelativeModelsRootsWithoutPython(t *testing.T) {
	t.Setenv("PATH", "")
	cwdDir := t.TempDir()
	writeDeviceCheckTestGGUF(t, filepath.Join(cwdDir, "rel-models", "rel.gguf"), "Rel Model")
	absDir := filepath.Join(t.TempDir(), "abs-models")
	writeDeviceCheckTestGGUF(t, filepath.Join(absDir, "abs.gguf"), "Abs Model")
	t.Chdir(cwdDir)

	_, _, peer := startNativeAgentForTest(t, "")

	relDev := callDeviceCheckRPC(t, peer, map[string]any{"models_roots": []string{"rel-models"}})
	relModels, _ := relDev["models"].([]any)
	if len(relModels) != 1 {
		t.Fatalf("expected 1 model from cwd-relative models_roots, got %+v", relDev["models"])
	}
	relEntry, _ := relModels[0].(map[string]any)
	if relEntry["name"] != "Rel Model" || relEntry["status"] != "available" {
		t.Fatalf("unexpected relative model entry: %+v", relEntry)
	}

	absDev := callDeviceCheckRPC(t, peer, map[string]any{"models_roots": []string{absDir}})
	absModels, _ := absDev["models"].([]any)
	if len(absModels) != 1 {
		t.Fatalf("expected 1 model from explicit models_roots, got %+v", absDev["models"])
	}
	absEntry, _ := absModels[0].(map[string]any)
	if absEntry["name"] != "Abs Model" || absEntry["status"] != "available" {
		t.Fatalf("unexpected explicit model entry: %+v", absEntry)
	}
}

func TestDeviceCheckNativeModelPathWithoutPython(t *testing.T) {
	t.Setenv("PATH", "")
	modelFile := filepath.Join(t.TempDir(), "direct.gguf")
	writeDeviceCheckTestGGUF(t, modelFile, "Direct Model")

	_, _, peer := startNativeAgentForTest(t, "")
	dev := callDeviceCheckRPC(t, peer, map[string]any{"model_path": modelFile})
	if dev["kind"] != platforms.PreflightKind {
		t.Fatalf("expected kind=%q, got %v", platforms.PreflightKind, dev["kind"])
	}
	models, _ := dev["models"].([]any)
	if len(models) != 1 {
		t.Fatalf("expected 1 model for model_path, got %+v", dev["models"])
	}
	entry, _ := models[0].(map[string]any)
	if entry["name"] != "Direct Model" || entry["status"] != "available" {
		t.Fatalf("unexpected model_path entry: %+v", entry)
	}
	gotPath, _ := entry["path"].(string)
	if resolvePathLikePython(gotPath) != resolvePathLikePython(modelFile) {
		t.Fatalf("expected resolved model path %q, got %q", resolvePathLikePython(modelFile), gotPath)
	}
}

func TestDeviceCheckNativeCancelAndInvalidParams(t *testing.T) {
	t.Setenv("PATH", "")
	_, agent, peer := startNativeAgentForTest(t, "")

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, rpcErr := agent.handleDeviceCheck(cancelledCtx, json.RawMessage(`{"models_roots":[]}`)); rpcErr == nil || rpcErr.Code != "cancelled" {
		t.Fatalf("expected cancelled RPCError, got %+v", rpcErr)
	}

	if _, rpcErr := agent.handleDeviceCheck(context.Background(), json.RawMessage(`{invalid`)); rpcErr == nil || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for malformed JSON, got %+v", rpcErr)
	}

	for _, tc := range []struct {
		name   string
		params any
	}{
		{name: "array params", params: []any{}},
		{name: "non-string model_path", params: map[string]any{"model_path": 123}},
		{name: "non-list models_roots", params: map[string]any{"models_roots": "bad"}},
	} {
		var out map[string]any
		var rpcErr *remote.RPCError
		err := peer.Call(context.Background(), remote.MethodNodeDeviceCheck, tc.params, &out)
		if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
			t.Fatalf("%s: expected invalid_params, got %v", tc.name, err)
		}
	}
}

func TestDeviceCheckExecutionErrorMapping(t *testing.T) {
	errCases := []struct {
		name     string
		execRes  *platforms.DeviceCheckExecution
		err      error
		wantCode string
	}{
		{
			name:     "wrapped ContractError",
			err:      fmt.Errorf("wrap: %w", &evidence.ContractError{Field: "model_path", Reason: "invalid"}),
			wantCode: "invalid_params",
		},
		{
			name:     "io error",
			err:      errors.New("disk read failed"),
			wantCode: "operation_failed",
		},
		{
			name:     "invalid_input limitation",
			execRes:  &platforms.DeviceCheckExecution{ExitCode: 2, Limitations: []string{"invalid_input"}},
			wantCode: "invalid_params",
		},
		{
			name:     "exit 4",
			execRes:  &platforms.DeviceCheckExecution{ExitCode: 4, Details: map[string]any{"kind": platforms.PreflightKind}},
			wantCode: "operation_failed",
		},
		{
			name:     "nil details",
			execRes:  &platforms.DeviceCheckExecution{ExitCode: 0},
			wantCode: "operation_failed",
		},
	}
	for _, tc := range errCases {
		if _, rpcErr := deviceCheckExecutionToRPC(tc.execRes, tc.err); rpcErr == nil || rpcErr.Code != tc.wantCode {
			t.Fatalf("%s: expected %q, got %+v", tc.name, tc.wantCode, rpcErr)
		}
	}

	res, rpcErr := deviceCheckExecutionToRPC(&platforms.DeviceCheckExecution{
		ExitCode: 2,
		Details:  map[string]any{"b": 2, "a": 1},
	}, nil)
	if rpcErr != nil {
		t.Fatalf("expected exit 2 with Details to succeed, got %+v", rpcErr)
	}
	raw, ok := res.(json.RawMessage)
	if !ok || string(raw) != `{"a":1,"b":2}` {
		t.Fatalf("expected compact canonical json.RawMessage, got %T (%q)", res, string(raw))
	}
}
