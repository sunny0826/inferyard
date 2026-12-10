package remotenode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

func startNativeAgentForTest(t *testing.T, pythonExe string) (*pairedHubHarness, *Agent, remote.ControlV2Peer) {
	t.Helper()
	h := startPairedHubHarness(t)
	agent, err := NewAgent(AgentOptions{
		StateDir:         h.stateDir,
		InitialBackoff:   20 * time.Millisecond,
		PythonExecutable: pythonExe,
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	agentCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = agent.Run(agentCtx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitHubEvent(t, h.events, remote.HubEventPeerConnected)
	peer, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("expected connected Control v2 peer")
	}
	return h, agent, peer.(remote.ControlV2Peer)
}

func findRepoPython(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for range 8 {
		for _, rel := range []string{
			filepath.Join("cli", ".venv", "bin", "python"),
			filepath.Join("cli", ".venv", "Scripts", "python.exe"),
		} {
			cand := filepath.Join(dir, rel)
			if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
				return cand
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func TestNativeModelRootsGetSetAndValidationWithoutBridge(t *testing.T) {
	h, _, peer := startNativeAgentForTest(t, "")
	extraA := filepath.Join(t.TempDir(), "models-a")
	extraB := filepath.Join(t.TempDir(), "models-b")
	for _, dir := range []string{extraA, extraB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var got modelRootsResponse
	if err := peer.Call(context.Background(), remote.MethodNodeModelRootsGet, map[string]any{}, &got); err != nil {
		t.Fatalf("model_roots.get: %v", err)
	}
	wantPrimary := filepath.Join(h.stateDir, "workspace", "models")
	if got.PrimaryRoot != wantPrimary || got.WorkspaceRoot != filepath.Join(h.stateDir, "workspace") || len(got.ExtraRoots) != 0 {
		t.Fatalf("unexpected initial model_roots: %+v", got)
	}

	// Add extraA, then add primary (must be ignored) and extraA again (must deduplicate).
	if err := peer.Call(context.Background(), remote.MethodNodeModelRootsSet, map[string]any{
		"action": "add", "path": extraA,
	}, &got); err != nil {
		t.Fatalf("model_roots.set add extraA: %v", err)
	}
	wantA := resolvePathLikePython(extraA)
	if !slices.Equal(got.ExtraRoots, []string{wantA}) {
		t.Fatalf("expected extra_roots=[%q], got %v", wantA, got.ExtraRoots)
	}

	if err := os.MkdirAll(wantPrimary, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := peer.Call(context.Background(), remote.MethodNodeModelRootsSet, map[string]any{
		"action": "set", "extra_roots": []string{wantPrimary, extraB, extraA, extraB},
	}, &got); err != nil {
		t.Fatalf("model_roots.set set: %v", err)
	}
	wantB := resolvePathLikePython(extraB)
	if !slices.Equal(got.ExtraRoots, []string{wantB, wantA}) {
		t.Fatalf("expected deduped extra_roots=[%q %q], got %v", wantB, wantA, got.ExtraRoots)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(h.stateDir, modelRootsConfigFile))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 model_roots.json, err=%v mode=%v", err, info.Mode().Perm())
		}
	}

	// Remove even after directory deletion must succeed.
	if err := os.RemoveAll(extraB); err != nil {
		t.Fatal(err)
	}
	if err := peer.Call(context.Background(), remote.MethodNodeModelRootsSet, map[string]any{
		"action": "remove", "path": extraB,
	}, &got); err != nil {
		t.Fatalf("model_roots.set remove deleted dir: %v", err)
	}
	if !slices.Equal(got.ExtraRoots, []string{wantA}) {
		t.Fatalf("expected extra_roots=[%q] after remove, got %v", wantA, got.ExtraRoots)
	}

	// Reject relative path and nonexistent directory on add.
	var rpcErr *remote.RPCError
	err := peer.Call(context.Background(), remote.MethodNodeModelRootsSet, map[string]any{
		"action": "add", "path": "relative/dir",
	}, &got)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for relative path, got %v", err)
	}
	err = peer.Call(context.Background(), remote.MethodNodeModelRootsSet, map[string]any{
		"action": "add", "path": filepath.Join(t.TempDir(), "missing"),
	}, &got)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for nonexistent dir, got %v", err)
	}
}

func TestNativeReportListAndServiceLogsWithoutBridge(t *testing.T) {
	h, _, peer := startNativeAgentForTest(t, "")

	// 1. Empty report.list returns empty JSON array [].
	var repRes struct {
		Reports []reportListEntry `json:"reports"`
	}
	if err := peer.Call(context.Background(), remote.MethodReportList, map[string]any{}, &repRes); err != nil {
		t.Fatalf("empty report.list: %v", err)
	}
	if repRes.Reports == nil || len(repRes.Reports) != 0 {
		t.Fatalf("expected empty non-nil reports slice, got %#v", repRes.Reports)
	}

	// Write two valid studio.json reports and verify lexicographical order.
	validReport := func(runID string) []byte {
		return []byte(`{"schema_version":3,"kind":"studio-report.v1","runs":[{"source":{"run_id":"` + runID + `","path":"/private/fixture/` + runID + `"},"model":"m","threads":null,"diagnostic":false,"facets":{"bundle_label":"zh-core-v2 · 2.0.0-draft.1"},"profile":{"title":"m","engine":{"binary_path":null,"adapter":"local_openai_v1","backend":"metal"},"machine":{"cpu":"Apple M5 Pro","logical_cpus":15,"memory_total_bytes":68719476736}},"summary":{"completion_rate":{"numerator":1,"denominator":1,"excluded":0},"stop_reason":"completed"},"dashboard":{"quality":{"numerator":1,"denominator":1,"excluded":0,"complete":true,"reason":null},"categories":[{"id":"qa","label":"QA","rate":{"numerator":1,"denominator":1,"excluded":0}}],"latency":{"sample_count":1,"excluded":0,"min":190,"p50":190,"p95":null,"max":190},"sampled_peak_rss_bytes":5575409664,"sampled_peak_rss_reason":null,"sampled_minimum_available_bytes":42949672960,"minimum_available_reason":null,"throughput":{"requests_per_second":3.1,"requests_per_second_reason":null,"output_tokens_per_second":29.95,"output_tokens_per_second_reason":null,"goodput_per_second":null,"goodput_per_second_reason":"thresholds_not_preregistered"}},"requests":[{"case_id":"c1","category_label":"QA","state":"completed","quality":"pass","latency_ms":190}]}]}`)
	}
	for _, pair := range [][2]string{{"rep-b", "run-2"}, {"rep-a", "run-1"}} {
		dir := filepath.Join(h.stateDir, "reports", pair[0])
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "studio.json"), validReport(pair[1]), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := peer.Call(context.Background(), remote.MethodReportList, map[string]any{}, &repRes); err != nil {
		t.Fatalf("report.list with 2 reports: %v", err)
	}
	if len(repRes.Reports) != 2 || !slices.Equal(repRes.Reports[0].RunIDs, []string{"run-1"}) || !slices.Equal(repRes.Reports[1].RunIDs, []string{"run-2"}) {
		t.Fatalf("unexpected report.list order/contents: %+v", repRes.Reports)
	}
	// Corrupt studio.json fails closed with operation_failed.
	badDir := filepath.Join(h.stateDir, "reports", "rep-z-bad")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "studio.json"), []byte(`{"schema_version":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var badRPCErr *remote.RPCError
	if err := peer.Call(context.Background(), remote.MethodReportList, map[string]any{}, &repRes); !errors.As(err, &badRPCErr) || badRPCErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for corrupt studio.json, got %v", err)
	}
	_ = os.RemoveAll(badDir)

	// 2. service.logs reads bounded tail with CRLF normalization and max_lines.
	svcDir := filepath.Join(h.stateDir, "services", "svc-log-1")
	if err := os.MkdirAll(svcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(svcDir, "service.log")
	if err := os.WriteFile(logPath, []byte("line1\r\nline2\r\nline3\r\nline4\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	receipt := map[string]any{
		"service_id": "svc-log-1", "status": "stopped", "state": "stopped",
		"pid": 1, "start_ticks": 1, "port": 18080, "log_path": logPath,
	}
	rawRec, _ := json.Marshal(receipt)
	if err := os.WriteFile(filepath.Join(svcDir, "receipt.json"), rawRec, 0o600); err != nil {
		t.Fatal(err)
	}

	var logRes struct {
		ServiceID string `json:"service_id"`
		Logs      string `json:"logs"`
	}
	if err := peer.Call(context.Background(), remote.MethodServiceLogs, map[string]any{
		"service_id": "svc-log-1", "max_lines": 2,
	}, &logRes); err != nil {
		t.Fatalf("service.logs: %v", err)
	}
	if logRes.ServiceID != "svc-log-1" || logRes.Logs != "line3\nline4" {
		t.Fatalf("unexpected service.logs result: %+v", logRes)
	}

	var rpcErr *remote.RPCError
	err := peer.Call(context.Background(), remote.MethodServiceLogs, map[string]any{
		"service_id": "svc-missing",
	}, &logRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for missing service_id, got %v", err)
	}
}

func writeE2AAssetScanFixtures(t *testing.T, ws string) (string, string, string, string) {
	t.Helper()
	managedModelDir := filepath.Join(ws, "models", "demo-pack")
	extModelDir := filepath.Join(t.TempDir(), "ext-models")
	managedEngDir := filepath.Join(ws, "engines", "llama-cpp-demo")
	customEngDir := filepath.Join(t.TempDir(), "custom-engines", "llama-cpp-ext")
	for _, dir := range []string{managedModelDir, extModelDir, filepath.Join(managedEngDir, "bin"), filepath.Join(customEngDir, "bin")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(managedModelDir, "demo.gguf"), []byte("GGUF\x03\x00\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(managedModelDir, "source.json"), []byte(`{"url":"https://huggingface.co/demo/model"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extModelDir, "ext.gguf"), []byte("GGUF\x03\x00\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	binName := "llama-server"
	if runtime.GOOS == "windows" {
		binName = "llama-server.exe"
	}
	for _, engDir := range []string{managedEngDir, customEngDir} {
		if err := os.WriteFile(filepath.Join(engDir, "bin", binName), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(engDir, "engine-prepare.json"), []byte(`{"family":"llama-cpp","engine":"bin/`+binName+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return managedModelDir, extModelDir, managedEngDir, customEngDir
}

func assertE2AScannedModels(t *testing.T, rawModels any, managedModelDir string) {
	t.Helper()
	models, _ := rawModels.([]any)
	foundManaged, foundExt := false, false
	wantManagedUnit := resolvePathLikePython(managedModelDir)
	for _, raw := range models {
		m, _ := raw.(map[string]any)
		p, _ := m["path"].(string)
		switch filepath.Base(p) {
		case "demo.gguf":
			foundManaged = true
			if del, _ := m["deletable"].(bool); !del {
				t.Fatalf("expected workspace model deletable=true, got %+v", m)
			}
			if dp, _ := m["delete_path"].(string); dp != wantManagedUnit {
				t.Fatalf("expected delete_path=%q, got %q", wantManagedUnit, dp)
			}
		case "ext.gguf":
			foundExt = true
			if del, _ := m["deletable"].(bool); del {
				t.Fatalf("expected external model deletable=false, got %+v", m)
			}
		}
	}
	if !foundManaged || !foundExt {
		t.Fatalf("expected both managed (%v) and external (%v) models in scan: %+v", foundManaged, foundExt, models)
	}
}

func assertE2AScannedEngines(t *testing.T, rawEngines any, managedEngDir, customEngDir string) {
	t.Helper()
	engines, _ := rawEngines.([]any)
	foundManaged, foundCustom := false, false
	wantEngUnit := resolvePathLikePython(managedEngDir)
	resolvedManaged := resolvePathLikePython(managedEngDir)
	resolvedCustom := resolvePathLikePython(customEngDir)
	for _, raw := range engines {
		e, _ := raw.(map[string]any)
		p, _ := e["path"].(string)
		resolved := resolvePathLikePython(p)
		if isPathStrictlyWithin(resolved, resolvedManaged) {
			foundManaged = true
			if del, _ := e["deletable"].(bool); !del {
				t.Fatalf("expected workspace engine deletable=true, got %+v", e)
			}
			if dp, _ := e["delete_path"].(string); dp != wantEngUnit {
				t.Fatalf("expected engine delete_path=%q, got %q", wantEngUnit, dp)
			}
		}
		if isPathStrictlyWithin(resolved, resolvedCustom) {
			foundCustom = true
			if del, _ := e["deletable"].(bool); del {
				t.Fatalf("expected custom outside-workspace engine deletable=false, got %+v", e)
			}
		}
	}
	if !foundManaged || !foundCustom {
		t.Fatalf("expected both managed (%v) and custom (%v) engines in scan: %+v", foundManaged, foundCustom, engines)
	}
}

func TestNativeStatelessDeviceCheckAndAssetsScanWithoutPersistentBridge(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("INFERYARD_PYTHON", "")
	h, _, peer := startNativeAgentForTest(t, "")

	// 1. node.device_check runs in-process without Python or persistent bridge.
	var dev map[string]any
	if err := peer.Call(context.Background(), remote.MethodNodeDeviceCheck, map[string]any{
		"models_roots": []string{},
	}, &dev); err != nil {
		t.Fatalf("node.device_check: %v", err)
	}
	if _, ok := dev["hardware"].(map[string]any); !ok {
		t.Fatalf("expected hardware section in device_check response, got %+v", dev)
	}
	if models, ok := dev["models"].([]any); !ok || len(models) != 0 {
		t.Fatalf("expected empty models list when models_roots=[], got %+v", dev["models"])
	}

	// 2. node.assets.scan annotates workspace vs external deletable and delete_path without Python.
	ws := filepath.Join(h.stateDir, "workspace")
	managedModelDir, extModelDir, managedEngDir, customEngDir := writeE2AAssetScanFixtures(t, ws)

	var scan map[string]any
	if err := peer.Call(context.Background(), remote.MethodNodeAssetsScan, map[string]any{
		"models_roots":        []string{filepath.Join(ws, "models"), extModelDir},
		"engine_roots":        []string{filepath.Join(ws, "engines"), filepath.Dir(customEngDir)},
		"include_engine_meta": true,
	}, &scan); err != nil {
		t.Fatalf("node.assets.scan: %v", err)
	}
	assertE2AScannedModels(t, scan["models"], managedModelDir)
	assertE2AScannedEngines(t, scan["engines"], managedEngDir, customEngDir)
}
