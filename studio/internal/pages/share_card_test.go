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

func (s *stubShareCardSink) SavePNG(_ *mygo.Window, _, defaultName string, _ []byte) (string, bool, error) {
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
	catIDs := []string{"instruction", "extraction", "qa", "math", "classification", "structured"}
	catSlice := make([]core.ReportCategory, len(catIDs))
	for i, cid := range catIDs {
		catSlice[i] = core.ReportCategory{ID: cid, Label: cid, Rate: core.ReportCounts{Numerator: ptr(cats[i]), Denominator: ptr(int64(20))}}
	}
	return core.ReportRun{
		Source:      core.ReportSource{RunID: id, Path: "/Users/secret-user/results/" + id},
		Model:       model,
		ContextSize: ptr(int64(8192)),
		Facets:      core.ReportFacets{BundleLabel: "zh-core · 1.0"},
		Profile: core.ReportProfile{
			Engine:  core.ReportEngine{BinaryPath: ptr("/Users/secret-user/private/engines/llama-server"), Adapter: engine, Backend: backend},
			Machine: core.ReportMachine{CPU: ptr("Apple M5 Pro"), MemoryTotalBytes: ptr(int64(64) << 30)},
		},
		Summary: inferyard.StudioSummary{CompletionRate: core.ReportCounts{Numerator: &total, Denominator: &total}, StopReason: "completed"},
		Dashboard: core.ReportDashboard{
			Quality:                      core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: &passed, Denominator: &total}, Complete: true},
			Categories:                   catSlice,
			Latency:                      core.ReportLatency{P50: ptr(2410.0), P95: ptr(6840.0)},
			SampledPeakRSSBytes:          ptr(rssGiB * float64(1<<30)),
			SampledMinimumAvailableBytes: ptr(20.5 * float64(1<<30)),
			Throughput:                   &core.ReportThroughput{DecodeTokensPerSecond: &decodeTPS, OutputTokensPerSecond: &outputTPS},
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
	seenLight := map[ui.Color]bool{}
	for _, accent := range []string{core.AccentCobalt, core.AccentIndigo, core.AccentTeal, core.AccentTerracotta, core.AccentMono} {
		light, dark := deriveShareCardPalette(accent, false), deriveShareCardPalette(accent, true)
		if light.bg == dark.bg || light.accent == light.bg || dark.accent == dark.bg || seenLight[light.accent] {
			t.Fatalf("accent %s invalid or collided: light=%+v dark=%+v", accent, light, dark)
		}
		seenLight[light.accent] = true
	}
}

func TestShareCardRedactsPathsAndHandlesMissingMetrics(t *testing.T) {
	run := sampleBatchRuns()[0]
	run.Dashboard.Throughput, run.Dashboard.SampledPeakRSSBytes, run.Dashboard.Latency.P50 = nil, nil, nil

	spec := buildSingleRunShareCard(l10n.LanguageZhHans, run, "")
	joined := strings.Join([]string{spec.Kicker, spec.Title, spec.Subtitle, spec.Hardware, spec.BundleLabel, spec.SuggestedFilename}, " ")
	if strings.Contains(joined, "secret-user") || strings.Contains(joined, "/Users/") {
		t.Fatalf("share card spec leaked local path: %q", joined)
	}
	if spec.Entries[0].DecodeTPS != nil || spec.Entries[0].OutputTPS != nil || spec.Entries[0].PeakMemGiB != nil {
		t.Fatalf("missing metrics must remain nil instead of zero: %+v", spec.Entries[0])
	}
	opts := shareCardOptions{Template: shareTemplateSingle, Ratio: shareRatioLandscape, ThemeMode: core.ThemeLight, Accent: core.AccentCobalt, HideHardware: true, Locale: l10n.LanguageZhHans}
	if got := shareCardHardwareText(spec, opts); strings.Contains(got, "M5 Pro") {
		t.Fatalf("HideHardware must suppress hardware model, got %q", got)
	}
	pngBytes, img, err := renderShareCardPNG(spec, opts)
	if err != nil || len(pngBytes) == 0 || img.Bounds().Dx() != shareCardCanvasWidth(shareRatioLandscape)*int(shareCardRenderScale) {
		t.Fatalf("render failed: err=%v len=%d bounds=%v", err, len(pngBytes), img.Bounds())
	}
}

func TestShareCardRenderAllFourTemplatesAndRatios(t *testing.T) {
	spec := buildBatchReportShareCard(l10n.LanguageZhHans, sampleBatchRuns(), 0, "")
	if len(spec.AllowedTemplates) != 4 {
		t.Fatalf("expected all 4 templates for batch report with 4 runs, got %v", spec.AllowedTemplates)
	}
	for _, tc := range []struct {
		name          string
		tpl           shareCardTemplate
		ratio         shareCardRatio
		accent, theme string
	}{
		{"qwen-grid-landscape-cobalt-light", shareTemplateQwenGrid, shareRatioLandscape, core.AccentCobalt, core.ThemeLight},
		{"qwen-grid-portrait-indigo-dark", shareTemplateQwenGrid, shareRatioPortrait, core.AccentIndigo, core.ThemeDark},
		{"pareto-landscape-teal-light", shareTemplatePareto, shareRatioLandscape, core.AccentTeal, core.ThemeLight},
		{"single-landscape-terracotta-light", shareTemplateSingle, shareRatioLandscape, core.AccentTerracotta, core.ThemeLight},
		{"leaderboard-portrait-mono-dark", shareTemplateLeaderboard, shareRatioPortrait, core.AccentMono, core.ThemeDark},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, img, err := renderShareCardPNG(spec, shareCardOptions{Template: tc.tpl, Ratio: tc.ratio, ThemeMode: tc.theme, Accent: tc.accent, Locale: l10n.LanguageZhHans})
			if err != nil {
				t.Fatalf("renderShareCardPNG failed: %v", err)
			}
			decoded, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("invalid PNG bytes: %v", err)
			}
			wantW := shareCardCanvasWidth(tc.ratio) * int(shareCardRenderScale)
			if decoded.Bounds().Dx() != wantW || decoded.Bounds().Dy() < shareCardMinHeight*int(shareCardRenderScale) || decoded.Bounds().Dy() >= shareCardProbeHeight*int(shareCardRenderScale) {
				t.Fatalf("unexpected PNG bounds: %v wantW=%d", decoded.Bounds(), wantW)
			}
			first, diff := img.RGBAAt(0, 0), 0
			for y := 0; y < img.Bounds().Dy(); y += 8 {
				for x := 0; x < img.Bounds().Dx(); x += 8 {
					if img.RGBAAt(x, y) != first {
						diff++
					}
				}
			}
			if diff < 50 {
				t.Fatalf("rendered PNG looks blank (%d non-bg samples)", diff)
			}
		})
	}
}

func TestComputeParetoPointsFrontier(t *testing.T) {
	spec := buildBatchReportShareCard(l10n.LanguageEn, sampleBatchRuns(), 0, "")
	pareto := map[string]bool{}
	for _, pt := range computeParetoPoints(shareCardParetoEntries(spec.Entries)) {
		if pt.pareto {
			pareto[pt.entry.Name] = true
		}
	}
	if !pareto["Qwen4-35B-A3B-Q4_K_M"] || !pareto["Qwen3.6-35B-A3B-8bit"] || pareto["GLM-5.3-Flash-152E-IQ2"] || pareto["Qwen3-Next-80B-A3B-4bit"] {
		t.Fatalf("unexpected Pareto frontier: %v", pareto)
	}
}

func TestShareCardCompareSweepAndSpeedBuilders(t *testing.T) {
	mA := &core.ReportCompareMetrics{Passed: ptr(int64(104)), Valid: ptr(int64(120)), Rate: ptr(104.0 / 120), DecodeTokensPerSecond: ptr(31.3)}
	mB := &core.ReportCompareMetrics{Passed: ptr(int64(103)), Valid: ptr(int64(120)), Rate: ptr(103.0 / 120), DecodeTokensPerSecond: ptr(64.0)}
	cmpSpec := buildCompareShareCard(l10n.LanguageEn, &core.ReportComparison{
		LeftRef: "left", RightRef: "right", LeftBackend: "metal", RightBackend: "metal",
		Runs: []core.ReportCompareRun{{LeftModel: "Qwen3.6-35B-A3B", RightModel: "Qwen4-35B-A3B", SpeedMetric: "decode", Left: mA, Right: mB}},
	})
	if len(cmpSpec.Entries) != 2 || cmpSpec.DefaultTemplate != shareTemplateQwenGrid {
		t.Fatalf("unexpected compare spec: %+v", cmpSpec)
	}
	if _, _, err := renderShareCardPNG(cmpSpec, shareCardOptions{Template: shareTemplateQwenGrid, Accent: core.AccentCobalt, Locale: l10n.LanguageEn}); err != nil {
		t.Fatalf("render compare card failed: %v", err)
	}

	sweepSpec := buildSweepShareCard(l10n.LanguageEn, core.SweepRecord{
		Bundle: "zh-core", Family: "llama.cpp", Base: core.StandaloneStartRequest{Model: "Qwen4-35B-A3B"},
		Recommendation: &core.SweepRecommendation{Index: ptr(0)},
		Items: []core.SweepItem{
			{SweepPlanItem: core.SweepPlanItem{Index: 0, Status: core.SweepItemDone, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "on"}}, Metrics: mB},
			{SweepPlanItem: core.SweepPlanItem{Index: 1, Status: core.SweepItemDone, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "off"}}, Metrics: mA},
		},
	})
	if len(sweepSpec.Entries) != 2 || sweepSpec.DefaultTemplate != shareTemplateLeaderboard {
		t.Fatalf("unexpected sweep spec: %+v", sweepSpec)
	}
	if _, _, err := renderShareCardPNG(sweepSpec, shareCardOptions{Template: shareTemplateLeaderboard, Accent: core.AccentIndigo, Locale: l10n.LanguageEn}); err != nil {
		t.Fatalf("render sweep card failed: %v", err)
	}

	sm := speedSample{prefill: ptr(412.6), decode: ptr(31.4), seconds: ptr(155.1)}
	speedSpec := buildSpeedShareCard(l10n.LanguageZhHans, &speedTask{id: "spd-1", model: "Qwen3.6-35B-A3B", engine: "vllm-metal", context: 65536, summary: &sm, samples: []speedSample{sm}}, "Apple M5 Pro · 64 GB")
	if !speedSpec.IsSpeedCard || len(speedSpec.Entries) != 1 {
		t.Fatalf("unexpected speed spec: %+v", speedSpec)
	}
	if _, _, err := renderShareCardPNG(speedSpec, shareCardOptions{Template: shareTemplateSingle, Accent: core.AccentTeal, Locale: l10n.LanguageZhHans}); err != nil {
		t.Fatalf("render speed card failed: %v", err)
	}
}
