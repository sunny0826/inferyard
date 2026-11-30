package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/inferyard"
)

func sweepStoreService(t *testing.T, deviceOut string, deviceCode int) *Service {
	t.Helper()
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := version(args); ok {
			return v, nil
		}
		if len(args) > 0 && args[0] == "device-check" {
			return inferyard.Execution{ExitCode: deviceCode, Stdout: []byte(deviceOut)}, nil
		}
		return inferyard.Execution{ExitCode: 1}, nil
	})
	ws := t.TempDir()
	s.mu.Lock()
	s.settings.WorkspaceRoot = &ws
	s.mu.Unlock()
	return s
}

func TestSweepRecordRoundTripAndList(t *testing.T) {
	s := sweepStoreService(t, "", 1)
	layers := 24
	older := SweepRecord{ID: "a1", State: SweepStateCompleted, CreatedAt: "2026-11-30T01:00:00Z", Family: "llama-cpp", Bundle: SweepBundle,
		Base:     StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 8192, GPULayers: &layers},
		Axes:     []SweepAxis{{Field: RunParamKVCacheType, Values: []string{"f16", "q8_0"}}},
		Hardware: SweepHardware{Hardware: json.RawMessage(`{"apple_silicon":true}`), CapturedAt: "2026-11-30T00:59:00Z", OS: "darwin", Arch: "arm64", EngineVersion: "b1"},
		Items: []SweepItem{{SweepPlanItem: SweepPlanItem{Index: 0, Status: SweepItemDone, Values: map[RunParamField]string{RunParamKVCacheType: "f16"}},
			Command: []string{"/bin/llama-server", "-c", "8192"}, Metrics: &ReportCompareMetrics{Passed: ptr(int64(97)), DecodeTokensPerSecond: ptr(48.2)}, Exclusivity: "exclusive"}},
	}
	newer := SweepRecord{ID: "b2", State: SweepStateRunning, CreatedAt: "2026-11-30T02:00:00Z"}
	for _, rec := range []*SweepRecord{&older, &newer} {
		if apiErr := s.saveSweep(rec); apiErr != nil {
			t.Fatal(apiErr)
		}
	}
	got, apiErr := s.LoadSweep("a1")
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if got.SchemaVersion != sweepSchemaVersion || got.UpdatedAt == "" || *got.Base.GPULayers != 24 || got.Hardware.EngineVersion != "b1" ||
		*got.Items[0].Metrics.Passed != 97 || got.Items[0].Metrics.Rate != nil || got.Items[0].Values[RunParamKVCacheType] != "f16" {
		t.Fatalf("round trip lost data: %+v", got)
	}
	root, _ := s.sweepsRoot()
	if err := os.MkdirAll(filepath.Join(root, "broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "broken", "sweep.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, apiErr := s.ListSweeps()
	if apiErr != nil || len(list) != 2 || list[0].ID != "b2" || list[1].ID != "a1" {
		t.Fatalf("list %+v err %v", list, apiErr)
	}
	if _, apiErr := s.LoadSweep("broken"); apiErr == nil || apiErr.Code != "sweep_corrupt" {
		t.Fatalf("corrupt: %v", apiErr)
	}
	for _, id := range []string{"", "../x", "a/b"} {
		if _, apiErr := s.LoadSweep(id); apiErr == nil || apiErr.Code != "invalid_input" {
			t.Errorf("id %q: %v", id, apiErr)
		}
	}
	if _, apiErr := s.LoadSweep("missing"); apiErr == nil || apiErr.Code != "not_found" {
		t.Fatalf("missing: %v", apiErr)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "a1"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("temp file left: %s", e.Name())
		}
	}
}

func TestCaptureSweepHardwareFreezesFreshSnapshot(t *testing.T) {
	out := `{"command":"device-check","status":"inspected","completeness":"complete","limitations":[],"details":{"kind":"device_preflight.v1","hardware":{"apple_silicon":true,"memory_total_bytes":1024},"models":[],"recommendation":{},"platform_capabilities":{}}}`
	s := sweepStoreService(t, out, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hw, apiErr := s.captureSweepHardware(ctx, "missing-engine")
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if !strings.Contains(string(hw.Hardware), `"memory_total_bytes":1024`) || hw.CapturedAt == "" || hw.OS == "" || hw.Arch == "" {
		t.Fatalf("hardware %+v", hw)
	}
	failing := sweepStoreService(t, `{"command":"device-check","status":"failed"}`, 3)
	if _, apiErr := failing.captureSweepHardware(ctx, ""); apiErr == nil {
		t.Fatal("failed device check produced a snapshot")
	}
}
