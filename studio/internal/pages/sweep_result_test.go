package pages

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func sweepResultFixture() core.SweepRecord {
	passed := int64(108)
	valid := int64(120)
	rate := 0.90
	tps := 42.5
	peak := float64(6 << 30)
	est, avail := 12.4, 8.0
	gpuAll := -1
	threads := 8
	return core.SweepRecord{
		SchemaVersion: 1,
		ID:            "abcdef1234567890",
		NodeID:        core.LocalNodeID,
		State:         core.SweepStateCompleted,
		CreatedAt:     "2026-11-30T10:00:00Z",
		UpdatedAt:     "2026-11-30T10:04:30Z",
		Family:        "llama-cpp",
		Bundle:        core.SweepBundle,
		ReasoningMode: core.ReasoningModeOff,
		SpeedFloorTPS: 20,
		Base:          core.StandaloneStartRequest{Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 8192},
		Axes: []core.SweepAxis{
			{Field: core.RunParamFlashAttn, Values: []string{"on", "off"}},
			{Field: core.RunParamKVCacheType, Values: []string{"f16", "q8_0"}},
		},
		Hardware: core.SweepHardware{
			Hardware:      json.RawMessage(`{"cpu_model":"Apple M3 Max","logical_cpus":14,"memory_total_bytes":38654705664,"apple_silicon":true,"gpu":{"devices":[{"name":"Apple M3 Max","memory_total_bytes":38654705664}]}}`),
			CapturedAt:    "2026-11-30T10:00:00Z",
			OS:            "darwin",
			Arch:          "arm64",
			EngineVersion: "b5123",
		},
		Items: []core.SweepItem{
			{
				SweepPlanItem: core.SweepPlanItem{
					Index:  0,
					Values: map[core.RunParamField]string{core.RunParamFlashAttn: "on", core.RunParamKVCacheType: "q8_0"},
					Request: core.StandaloneStartRequest{
						Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 16384,
						GPULayers: &gpuAll, Threads: &threads,
						ExtraArgs: []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"},
					},
					Status: core.SweepItemDone,
				},
				Command:     []string{"/engines/llama-server", "-m", "/models/tiny.gguf", "-c", "16384", "-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"},
				ReportPath:  "/ws/reports/rep-0/studio.json",
				Exclusivity: core.ExclusivityExternal,
				FinishedAt:  "2026-11-30T10:04:00Z",
				Metrics: &core.ReportCompareMetrics{
					Passed: &passed, Valid: &valid, Rate: &rate,
					DecodeTokensPerSecond: &tps, PeakMemoryBytes: &peak,
				},
			},
			{
				SweepPlanItem: core.SweepPlanItem{
					Index:       1,
					Values:      map[core.RunParamField]string{core.RunParamFlashAttn: "off", core.RunParamKVCacheType: "q8_0"},
					Status:      core.SweepItemExcluded,
					Reason:      core.SweepExcludeMemoryExceeded,
					EstimatedGB: &est,
					AvailableGB: &avail,
				},
			},
			{
				SweepPlanItem: core.SweepPlanItem{
					Index:  2,
					Values: map[core.RunParamField]string{core.RunParamFlashAttn: "on", core.RunParamKVCacheType: "f16"},
					Status: core.SweepItemFailed,
				},
				Error:   &core.ApiError{Code: "engine_start_failed", Message: "OOM"},
				LogTail: []string{"alloc failed", "exit 1"},
			},
		},
	}
}

func TestSweepResultHardwareMetricsAndFormatting(t *testing.T) {
	rec := sweepResultFixture()
	hw := sweepHardwareSummary(rec.Hardware)
	for _, want := range []string{"Apple M3 Max", "Apple Silicon", "darwin/arm64", "b5123"} {
		if !strings.Contains(hw, want) {
			t.Fatalf("hardware summary %q missing %q", hw, want)
		}
	}
	if got := formatSweepPassRate(rec.Items[0].Metrics); got != "108/120 (90.0%)" {
		t.Fatalf("pass rate = %q", got)
	}
	if got := formatSweepDecodeSpeed(rec.Items[0].Metrics); got != "42.5 tok/s" {
		t.Fatalf("decode speed = %q", got)
	}
	if got := formatSweepPeakMemory(rec.Items[0].Metrics); got != "6.00 GB" {
		t.Fatalf("peak memory = %q", got)
	}
	// Missing metrics stay "—" and never fabricate 0.
	if formatSweepPassRate(nil) != "—" || formatSweepDecodeSpeed(nil) != "—" || formatSweepPeakMemory(nil) != "—" {
		t.Fatal("nil metrics did not render as em-dash")
	}
	if got := sweepElapsedText(rec, time.Now); got == "—" || got == "" {
		t.Fatalf("elapsed = %q", got)
	}
	if got := sweepDefaultPresetName(rec.ID); got != "best-abcdef12" {
		t.Fatalf("default preset name = %q, want best-abcdef12", got)
	}
}

func TestSweepSaveAsPresetRulesAndDrawerConsistency(t *testing.T) {
	s := sweepLauncherState()
	// Pre-existing default preset (PresetName == "") must remain untouched.
	defaultPreset := core.ServicePreset{NodeID: core.LocalNodeID, PresetName: "", Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 4096}
	s.recentServices = []core.ServicePreset{defaultPreset}
	rec := sweepResultFixture()
	doneItem := rec.Items[0]

	// Empty name rejected so default preset is never overwritten.
	if saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, doneItem, "   ", false); saved || needConfirm || errMsg == "" {
		t.Fatalf("empty preset name allowed: saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
	// Non-done item cannot be saved as preset.
	if saved, _, errMsg := s.saveSweepItemAsPreset(rec, rec.Items[1], "bad", false); saved || errMsg == "" {
		t.Fatalf("excluded item saved as preset: saved=%v err=%q", saved, errMsg)
	}
	// Save under default name best-<short id>.
	name := sweepDefaultPresetName(rec.ID)
	if saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, doneItem, name, false); !saved || needConfirm || errMsg != "" {
		t.Fatalf("initial save failed: saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
	// Duplicate name requires explicit overwrite confirmation.
	if saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, doneItem, name, false); saved || !needConfirm || errMsg != "" {
		t.Fatalf("duplicate name did not ask confirmation: saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
	// Confirming overwrite succeeds.
	if saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, doneItem, name, true); !saved || needConfirm || errMsg != "" {
		t.Fatalf("confirmed overwrite failed: saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
	// Verify default preset is unchanged and saved named preset matches item params in launcher/drawer.
	var foundDefault, foundSaved *core.ServicePreset
	for i := range s.recentServices {
		p := &s.recentServices[i]
		switch strings.TrimSpace(p.PresetName) {
		case "":
			foundDefault = p
		case name:
			foundSaved = p
		}
	}
	if foundDefault == nil || foundDefault.ContextSize != 4096 {
		t.Fatalf("default preset mutated: %+v", foundDefault)
	}
	if foundSaved == nil || foundSaved.ContextSize != 16384 || !slices.Equal(foundSaved.ExtraArgs, doneItem.Request.ExtraArgs) {
		t.Fatalf("saved preset mismatch: %+v", foundSaved)
	}
	// Loading the saved preset in the service params drawer yields identical launch parameters.
	s.populateServiceParamsFromPreset(*foundSaved)
	modelAsset, hasModel := s.findModelAsset("tiny.gguf")
	drawerReq, errMsg := s.parseServiceParamsRequest(modelAsset, hasModel)
	if errMsg != "" || drawerReq.ContextSize != doneItem.Request.ContextSize || !slices.Equal(drawerReq.ExtraArgs, doneItem.Request.ExtraArgs) {
		t.Fatalf("drawer request mismatch: err=%q got=%+v want=%+v", errMsg, drawerReq, doneItem.Request)
	}
}

func TestSweepResultAndBenchmarksListRender(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	interrupted := rec
	interrupted.ID = "interrupted01"
	interrupted.State = core.SweepStateInterrupted
	running := rec
	running.ID = "running00001"
	running.State = core.SweepStateRunning
	s.sweeps = []core.SweepRecord{running, interrupted, rec}

	// Benchmarks list renders running, interrupted (with Continue), and recent completed batches cleanly.
	ttList := ui.NewTester(func(c *ui.Context) { s.benchmarksListView(c) }, 1280, 1200)
	ttList.Frame()

	// Result page renders with expanded command, expanded failure log, and open save-preset form.
	s.openSweep(rec.ID)
	r := s.sweepResultUI()
	r.expandedCmd[0] = true
	r.expandedLog[2] = true
	r.saveItemIndex = 0
	r.saveNameDraft = sweepDefaultPresetName(rec.ID)
	ttRes := ui.NewTester(func(c *ui.Context) { s.benchmarksView(c) }, 1280, 1400)
	ttRes.Frame()
}
