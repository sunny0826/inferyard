package pages

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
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
	// Engine version suffix already embedded in engine display name must not duplicate.
	if got := formatSweepEngineVersion("llama-cpp · prism-b10743-adfffbe-cuda", "prism-b10743-adfffbe"); got != "llama-cpp · prism-b10743-adfffbe-cuda" {
		t.Fatalf("formatSweepEngineVersion duplicated embedded version: %q", got)
	}
	if got := formatSweepEngineVersion("mlx-lm", "0.26.3"); got != "mlx-lm 0.26.3" {
		t.Fatalf("formatSweepEngineVersion = %q, want mlx-lm 0.26.3", got)
	}
	comboHW := rec.Hardware
	comboHW.EngineVersion = ""
	comboHW.EngineVersions = map[string]string{"llama-cpp · prism-b10743-adfffbe-cuda": "prism-b10743-adfffbe"}
	if got := sweepHardwareSummaryFor(l10n.LanguageZhHans, comboHW); strings.Count(got, "prism-b10743-adfffbe") != 1 {
		t.Fatalf("sweepHardwareSummaryFor duplicated version: %q", got)
	}
	if got := sweepMachineHardwareSummaryFor(l10n.LanguageZhHans, comboHW); strings.Contains(got, "prism-b10743") {
		t.Fatalf("sweepMachineHardwareSummaryFor should keep machine hardware concise without EngineVersions noise: %q", got)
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
	if got := formatSweepSpeed(&core.ReportCompareMetrics{OutputTokensPerSecond: &tps1996}, core.SweepSpeedOutput); got != "19.96 tok/s" {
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
	if formatSweepPassRate(nil) != "—" || formatSweepSpeed(nil, core.SweepSpeedOutput) != "—" || formatSweepPeakMemory(nil) != "—" {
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
	if got := formatShellCommand([]string{"llama-server.exe", "--alias", "%USERNAME%"}, true); got != `llama-server.exe --alias ^"^%USERNAME^%^"` {
		t.Fatalf("Windows percent arg not escaped: %q", got)
	}
	if got := formatShellCommand([]string{"llama-server.exe", "--alias", `A"^B`}, true); got != `llama-server.exe --alias ^"A\^"^^B^"` {
		t.Fatalf("Windows quote+caret arg not escaped: %q", got)
	}
	if got := formatShellCommand([]string{"llama-server.exe", "--alias", `a"%b`}, true); got != `llama-server.exe --alias ^"a\^"^%b^"` {
		t.Fatalf("Windows quote+percent arg mangled: %q", got)
	}
	if got := formatShellCommand([]string{"llama-server.exe", "--alias", `a\%b`}, true); got != `llama-server.exe --alias ^"a\^%b^"` {
		t.Fatalf("Windows backslash+percent arg mangled: %q", got)
	}
	if got := formatPreviewCommand([]string{"llama-server", "--port", previewAutoPortSentinel, "--alias", "<model>"}, false); got != `llama-server --port <auto-port> --alias '<model>'` {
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

func TestSweepViewsSupportResponsiveColumnsAndLiveLocaleSwitch(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.State = core.SweepStateRunning
	rec.Recommendation = nil
	s.sweeps = []core.SweepRecord{rec}
	s.openSweep(rec.ID)

	// Single Tester switches live between English and Simplified Chinese without rebuilding state,
	// keeping every table column inside the viewport width and switching cleanly to compact cards when narrow.
	ttRes := ui.NewTester(func(c *ui.Context) { s.sweepResultView(c) }, 1024, 960)
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		ttRes.SetLocale(loc)
		ttRes.Frame()
		if !ttRes.HasText(l10n.T(loc, "sweep.kpi.progress")) || !ttRes.HasText(l10n.T(loc, "sweep.table.col.peak_memory")) {
			t.Fatalf("locale %s result view missing localized KPI or peak memory table header", loc)
		}
		wantThinking := l10n.Tf(loc, "dashboard.exec.thinking_badge", "state", l10n.T(loc, "dashboard.exec.thinking_none"))
		if !ttRes.HasText(wantThinking) {
			t.Fatalf("locale %s result view missing localized thinking badge %q: %v", loc, wantThinking, ttRes.Texts())
		}
		memHdr, ok := ttRes.Find(l10n.T(loc, "sweep.table.col.peak_memory"))
		if !ok || memHdr.X+memHdr.W > 1024 {
			t.Fatalf("locale %s peak memory header clipped outside viewport: ok=%v rect=%+v", loc, ok, memHdr)
		}
	}
	ttNarrow := ui.NewTester(func(c *ui.Context) { s.sweepResultView(c) }, 640, 960)
	ttNarrow.Frame()
	if ttNarrow.HasText(l10n.TR("sweep.table.col.config")) {
		t.Fatal("expected narrow 640px sweep table to switch to compact mode without wide header row")
	}
	if !ttNarrow.HasText("90.0%") || !ttNarrow.HasText("42.50 tok/s") || !ttNarrow.HasText("6.00 GiB") {
		t.Fatalf("compact sweep row dropped metrics: %v", ttNarrow.Texts())
	}

	// Row click expands inline detail and toggle button collapses it cleanly without clipping.
	click(t, ttRes, "#1")
	ttRes.Frame()
	if s.sweepResultUI().table.selectedKey != 0 {
		t.Fatalf("expected #1 selected, got %v", s.sweepResultUI().table.selectedKey)
	}
	click(t, ttRes, l10n.Tf(l10n.LanguageZhHans, "sweep.action.collapse_row", "index", 1))
	ttRes.Frame()
	if s.sweepResultUI().table.selectedKey != nil {
		t.Fatalf("expected collapse toggle to clear selection, got %v", s.sweepResultUI().table.selectedKey)
	}

	ttCfg := ui.NewTester(func(c *ui.Context) {
		s.sweepModeSwitch(c)
		s.sweepSelection(c)
	}, 1024, 960)
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		ttCfg.SetLocale(loc)
		ttCfg.Frame()
		if !ttCfg.HasText(l10n.T(loc, "sweep.section.axes")) {
			t.Fatalf("locale %s launcher missing localized axes section", loc)
		}
	}

	// focusSweepItem schedules a one-shot scroll/focus reveal and focuses preset input when saving.
	doneRec := sweepResultFixture()
	reco := core.RecommendSweep(doneRec.Items, doneRec.SpeedFloorTPS)
	doneRec.Recommendation = &reco
	s.sweeps = []core.SweepRecord{doneRec}
	s.openSweep(doneRec.ID)
	ttFocus := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Children(func() { s.sweepResultView(c) })
	}, 1024, 480)
	ttFocus.Frame()
	s.focusSweepItem(doneRec, doneRec.Items[0], true)
	if s.sweepResultUI().revealItemIndex != 0 {
		t.Fatalf("expected revealItemIndex = 0 before frame, got %d", s.sweepResultUI().revealItemIndex)
	}
	ttFocus.Frame()
	if s.sweepResultUI().revealItemIndex != -1 {
		t.Fatalf("expected revealItemIndex reset to -1 after frame, got %d", s.sweepResultUI().revealItemIndex)
	}
	if !ttFocus.Focused(l10n.TR("sweep.preset.name_label")) {
		t.Fatal("focusSweepItem(..., true) did not focus preset name input")
	}

	// Recommendation card startup command starts collapsed to a single line and toggles open/closed cleanly.
	if s.sweepResultUI().recommendCmdExpanded {
		t.Fatal("expected recommendation startup command collapsed by default")
	}
	click(t, ttFocus, l10n.TR("sweep.action.show_command"))
	ttFocus.Frame()
	if !s.sweepResultUI().recommendCmdExpanded {
		t.Fatal("expected recommendation startup command expanded after clicking show_command")
	}
	click(t, ttFocus, l10n.TR("sweep.action.hide_command"))
	ttFocus.Frame()
	if s.sweepResultUI().recommendCmdExpanded {
		t.Fatal("expected recommendation startup command collapsed after clicking hide_command")
	}
}

func TestSweepResultReviewRegressions(t *testing.T) {
	// 1. Clicking directly on a truncated model name inside a combo row must still select/expand the row.
	s := sweepLauncherState()
	longModel := "Qwen3-8B-Awq-Compatible-Very-Long-Instruct-Checkpoint-Name-Q4_K_M.gguf"
	longEng := "llama-cpp · prism-b10743-adfffbe-cuda"
	comboRec := core.SweepRecord{
		SchemaVersion: 1, ID: "reviewcombo0001", NodeID: core.LocalNodeID, State: core.SweepStateCompleted,
		Bundle: core.SweepBundle, ReasoningMode: core.ReasoningModeOff, SpeedFloorTPS: 25,
		Mode:  core.SweepModeCombo,
		Combo: &core.SweepCombo{Engines: []string{longEng}, Models: []string{"Lfm2-8B-A1B", longModel}, Promoted: []int{0, 1}, PromotedAt: "2026-12-03T10:00:00Z"},
		Items: []core.SweepItem{
			{SweepPlanItem: core.SweepPlanItem{Index: 0, Request: core.StandaloneStartRequest{Engine: longEng, Model: "Lfm2-8B-A1B"}, Status: core.SweepItemDone}, Round: 1, ReportPath: "/ws/rep-0"},
			{SweepPlanItem: core.SweepPlanItem{Index: 1, Request: core.StandaloneStartRequest{Engine: longEng, Model: longModel}, Status: core.SweepItemDone}, Round: 1, ReportPath: "/ws/rep-1"},
		},
	}
	winIdx := 0
	comboRec.Recommendation = &core.SweepRecommendation{Index: &winIdx, Reason: core.SweepReasonOnlyQualified}
	s.sweeps = []core.SweepRecord{comboRec}
	s.openSweep(comboRec.ID)
	ttCombo := ui.NewTester(func(c *ui.Context) { s.sweepResultView(c) }, 920, 900)
	ttCombo.Frame()
	ttCombo.Frame()
	mdlRect, ok := ttCombo.Find(longModel)
	if !ok {
		t.Fatalf("missing long model text in combo row")
	}
	ttCombo.ClickAt(mdlRect.X+mdlRect.W/2, mdlRect.Y+mdlRect.H/2)
	ttCombo.Frame()
	if s.sweepResultUI().table.selectedKey != 1 {
		t.Fatalf("clicking truncated model name did not expand row #2: selectedKey=%v", s.sweepResultUI().table.selectedKey)
	}

	// 2. Wide table exposes table/column-header/row semantics, toggle expanded state, and Up/Down/End/Home navigation.
	if _, ok := ttCombo.AccessByRole(ui.RoleTable, l10n.TR("sweep.combo.round1_title")); !ok {
		t.Fatal("wide sweep table missing RoleTable")
	}
	if _, ok := ttCombo.AccessByRole(ui.RoleColumnHeader, l10n.TR("sweep.table.col.peak_memory")); !ok {
		t.Fatal("wide sweep table missing RoleColumnHeader")
	}
	if _, ok := ttCombo.AccessByRole(ui.RoleRow, "#2"); !ok {
		t.Fatal("wide sweep table missing RoleRow for #2")
	}
	collapseBtn, ok := ttCombo.AccessByRole(ui.RoleButton, l10n.Tf(l10n.LanguageZhHans, "sweep.action.collapse_row", "index", 2))
	if !ok || !collapseBtn.Expanded {
		t.Fatalf("expanded row toggle missing Expanded state: ok=%v info=%+v", ok, collapseBtn)
	}
	ttCombo.Key(0, ui.KeyUp)
	ttCombo.Frame()
	if s.sweepResultUI().table.selectedKey != 0 {
		t.Fatalf("KeyUp did not move selection to row #1: selectedKey=%v", s.sweepResultUI().table.selectedKey)
	}
	ttCombo.Key(0, ui.KeyDown)
	ttCombo.Frame()
	if s.sweepResultUI().table.selectedKey != 1 {
		t.Fatalf("KeyDown did not advance selection to row #2: selectedKey=%v", s.sweepResultUI().table.selectedKey)
	}
	ttCombo.Key(0, ui.KeyHome)
	ttCombo.Frame()
	if s.sweepResultUI().table.selectedKey != 0 {
		t.Fatalf("KeyHome did not return selection to row #1: selectedKey=%v", s.sweepResultUI().table.selectedKey)
	}
	ttCombo.Key(0, ui.KeyEnd)
	ttCombo.Frame()
	if s.sweepResultUI().table.selectedKey != 1 {
		t.Fatalf("KeyEnd did not jump selection to last row: selectedKey=%v", s.sweepResultUI().table.selectedKey)
	}

	// 3. Completed all-failed batch with real completeSweep non-nil Recommendation (Index == nil) auto-expands error detail.
	failState := sweepLauncherState()
	failRec := sweepResultFixture()
	failRec.ID = "allfailed000001"
	failRec.Items = []core.SweepItem{failRec.Items[2]}
	failRec.Items[0].Index = 0
	failRec.Recommendation = &core.SweepRecommendation{}
	failState.sweeps = []core.SweepRecord{failRec}
	failState.openSweep(failRec.ID)
	ttFail := ui.NewTester(func(c *ui.Context) { failState.sweepResultView(c) }, 1080, 900)
	ttFail.Frame()
	if !ttFail.HasText("OOM") {
		t.Fatalf("completed all-failed batch with non-nil Recommendation did not auto-expand error detail: %v", ttFail.Texts())
	}

	// 4. Compact mode displays the active speed metric label in the section header.
	runRec := sweepResultFixture()
	runRec.ID = "compactmetric01"
	runRec.State = core.SweepStateRunning
	runRec.Recommendation = nil
	failState.sweeps = []core.SweepRecord{runRec}
	failState.openSweep(runRec.ID)
	ttCompact := ui.NewTester(func(c *ui.Context) { failState.sweepResultView(c) }, 640, 900)
	ttCompact.Frame()
	wantSpeedCol := sweepSpeedTitleFor(nil, core.SweepDisplayMetric(runRec))
	if !ttCompact.HasText(wantSpeedCol) {
		t.Fatalf("compact mode missing speed metric label %q: %v", wantSpeedCol, ttCompact.Texts())
	}

	// 5. Single-engine Tune Parameters batch omits duplicate EngineVersion when Base.Engine already embeds it.
	singleRec := sweepResultFixture()
	singleRec.ID = "singleengver001"
	singleRec.Base.Engine = longEng
	singleRec.Hardware.EngineVersion = "prism-b10743-adfffbe"
	if got := sweepMachineHardwareSummaryForRecord(l10n.LanguageZhHans, singleRec); strings.Contains(got, "prism-b10743-adfffbe") {
		t.Fatalf("single-engine summary duplicated embedded EngineVersion: %q", got)
	}
	failState.sweeps = []core.SweepRecord{singleRec}
	failState.openSweep(singleRec.ID)
	ttSingle := ui.NewTester(func(c *ui.Context) { failState.sweepResultView(c) }, 1080, 900)
	ttSingle.Frame()
	wantRedundant := l10n.Tf(l10n.LanguageZhHans, "sweep.hw.engine_version", "version", "prism-b10743-adfffbe")
	if ttSingle.HasText(wantRedundant) {
		t.Fatalf("single-engine header still rendered redundant engine version %q", wantRedundant)
	}
}
