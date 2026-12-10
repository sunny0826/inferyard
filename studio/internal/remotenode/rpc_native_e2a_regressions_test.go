package remotenode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

func TestNativeE2ARound1Regressions(t *testing.T) {
	t.Run("model_roots resolves symlink before parent traversal and rejects array params", runE2AModelRootsSymlinkRegression)
	t.Run("report.list handles glob metacharacters in stateDir and limit_bytes null fails", runE2ABracketedReportListAndServiceLogsRegression)
	t.Run("device_check empty models_roots omits models_disk_path, preserves workspace disk_path, and resolves relative roots from cwd", runE2ADeviceCheckAndAssetsScanRelativeRootsRegression)
}

func runE2AModelRootsSymlinkRegression(t *testing.T) {
	_, _, peer := startNativeAgentForTest(t, "")
	base := t.TempDir()
	actualChild := filepath.Join(base, "actual", "child")
	if err := os.MkdirAll(actualChild, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(actualChild, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	rawWithParent := link + string(filepath.Separator) + ".."
	var got modelRootsResponse
	if err := peer.Call(context.Background(), remote.MethodNodeModelRootsSet, map[string]any{
		"action": "set", "extra_roots": []string{rawWithParent},
	}, &got); err != nil {
		t.Fatalf("model_roots.set symlink/..: %v", err)
	}
	wantActual := resolvePathLikePython(filepath.Join(base, "actual"))
	if !slices.Equal(got.ExtraRoots, []string{wantActual}) {
		t.Fatalf("expected resolved symlink parent %q, got %v", wantActual, got.ExtraRoots)
	}
	var rpcErr *remote.RPCError
	if err := peer.Call(context.Background(), remote.MethodNodeModelRootsGet, []any{}, &got); !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for array params on model_roots.get, got %v", err)
	}
	if err := peer.Call(context.Background(), remote.MethodReportList, []any{}, &got); !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for array params on report.list, got %v", err)
	}
}

func copyStateRootFiles(t *testing.T, srcDir, dstDir string) {
	t.Helper()
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(srcDir, ent.Name()))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if writeErr := os.WriteFile(filepath.Join(dstDir, ent.Name()), data, 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
}

func startAgentForStateDir(t *testing.T, h *pairedHubHarness, stateDir string) remote.ControlV2Peer {
	t.Helper()
	agent, err := NewAgent(AgentOptions{StateDir: stateDir, InitialBackoff: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = agent.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitHubEvent(t, h.events, remote.HubEventPeerConnected)
	peerObj, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("expected connected peer")
	}
	return peerObj.(remote.ControlV2Peer)
}

func runE2ABracketedReportListAndServiceLogsRegression(t *testing.T) {
	bracketStateDir := filepath.Join(t.TempDir(), "node [1]")
	h := startPairedHubHarness(t)
	copyStateRootFiles(t, h.stateDir, bracketStateDir)

	repDir := filepath.Join(bracketStateDir, "reports", "rep-1")
	if err := os.MkdirAll(repDir, 0o755); err != nil {
		t.Fatal(err)
	}
	studioJSON := []byte(`{"schema_version":3,"kind":"studio-report.v1","runs":[{"source":{"run_id":"bracket-run","path":"/private/fixture/bracket-run"},"model":"m","threads":null,"diagnostic":false,"facets":{"bundle_label":"zh-core-v2 · 2.0.0-draft.1"},"profile":{"title":"m","engine":{"binary_path":null,"adapter":"local_openai_v1","backend":"metal"},"machine":{"cpu":"Apple M5 Pro","logical_cpus":15,"memory_total_bytes":68719476736}},"summary":{"completion_rate":{"numerator":1,"denominator":1,"excluded":0},"stop_reason":"completed"},"dashboard":{"quality":{"numerator":1,"denominator":1,"excluded":0,"complete":true,"reason":null},"categories":[{"id":"qa","label":"QA","rate":{"numerator":1,"denominator":1,"excluded":0}}],"latency":{"sample_count":1,"excluded":0,"min":190,"p50":190,"p95":null,"max":190},"sampled_peak_rss_bytes":5575409664,"sampled_peak_rss_reason":null,"sampled_minimum_available_bytes":42949672960,"minimum_available_reason":null,"throughput":{"requests_per_second":3.1,"requests_per_second_reason":null,"output_tokens_per_second":29.95,"output_tokens_per_second_reason":null,"goodput_per_second":null,"goodput_per_second_reason":"thresholds_not_preregistered"}},"requests":[{"case_id":"c1","category_label":"QA","state":"completed","quality":"pass","latency_ms":190}]}]}`)
	if err := os.WriteFile(filepath.Join(repDir, "studio.json"), studioJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	svcDir := filepath.Join(bracketStateDir, "services", "svc-null")
	if err := os.MkdirAll(svcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rawRec, _ := json.Marshal(map[string]any{"service_id": "svc-null", "status": "stopped", "state": "stopped", "pid": 1, "start_ticks": 1, "port": 18081, "log_path": filepath.Join(svcDir, "service.log")})
	if err := os.WriteFile(filepath.Join(svcDir, "receipt.json"), rawRec, 0o600); err != nil {
		t.Fatal(err)
	}

	peer := startAgentForStateDir(t, h, bracketStateDir)
	var repRes struct {
		Reports []reportListEntry `json:"reports"`
	}
	if err := peer.Call(context.Background(), remote.MethodReportList, map[string]any{}, &repRes); err != nil {
		t.Fatalf("report.list under bracketed stateDir: %v", err)
	}
	if len(repRes.Reports) != 1 || !slices.Equal(repRes.Reports[0].RunIDs, []string{"bracket-run"}) {
		t.Fatalf("unexpected report.list under bracketed stateDir: %+v", repRes.Reports)
	}
	var logRes map[string]any
	var rpcErr *remote.RPCError
	if err := peer.Call(context.Background(), remote.MethodServiceLogs, map[string]any{
		"service_id": "svc-null", "limit_bytes": nil,
	}, &logRes); !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for limit_bytes=null, got %v", err)
	}
}

func runE2ADeviceCheckAndAssetsScanRelativeRootsRegression(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("INFERYARD_PYTHON", "")
	cwdDir := t.TempDir()
	relModelsDir := filepath.Join(cwdDir, "rel-models")
	if err := os.MkdirAll(relModelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(relModelsDir, "cwd.gguf"), []byte("GGUF\x03\x00\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwdDir)

	h, _, peer := startNativeAgentForTest(t, "")
	var dev map[string]any
	if err := peer.Call(context.Background(), remote.MethodNodeDeviceCheck, map[string]any{
		"models_roots": []string{},
	}, &dev); err != nil {
		t.Fatalf("device_check empty models_roots: %v", err)
	}
	hw, _ := dev["hardware"].(map[string]any)
	if _, hasModelsDisk := hw["models_disk_path"]; hasModelsDisk {
		t.Fatalf("expected models_disk_path omitted for models_roots=[], got %v", hw["models_disk_path"])
	}
	wantWorkspace := resolvePathLikePython(filepath.Join(h.stateDir, "workspace"))
	if gotDiskPath, _ := hw["disk_path"].(string); resolvePathLikePython(gotDiskPath) != wantWorkspace {
		t.Fatalf("expected hardware.disk_path=%q even before workspace dir exists, got %q", wantWorkspace, gotDiskPath)
	}

	if err := peer.Call(context.Background(), remote.MethodNodeDeviceCheck, map[string]any{
		"models_roots": []string{"rel-models"},
	}, &dev); err != nil {
		t.Fatalf("device_check relative models_roots: %v", err)
	}
	if models, _ := dev["models"].([]any); len(models) != 1 {
		t.Fatalf("expected 1 model from cwd-relative models_roots in device_check, got %+v", dev["models"])
	}
	var scan map[string]any
	if err := peer.Call(context.Background(), remote.MethodNodeAssetsScan, map[string]any{
		"models_roots": []string{"rel-models"},
		"engine_roots": []string{},
	}, &scan); err != nil {
		t.Fatalf("assets.scan relative models_roots: %v", err)
	}
	if models, _ := scan["models"].([]any); len(models) != 1 {
		t.Fatalf("expected 1 model from cwd-relative models_roots in assets.scan, got %+v", scan["models"])
	}
}
