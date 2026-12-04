package pages

import (
	"bytes"
	"image/png"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

type stubShareCardSink struct {
	copied [][]byte
	saved  []string
	cancel bool
	err    error
}

func (s *stubShareCardSink) CopyPNG(data []byte) error {
	if s.err != nil {
		return s.err
	}
	s.copied = append(s.copied, append([]byte(nil), data...))
	return nil
}

func (s *stubShareCardSink) SavePNG(_ *mygo.Window, _, defaultName string, data []byte) (string, bool, error) {
	if s.err != nil {
		return "", false, s.err
	}
	if s.cancel {
		return "", true, nil
	}
	s.saved = append(s.saved, defaultName)
	return "/tmp/" + defaultName, false, nil
}

func sampleShareCardRun(id, model, engine, backend string, passed, total int64, decodeTPS, outputTPS, rssGiB float64, cats [6]int64) core.ReportRun {
	ctx := int64(8192)
	memTotal := int64(64) << 30
	cpu := "Apple M5 Pro"
	binPath := "/Users/secret-user/private/engines/llama-server"
	rssBytes := rssGiB * float64(1<<30)
	availBytes := 20.5 * float64(1<<30)
	p50 := 2410.0
	p95 := 6840.0
	catIDs := []string{"instruction", "extraction", "qa", "math", "classification", "structured"}
	catSlice := make([]core.ReportCategory, 0, len(catIDs))
	for i, cid := range catIDs {
		p, d := cats[i], int64(20)
		catSlice = append(catSlice, core.ReportCategory{
			ID:    cid,
			Label: cid,
			Rate:  core.ReportCounts{Numerator: &p, Denominator: &d},
		})
	}
	return core.ReportRun{
		Source:      core.ReportSource{RunID: id, Path: "/Users/secret-user/results/" + id},
		Model:       model,
		ContextSize: &ctx,
		Facets:      core.ReportFacets{BundleLabel: "zh-core · 1.0"},
		Profile: core.ReportProfile{
			Engine: core.ReportEngine{
				BinaryPath: &binPath,
				Adapter:    engine,
				Backend:    backend,
			},
			Machine: core.ReportMachine{
				CPU:              &cpu,
				MemoryTotalBytes: &memTotal,
			},
		},
		Summary: inferyard.StudioSummary{
			CompletionRate: core.ReportCounts{Numerator: &total, Denominator: &total},
			StopReason:     "completed",
		},
		Dashboard: core.ReportDashboard{
			Quality: core.ReportQuality{
				StudioCounts: core.ReportCounts{Numerator: &passed, Denominator: &total},
				Complete:     true,
			},
			Categories:                   catSlice,
			Latency:                      core.ReportLatency{P50: &p50, P95: &p95},
			SampledPeakRSSBytes:          &rssBytes,
			SampledMinimumAvailableBytes: &availBytes,
			Throughput: &core.ReportThroughput{
				DecodeTokensPerSecond: &decodeTPS,
				OutputTokensPerSecond: &outputTPS,
			},
		},
	}
}

func sampleBatchRuns() []core.ReportRun {
	return []core.ReportRun{
		sampleShareCardRun("20261204T080000Z-qwen4", "Qwen4-35B-A3B-Q4_K_M", "llama.cpp", "metal", 103, 120, 64.0, 37.3, 30.7, [6]int64{19, 18, 18, 18, 18, 12}),
		sampleShareCardRun("20261204T081000Z-qwen36", "Qwen3.6-35B-A3B-8bit", "mlx-lm", "metal", 104, 120, 31.3, 31.3, 25.6, [6]int64{20, 20, 20, 20, 20, 4}),
		sampleShareCardRun("20261204T082000Z-qwen80", "Qwen3-Next-80B-A3B-4bit", "mlx-lm", "metal", 103, 120, 34.3, 34.3, 16.7, [6]int64{20, 20, 20, 20, 20, 3}),
		sampleShareCardRun("20261204T083000Z-glm53", "GLM-5.3-Flash-152E-IQ2", "llama.cpp", "metal", 102, 120, 20.9, 17.8, 51.7, [6]int64{17, 19, 20, 20, 20, 6}),
	}
}

func TestDeriveShareCardPaletteFollowsAllStudioAccents(t *testing.T) {
	accents := []string{
		core.AccentCobalt,
		core.AccentIndigo,
		core.AccentTeal,
		core.AccentTerracotta,
		core.AccentMono,
	}
	seenLight := map[ui.Color]bool{}
	for _, accent := range accents {
		light := deriveShareCardPalette(accent, false)
		dark := deriveShareCardPalette(accent, true)
		if light.bg == dark.bg {
			t.Fatalf("accent %s produced identical light and dark backgrounds", accent)
		}
		if light.accent == light.bg || dark.accent == dark.bg {
			t.Fatalf("accent %s has invisible hero accent color", accent)
		}
		if seenLight[light.accent] {
			t.Fatalf("accent %s collided with another Studio accent", accent)
		}
		seenLight[light.accent] = true
	}
}

func TestShareCardRedactsPathsAndHandlesMissingMetrics(t *testing.T) {
	run := sampleBatchRuns()[0]
	run.Dashboard.Throughput = nil
	run.Dashboard.SampledPeakRSSBytes = nil
	run.Dashboard.Latency.P50 = nil

	spec := buildSingleRunShareCard(l10n.LanguageZhHans, run, "")
	joined := strings.Join([]string{spec.Kicker, spec.Title, spec.Subtitle, spec.Hardware, spec.BundleLabel, spec.SuggestedFilename}, " ")
	if strings.Contains(joined, "secret-user") || strings.Contains(joined, "/Users/") {
		t.Fatalf("share card spec leaked local path: %q", joined)
	}
	if spec.Entries[0].DecodeTPS != nil || spec.Entries[0].OutputTPS != nil || spec.Entries[0].PeakMemGiB != nil {
		t.Fatalf("missing metrics must remain nil instead of zero: %+v", spec.Entries[0])
	}

	opts := shareCardOptions{
		Template:     shareTemplateSingle,
		Ratio:        shareRatioLandscape,
		ThemeMode:    core.ThemeLight,
		Accent:       core.AccentCobalt,
		HideHardware: true,
		Locale:       l10n.LanguageZhHans,
	}
	if got := shareCardHardwareText(spec, opts, l10n.LanguageZhHans); strings.Contains(got, "M5 Pro") {
		t.Fatalf("HideHardware must suppress hardware model, got %q", got)
	}
	pngBytes, img, err := renderShareCardPNG(spec, opts)
	if err != nil {
		t.Fatalf("render with missing metrics failed: %v", err)
	}
	if len(pngBytes) == 0 || img.Bounds().Dx() != shareCardCanvasWidth(shareRatioLandscape)*int(shareCardRenderScale) {
		t.Fatalf("unexpected PNG output bounds: %v", img.Bounds())
	}
}

func TestShareCardRenderAllFourTemplatesAndRatios(t *testing.T) {
	spec := buildBatchReportShareCard(l10n.LanguageZhHans, sampleBatchRuns(), 0, "")
	if len(spec.AllowedTemplates) != 4 {
		t.Fatalf("expected all 4 templates for batch report with 4 runs, got %v", spec.AllowedTemplates)
	}

	cases := []struct {
		name   string
		tpl    shareCardTemplate
		ratio  shareCardRatio
		accent string
		theme  string
	}{
		{"qwen-grid-landscape-cobalt-light", shareTemplateQwenGrid, shareRatioLandscape, core.AccentCobalt, core.ThemeLight},
		{"qwen-grid-portrait-indigo-dark", shareTemplateQwenGrid, shareRatioPortrait, core.AccentIndigo, core.ThemeDark},
		{"pareto-landscape-teal-light", shareTemplatePareto, shareRatioLandscape, core.AccentTeal, core.ThemeLight},
		{"single-landscape-terracotta-light", shareTemplateSingle, shareRatioLandscape, core.AccentTerracotta, core.ThemeLight},
		{"leaderboard-portrait-mono-dark", shareTemplateLeaderboard, shareRatioPortrait, core.AccentMono, core.ThemeDark},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := shareCardOptions{
				Template:  tc.tpl,
				Ratio:     tc.ratio,
				ThemeMode: tc.theme,
				Accent:    tc.accent,
				Locale:    l10n.LanguageZhHans,
			}
			raw, img, err := renderShareCardPNG(spec, opts)
			if err != nil {
				t.Fatalf("renderShareCardPNG failed: %v", err)
			}
			decoded, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("invalid PNG bytes: %v", err)
			}
			wantW := shareCardCanvasWidth(tc.ratio) * int(shareCardRenderScale)
			if decoded.Bounds().Dx() != wantW {
				t.Fatalf("expected PNG width %d, got %d", wantW, decoded.Bounds().Dx())
			}
			if decoded.Bounds().Dy() < shareCardMinHeight*int(shareCardRenderScale) ||
				decoded.Bounds().Dy() >= shareCardProbeHeight*int(shareCardRenderScale) {
				t.Fatalf("adaptive height measurement failed: got %d px", decoded.Bounds().Dy())
			}
			// Verify canvas is not uniform solid color.
			first := img.RGBAAt(0, 0)
			diffPixels := 0
			for y := 0; y < img.Bounds().Dy(); y += 8 {
				for x := 0; x < img.Bounds().Dx(); x += 8 {
					if img.RGBAAt(x, y) != first {
						diffPixels++
					}
				}
			}
			if diffPixels < 50 {
				t.Fatalf("rendered PNG looks blank (%d non-bg samples)", diffPixels)
			}
		})
	}
}

func TestComputeParetoPointsFrontier(t *testing.T) {
	spec := buildBatchReportShareCard(l10n.LanguageEn, sampleBatchRuns(), 0, "")
	pts := computeParetoPoints(spec.Entries)
	paretoNames := map[string]bool{}
	for _, pt := range pts {
		if pt.pareto {
			paretoNames[pt.entry.Name] = true
		}
	}
	// Qwen4 (85.8%, 64.0 tok/s) and Qwen3.6 (86.7%, 31.3 tok/s) dominate Qwen3-Next (85.8%, 34.3) and GLM-5.3 (85.0%, 20.9).
	if !paretoNames["Qwen4-35B-A3B-Q4_K_M"] || !paretoNames["Qwen3.6-35B-A3B-8bit"] {
		t.Fatalf("expected Qwen4 and Qwen3.6 on Pareto frontier, got %v", paretoNames)
	}
	if paretoNames["GLM-5.3-Flash-152E-IQ2"] || paretoNames["Qwen3-Next-80B-A3B-4bit"] {
		t.Fatalf("dominated models must not be marked Pareto optimal: %v", paretoNames)
	}
}

func TestShareCardCompareSweepAndSpeedBuilders(t *testing.T) {
	passedA, validA, passedB, validB := int64(104), int64(120), int64(103), int64(120)
	rateA, rateB := float64(104)/120, float64(103)/120
	decA, decB := 31.3, 64.0
	cmpSpec := buildCompareShareCard(l10n.LanguageEn, &core.ReportComparison{
		LeftRef:      "left",
		RightRef:     "right",
		LeftBackend:  "metal",
		RightBackend: "metal",
		Runs: []core.ReportCompareRun{{
			LeftModel:   "Qwen3.6-35B-A3B",
			RightModel:  "Qwen4-35B-A3B",
			SpeedMetric: "decode",
			Left:        &core.ReportCompareMetrics{Passed: &passedA, Valid: &validA, Rate: &rateA, DecodeTokensPerSecond: &decA},
			Right:       &core.ReportCompareMetrics{Passed: &passedB, Valid: &validB, Rate: &rateB, DecodeTokensPerSecond: &decB},
		}},
	}, "Report A", "Report B", "Apple M5 Pro · 64 GB")
	if len(cmpSpec.Entries) != 2 || cmpSpec.DefaultTemplate != shareTemplateQwenGrid {
		t.Fatalf("unexpected compare spec: %+v", cmpSpec)
	}
	if _, _, err := renderShareCardPNG(cmpSpec, shareCardOptions{Template: shareTemplateQwenGrid, Accent: core.AccentCobalt, Locale: l10n.LanguageEn}); err != nil {
		t.Fatalf("render compare card failed: %v", err)
	}

	recIdx := 0
	sweepSpec := buildSweepShareCard(l10n.LanguageEn, core.SweepRecord{
		Bundle: "zh-core",
		Family: "llama.cpp",
		Base:   core.StandaloneStartRequest{Model: "Qwen4-35B-A3B"},
		Recommendation: &core.SweepRecommendation{Index: &recIdx},
		Items: []core.SweepItem{
			{
				SweepPlanItem: core.SweepPlanItem{Index: 0, Status: core.SweepItemDone, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "on"}},
				Metrics:       &core.ReportCompareMetrics{Passed: &passedB, Valid: &validB, Rate: &rateB, DecodeTokensPerSecond: &decB},
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 1, Status: core.SweepItemDone, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "off"}},
				Metrics:       &core.ReportCompareMetrics{Passed: &passedA, Valid: &validA, Rate: &rateA, DecodeTokensPerSecond: &decA},
			},
		},
	})
	if len(sweepSpec.Entries) != 2 || sweepSpec.DefaultTemplate != shareTemplateLeaderboard {
		t.Fatalf("unexpected sweep spec: %+v", sweepSpec)
	}
	if _, _, err := renderShareCardPNG(sweepSpec, shareCardOptions{Template: shareTemplateLeaderboard, Accent: core.AccentIndigo, Locale: l10n.LanguageEn}); err != nil {
		t.Fatalf("render sweep card failed: %v", err)
	}

	pre, dec, sec := 412.6, 31.4, 155.1
	task := &speedTask{
		id:      "spd-1",
		model:   "Qwen3.6-35B-A3B",
		engine:  "vllm-metal",
		context: 65536,
		summary: &speedSample{prefill: &pre, decode: &dec, seconds: &sec},
		samples: []speedSample{{prefill: &pre, decode: &dec, seconds: &sec}},
	}
	speedSpec := buildSpeedShareCard(l10n.LanguageZhHans, task, nil, "Apple M5 Pro · 64 GB")
	if !speedSpec.IsSpeedCard || len(speedSpec.Entries) != 1 {
		t.Fatalf("unexpected speed spec: %+v", speedSpec)
	}
	if _, _, err := renderShareCardPNG(speedSpec, shareCardOptions{Template: shareTemplateSingle, Accent: core.AccentTeal, Locale: l10n.LanguageZhHans}); err != nil {
		t.Fatalf("render speed card failed: %v", err)
	}
}

func TestShareCardDialogFollowsStudioAccentAndExportsViaSink(t *testing.T) {
	prevAccent := activeAccent()
	defer setActiveAccent(prevAccent)
	setActiveAccent(core.AccentCobalt)

	sink := &stubShareCardSink{}
	s := &viewState{
		selected:      "reports",
		loaded:        true,
		shareCardSink: sink,
		openedReport: &reportViewState{
			reference: "batch-1",
			index:     &core.ReportIndex{Runs: sampleBatchRuns()},
		},
	}

	spec := buildBatchReportShareCard(l10n.LanguageZhHans, sampleBatchRuns(), 0, "")
	s.openShareCard(nil, spec)
	if s.shareCard == nil || !s.shareCard.open || len(s.shareCard.pngBytes) == 0 || s.shareCard.preview == nil {
		t.Fatalf("expected open share card dialog with rendered preview bitmap")
	}

	// Switch Studio accent and verify the dialog automatically re-syncs on next frame.
	setActiveAccent(core.AccentTerracotta)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Themed(c, studioTheme(c)).Fill().Children(func() {
			s.shareCardDialog(c)
		})
	}, 1120, 800)
	if s.shareCard.opts.Accent != core.AccentTerracotta {
		t.Fatalf("expected share card accent to track active Studio accent %q, got %q", core.AccentTerracotta, s.shareCard.opts.Accent)
	}

	copyLabel := l10n.T(l10n.CurrentLocale(), "share_card.dialog.copy")
	if err := tt.Click(copyLabel); err != nil {
		t.Fatalf("failed to click copy button %q: %v", copyLabel, err)
	}
	if len(sink.copied) != 1 || len(sink.copied[0]) == 0 {
		t.Fatalf("expected 1 copied PNG via sink, got %d", len(sink.copied))
	}

	saveLabel := l10n.T(l10n.CurrentLocale(), "share_card.dialog.save")
	if err := tt.Click(saveLabel); err != nil {
		t.Fatalf("failed to click save button %q: %v", saveLabel, err)
	}
	if len(sink.saved) != 1 || !strings.HasSuffix(sink.saved[0], ".png") {
		t.Fatalf("expected 1 saved PNG via sink, got %v", sink.saved)
	}

	s.closeShareCard()
	if s.shareCard.open || s.shareCard.preview != nil || s.shareCard.pngBytes != nil {
		t.Fatalf("closing share card must release preview bitmap and PNG bytes")
	}
}

func TestShareCardHeaderActionAcrossReportSurfaces(t *testing.T) {
	exportLabel := l10n.T(l10n.CurrentLocale(), "share_card.action.export")
	passed, total, dec := int64(103), int64(120), 64.0
	rate := float64(passed) / float64(total)

	// 1. Opened Report Detail -> clicking header action opens share card modal.
	s := &viewState{
		selected: "reports",
		loaded:   true,
		openedReport: &reportViewState{
			reference: "batch-1",
			index:     &core.ReportIndex{Runs: sampleBatchRuns()},
		},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Themed(c, studioTheme(c)).Fill().Children(func() {
			s.shellContentTitle(c, nil)
		})
	}, 900, 80)
	if err := tt.Click(exportLabel); err != nil {
		t.Fatalf("report detail header missing export button %q: %v", exportLabel, err)
	}
	if s.shareCard == nil || !s.shareCard.open {
		t.Fatalf("expected report header export button to open share card dialog")
	}

	// 2. Compare view header exposes export button.
	s2 := &viewState{
		selected: "reports",
		loaded:   true,
		nodes: nodeViewState{
			compareOpen: true,
			comparison: &core.ReportComparison{
				LeftRef:  "a",
				RightRef: "b",
				Runs: []core.ReportCompareRun{{
					LeftModel:  "ModelA",
					RightModel: "ModelB",
					Left:       &core.ReportCompareMetrics{Passed: &passed, Valid: &total, Rate: &rate, DecodeTokensPerSecond: &dec},
					Right:      &core.ReportCompareMetrics{Passed: &passed, Valid: &total, Rate: &rate, DecodeTokensPerSecond: &dec},
				}},
			},
		},
	}
	tt2 := ui.NewTester(func(c *ui.Context) {
		ui.Themed(c, studioTheme(c)).Fill().Children(func() {
			s2.shellContentTitle(c, nil)
		})
	}, 900, 80)
	if err := tt2.Click(exportLabel); err != nil {
		t.Fatalf("compare header missing export button %q: %v", exportLabel, err)
	}
	if s2.shareCard == nil || !s2.shareCard.open {
		t.Fatalf("expected compare header export button to open share card dialog")
	}

	// 3. Context Speed Result header exposes export button.
	pre, sec := 410.0, 150.0
	s3 := &viewState{
		selected: "reports",
		loaded:   true,
		speed: &speedWorkspace{
			opened: &speedTask{
				id:      "spd-1",
				model:   "Qwen3.6-35B-A3B",
				engine:  "vllm-metal",
				context: 65536,
				summary: &speedSample{prefill: &pre, decode: &dec, seconds: &sec},
			},
		},
	}
	tt3 := ui.NewTester(func(c *ui.Context) {
		ui.Themed(c, studioTheme(c)).Fill().Children(func() {
			s3.shellContentTitle(c, nil)
		})
	}, 900, 80)
	if err := tt3.Click(exportLabel); err != nil {
		t.Fatalf("speed header missing export button %q: %v", exportLabel, err)
	}
	if s3.shareCard == nil || !s3.shareCard.open || !s3.shareCard.spec.IsSpeedCard {
		t.Fatalf("expected speed header export button to open speed share card dialog")
	}

	// 4. Sweep Result header exposes export button when at least one item succeeded.
	s4 := &viewState{
		selected: "benchmarks",
		loaded:   true,
		sweeps: []core.SweepRecord{{
			ID:     "sw-1",
			State:  core.SweepStateCompleted,
			Family: "llama.cpp",
			Base:   core.StandaloneStartRequest{Model: "Qwen4-35B-A3B"},
			Items: []core.SweepItem{{
				SweepPlanItem: core.SweepPlanItem{Index: 0, Status: core.SweepItemDone},
				Metrics:       &core.ReportCompareMetrics{Passed: &passed, Valid: &total, Rate: &rate, DecodeTokensPerSecond: &dec},
			}},
		}},
		sweepResult: &sweepResultState{openedID: "sw-1"},
	}
	tt4 := ui.NewTester(func(c *ui.Context) {
		ui.Themed(c, studioTheme(c)).Fill().Children(func() {
			s4.shellContentTitle(c, nil)
		})
	}, 900, 80)
	if err := tt4.Click(exportLabel); err != nil {
		t.Fatalf("sweep header missing export button %q: %v", exportLabel, err)
	}
	if s4.shareCard == nil || !s4.shareCard.open {
		t.Fatalf("expected sweep header export button to open share card dialog")
	}
}
