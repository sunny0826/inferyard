package pages

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
	complete := true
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
			Hardware:      json.RawMessage(`{"cpu_model":"Intel i9","logical_cpus":16,"memory_total_bytes":38654705664,"apple_silicon":false,"gpu":{"devices":[{"name":"Intel UHD","memory_total_bytes":2147483648},{"name":"RTX 4090","memory_total_bytes":25769803776}]}}`),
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
				Command:     []string{"/engines/llama-server", "-m", "/models/tiny.gguf", "--alias", "qwen[8b]", "-c", "16384"},
				ReportPath:  "/ws/reports/rep-0/studio.json",
				Exclusivity: core.ExclusivityExternal,
				FinishedAt:  "2026-11-30T10:04:00Z",
				Metrics: &core.ReportCompareMetrics{
					Passed: &passed, Valid: &valid, Rate: &rate, QualityComplete: &complete,
					OutputTokensPerSecond: &tps, DecodeTokensPerSecond: &tps, PeakMemoryBytes: &peak,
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
	// Dual GPU summary lists both cards with GiB units.
	hw := sweepHardwareSummary(rec.Hardware)
	for _, want := range []string{"Intel i9", "Intel UHD (2 GiB)", "RTX 4090 (24 GiB)", "36 GiB", "darwin/arm64", "b5123"} {
		if !strings.Contains(hw, want) {
			t.Fatalf("hardware summary %q missing %q", hw, want)
		}
	}
	if got := formatSweepPassRate(rec.Items[0].Metrics); got != "90.0% (108/120)" {
		t.Fatalf("pass rate = %q", got)
	}
	// Partial scoring and legacy nil QualityComplete show counts only without a final percentage; 0/0 also renders counts.
	p4, v6, partial := int64(4), int64(6), false
	if got := formatSweepPassRate(&core.ReportCompareMetrics{Passed: &p4, Valid: &v6, QualityComplete: &partial}); got != "4 / 6" {
		t.Fatalf("partial pass rate = %q, want 4 / 6", got)
	}
	legacyRate := 0.66
	if got := formatSweepPassRate(&core.ReportCompareMetrics{Passed: &p4, Valid: &v6, Rate: &legacyRate}); got != "4 / 6" {
		t.Fatalf("legacy nil QualityComplete = %q, want 4 / 6", got)
	}
	p0, v0, doneZero := int64(0), int64(0), true
	if got := formatSweepPassRate(&core.ReportCompareMetrics{Passed: &p0, Valid: &v0, QualityComplete: &doneZero}); got != "0 / 0" {
		t.Fatalf("0/0 pass rate = %q, want 0 / 0", got)
	}
	// Output throughput keeps two decimals like the report page.
	tps1996 := 19.96
	if got := formatSweepOutputThroughput(&core.ReportCompareMetrics{OutputTokensPerSecond: &tps1996}); got != "19.96 tok/s" {
		t.Fatalf("throughput = %q", got)
	}
	// Peak memory uses GiB and preserves explicit 0.00 GiB (only nil is "—").
	if got := formatSweepPeakMemory(rec.Items[0].Metrics); got != "6.00 GiB" {
		t.Fatalf("peak memory = %q", got)
	}
	zero := 0.0
	if got := formatSweepPeakMemory(&core.ReportCompareMetrics{PeakMemoryBytes: &zero}); got != "0.00 GiB" {
		t.Fatalf("zero peak memory = %q, want 0.00 GiB", got)
	}
	if formatSweepPassRate(nil) != "—" || formatSweepOutputThroughput(nil) != "—" || formatSweepPeakMemory(nil) != "—" {
		t.Fatal("nil metrics did not render as em-dash")
	}
	// Elapsed time uses max(UpdatedAt, item.FinishedAt) so final teardown (4m30s) is included.
	if got := sweepElapsedText(rec, time.Now); !strings.Contains(got, "4") || !strings.Contains(got, "30") {
		t.Fatalf("elapsed = %q, expected 4m 30s including final teardown", got)
	}
	if got := sweepDefaultPresetName(rec.ID); got != "best-abcdef12" {
		t.Fatalf("default preset name = %q, want best-abcdef12", got)
	}
	// POSIX shell quoting protects glob chars and angle brackets; Windows quotes metacharacters; preview keeps placeholders.
	if got := formatShellCommand(rec.Items[0].Command, false); !strings.Contains(got, `'qwen[8b]'`) {
		t.Fatalf("glob arg not quoted in command copy: %q", got)
	}
	if got := formatShellCommand([]string{"llama-server", "--alias", "<draft>"}, false); got != `llama-server --alias '<draft>'` {
		t.Fatalf("POSIX angle-bracket arg not quoted: %q", got)
	}
	if got := formatShellCommand([]string{"llama-server.exe", "--alias", "R&D"}, true); got != `llama-server.exe --alias "R&D"` {
		t.Fatalf("Windows ampersand arg not quoted: %q", got)
	}
	if got := formatPreviewCommand([]string{"llama-server", "--port", "<auto-port>", "--alias", "<draft>"}, false); got != `llama-server --port <auto-port> --alias '<draft>'` {
		t.Fatalf("preview placeholder quoting mismatch: %q", got)
	}
}

func TestSweepSaveAsPresetRulesExplicitF16AndLiveDuplicateCheck(t *testing.T) {
	s := sweepLauncherState()
	defaultPreset := core.ServicePreset{NodeID: core.LocalNodeID, PresetName: "", Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 4096}
	s.recentServices = []core.ServicePreset{defaultPreset}
	rec := sweepResultFixture()

	// Empty name rejected, non-done rejected, legacy forbidden extra args rejected.
	if saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, rec.Items[0], "   ", false); saved || needConfirm || errMsg == "" {
		t.Fatalf("empty preset name allowed: saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
	if saved, _, errMsg := s.saveSweepItemAsPreset(rec, rec.Items[1], "bad", false); saved || errMsg == "" {
		t.Fatalf("excluded item saved as preset: saved=%v err=%q", saved, errMsg)
	}
	legacyItem := rec.Items[0]
	legacyItem.Request.ExtraArgs = []string{"--max_model_len", "4096"}
	if saved, _, errMsg := s.saveSweepItemAsPreset(rec, legacyItem, "legacy", false); saved || errMsg == "" {
		t.Fatalf("forbidden legacy extra args saved as preset: saved=%v err=%q", saved, errMsg)
	}

	// Explicit f16 survives Save as Preset -> service params drawer round-trip without losing -ctk/-ctv f16.
	f16Item := rec.Items[0]
	f16Item.Request.ExtraArgs = []string{"-fa", "on", "-ctk", "f16", "-ctv", "f16"}
	name := sweepDefaultPresetName(rec.ID)
	if saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, f16Item, name, false); !saved || needConfirm || errMsg != "" {
		t.Fatalf("f16 save failed: saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
	var savedF16 *core.ServicePreset
	for i := range s.recentServices {
		if strings.TrimSpace(s.recentServices[i].PresetName) == name {
			savedF16 = &s.recentServices[i]
		}
	}
	if savedF16 == nil {
		t.Fatal("saved f16 preset missing")
	}
	s.populateServiceParamsFromPreset(*savedF16)
	modelAsset, hasModel := s.findModelAsset("tiny.gguf")
	drawerReq, errMsg := s.parseServiceParamsRequest(modelAsset, hasModel)
	if errMsg != "" || drawerReq.ContextSize != f16Item.Request.ContextSize || !slices.Equal(drawerReq.ExtraArgs, f16Item.Request.ExtraArgs) {
		t.Fatalf("explicit f16 lost in drawer round-trip: err=%q got=%+v want=%+v", errMsg, drawerReq.ExtraArgs, f16Item.Request.ExtraArgs)
	}
	// Switching KV cache dropdown from explicit f16 to q8_0 replaces it cleanly without trailing -ctk f16.
	s.serviceParams.kvCacheType = "q8_0"
	switchedReq, switchedErr := s.parseServiceParamsRequest(modelAsset, hasModel)
	wantSwitched := []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"}
	if switchedErr != "" || !slices.Equal(switchedReq.ExtraArgs, wantSwitched) {
		t.Fatalf("switching f16->q8_0 left stale flags: err=%q got=%+v want=%+v", switchedErr, switchedReq.ExtraArgs, wantSwitched)
	}

	// Live core.Service duplicate check catches presets saved outside the UI cache.
	svc, _ := newIsolatedSweepService(t)
	s.service = svc
	s.recentServices = nil
	if err := svc.SaveNodeServicePreset(core.LocalNodeID, core.ServicePreset{
		NodeID: core.LocalNodeID, PresetName: name, Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 8192,
	}); err != nil {
		t.Fatal(err)
	}
	if saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, rec.Items[0], name, false); saved || !needConfirm || errMsg != "" {
		t.Fatalf("external preset skipped overwrite confirmation: saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
	if saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, rec.Items[0], name, true); !saved || needConfirm || errMsg != "" {
		t.Fatalf("confirmed overwrite on live service failed: saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
}

func TestSweepResultNavigationTableAndReadOnlyOfflineAccess(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	interrupted := rec
	interrupted.ID = "interrupted01"
	interrupted.State = core.SweepStateInterrupted
	running := rec
	running.ID = "running00001"
	running.State = core.SweepStateRunning
	s.sweeps = []core.SweepRecord{running, interrupted, rec}

	// Table columns include one column per tuned axis plus status and metrics.
	cols := sweepTableColumns(rec)
	if len(cols) != len(rec.Axes)+5 {
		t.Fatalf("columns count = %d, want %d", len(cols), len(rec.Axes)+5)
	}

	// Open report from sweep clears compareOpen, and back returns to the sweep result.
	s.nodes.compareOpen = true
	s.openSweep(rec.ID)
	s.openSweepReport(rec.ID, rec.Items[0].ReportPath)
	if s.nodes.compareOpen || s.selected != "reports" || s.openedReport == nil {
		t.Fatalf("openSweepReport state wrong: compare=%v page=%q opened=%v", s.nodes.compareOpen, s.selected, s.openedReport != nil)
	}
	var backFn func()
	ttBack := ui.NewTester(func(c *ui.Context) { _, backFn = s.activeBackAction(c) }, 800, 200)
	ttBack.Frame()
	if backFn == nil {
		t.Fatal("missing sidebar back action from sweep report")
	}
	backFn()
	if s.selected != "benchmarks" || s.openedSweepID() != rec.ID {
		t.Fatalf("report back did not return to sweep result: page=%q sweep=%q", s.selected, s.openedSweepID())
	}

	// Re-clicking Benchmarks sidebar resets openedSweepID; read-only view still renders when model disk is missing.
	s.ready.Models.Exists = false
	ttOffline := ui.NewTester(func(c *ui.Context) { s.benchmarksView(c) }, 1280, 1400)
	ttOffline.Frame()
	s.resetActivePage("benchmarks")
	if s.openedSweepID() != "" {
		t.Fatalf("resetActivePage kept sweep open: %q", s.openedSweepID())
	}
	// Read-only fallback under environmentMissing renders saved batches and errors cleanly.
	s.sweepsError = core.Err("io_error")
	ttOffline.Frame()
}

func newIsolatedSweepService(t *testing.T) (*core.Service, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	raw, err := json.Marshal(map[string]any{"workspace_root": dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := core.New(ctx, core.Options{SettingsPath: settingsPath})
	if err != nil {
		t.Fatal(err)
	}
	return svc, dir
}

func TestSweepResultCancelDuringBusyErrorEvictionAndReportRetry(t *testing.T) {
	svc, dir := newIsolatedSweepService(t)
	s := sweepLauncherState()
	s.service = svc
	rec := sweepResultFixture()
	s.sweeps = []core.SweepRecord{rec}

	// Cancel bypasses s.busy so prepare-phase cancellation is never dropped.
	s.busy = true
	s.sweepResultUI().cancellingID = ""
	s.cancelSweep(rec.ID)
	deadline := time.Now().Add(2 * time.Second)
	for s.sweepResultUI().cancellingID != "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if s.sweepResultUI().cancellingID != "" {
		t.Fatal("cancelSweep did not run/finish while s.busy was true")
	}

	// Opening an unreadable/missing sweep evicts stale cache and surfaces loadError.
	s.openSweep(rec.ID)
	if s.sweepResult.loadError == nil {
		t.Fatal("expected loadError for missing sweep on disk")
	}
	if len(s.sweeps) != 0 {
		t.Fatalf("stale sweep remained cached after LoadSweep failure: %d", len(s.sweeps))
	}
	ttErr := ui.NewTester(func(c *ui.Context) { s.sweepResultView(c) }, 1280, 900)
	ttErr.Frame()

	// Corrupt presets file fails cleanly on save without touching disk contents.
	presetPath := filepath.Join(dir, "service-presets.json")
	if err := os.WriteFile(presetPath, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if saved, confirm, errMsg := s.saveSweepItemAsPreset(rec, rec.Items[0], "best-abcdef12", false); saved || confirm || errMsg == "" {
		t.Fatalf("corrupt preset file should fail cleanly: saved=%v confirm=%v err=%q", saved, confirm, errMsg)
	}

	// Report retry preserves reportReturnSweepID.
	s.sweeps = []core.SweepRecord{rec}
	s.openSweepReport(rec.ID, rec.Items[0].ReportPath)
	if s.reportReturnSweepID != rec.ID {
		t.Fatalf("reportReturnSweepID = %q, want %q", s.reportReturnSweepID, rec.ID)
	}
	s.retryOpenedReport()
	if s.reportReturnSweepID != rec.ID {
		t.Fatalf("report retry dropped reportReturnSweepID: %q", s.reportReturnSweepID)
	}
}
