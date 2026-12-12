package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestShareCardDialogFollowsStudioAccentAndExportsViaSink(t *testing.T) {
	prevAccent := activeAccent()
	defer setActiveAccent(prevAccent)
	setActiveAccent(core.AccentCobalt)

	sink := &stubShareCardSink{}
	s := &viewState{
		navigationViewState: navigationViewState{selected: "reports"},
		refreshRuntimeState: refreshRuntimeState{loaded: true},
		reportsViewState:    reportsViewState{shareCardSink: sink, openedReport: &reportViewState{reference: "batch-1", index: &core.ReportIndex{Runs: sampleBatchRuns()}}},
	}
	s.openShareCard(nil, buildBatchReportShareCard(l10n.LanguageZhHans, sampleBatchRuns(), 0, ""))
	if s.shareCard == nil || !s.shareCard.open || len(s.shareCard.pngBytes) == 0 || s.shareCard.preview == nil {
		t.Fatal("expected open share card dialog with rendered preview bitmap")
	}
	setActiveAccent(core.AccentTerracotta)
	tt := renderThemed(func(c *ui.Context) { s.shareCardDialog(c) }, 1120, 800)
	if s.shareCard.opts.Accent != core.AccentTerracotta {
		t.Fatalf("accent = %q, want %q", s.shareCard.opts.Accent, core.AccentTerracotta)
	}
	click(t, tt, l10n.T(l10n.CurrentLocale(), "share_card.dialog.copy"))
	if len(sink.copied) != 1 || len(sink.copied[0]) == 0 {
		t.Fatalf("expected 1 copied PNG via sink, got %d", len(sink.copied))
	}
	click(t, tt, l10n.T(l10n.CurrentLocale(), "share_card.dialog.save"))
	if len(sink.saved) != 1 || !strings.HasSuffix(sink.saved[0], ".png") {
		t.Fatalf("expected 1 saved PNG via sink, got %v", sink.saved)
	}
	s.closeShareCard()
	if s.shareCard.open || s.shareCard.preview != nil || s.shareCard.pngBytes != nil {
		t.Fatal("closing share card must release preview bitmap and PNG bytes")
	}
}

func TestShareCardDialogTemplateRatioAndExport(t *testing.T) {
	sink := &stubShareCardSink{}
	s := &viewState{
		navigationViewState: navigationViewState{selected: "reports"},
		refreshRuntimeState: refreshRuntimeState{loaded: true},
		reportsViewState:    reportsViewState{shareCardSink: sink, openedReport: &reportViewState{reference: "batch-1", index: &core.ReportIndex{Runs: sampleBatchRuns()}}},
	}
	s.openShareCard(nil, buildBatchReportShareCard(l10n.LanguageZhHans, sampleBatchRuns(), 0, "Apple M4 Pro · 64 GB"))
	if s.shareCard == nil || !s.shareCard.open || len(s.shareCard.pngBytes) == 0 || s.shareCard.preview == nil {
		t.Fatal("expected share card dialog open with rendered PNG")
	}
	tt := renderThemed(func(c *ui.Context) { s.shareCardDialog(c) }, 1280, 900)
	click(t, tt, l10n.TR("share_card.template.pareto"))
	tt.Frame()
	if s.shareCard.opts.Template != shareTemplatePareto {
		t.Fatalf("expected pareto template, got %v", s.shareCard.opts.Template)
	}
	click(t, tt, l10n.TR("share_card.ratio.portrait"))
	tt.Frame()
	wantW := shareCardCanvasWidth(shareRatioPortrait) * int(shareCardRenderScale)
	if s.shareCard.opts.Ratio != shareRatioPortrait || s.shareCard.imgW != wantW {
		t.Fatalf("expected portrait (%d px), got ratio=%v imgW=%d", wantW, s.shareCard.opts.Ratio, s.shareCard.imgW)
	}
	click(t, tt, l10n.TR("share_card.dialog.copy"))
	tt.Frame()
	click(t, tt, l10n.TR("share_card.dialog.save"))
	tt.Frame()
	if len(sink.copied) != 1 || len(sink.saved) != 1 || !strings.HasSuffix(sink.saved[0], ".png") {
		t.Fatalf("expected copy and save sink deliveries, got copied=%d saved=%v", len(sink.copied), sink.saved)
	}
	if len(s.pendingToasts) == 0 && s.activeToastID == "" {
		t.Fatal("expected copy/save toast feedback")
	}
}

func TestShareCardHeaderActionAcrossReportSurfaces(t *testing.T) {
	exportLabel := l10n.T(l10n.CurrentLocale(), "share_card.action.export")
	m := &core.ReportCompareMetrics{Passed: ptr(int64(103)), Valid: ptr(int64(120)), Rate: ptr(103.0 / 120), DecodeTokensPerSecond: ptr(64.0)}
	for _, tc := range []struct {
		name      string
		state     *viewState
		wantSpeed bool
	}{
		{"report", &viewState{navigationViewState: navigationViewState{selected: "reports"}, refreshRuntimeState: refreshRuntimeState{loaded: true}, reportsViewState: reportsViewState{openedReport: &reportViewState{reference: "batch-1", index: &core.ReportIndex{Runs: sampleBatchRuns()}}}}, false},
		{"compare", &viewState{navigationViewState: navigationViewState{selected: "reports"}, refreshRuntimeState: refreshRuntimeState{loaded: true}, nodes: nodeViewState{compareOpen: true, comparison: &core.ReportComparison{LeftRef: "a", RightRef: "b", Runs: []core.ReportCompareRun{{LeftModel: "ModelA", RightModel: "ModelB", Left: m, Right: m}}}}}, false},
		{"speed", &viewState{navigationViewState: navigationViewState{selected: "reports"}, refreshRuntimeState: refreshRuntimeState{loaded: true}, benchmarksViewState: benchmarksViewState{speed: &speedWorkspace{opened: &speedTask{id: "spd-1", model: "Qwen3.6-35B-A3B", engine: "vllm-metal", context: 65536, summary: &speedSample{prefill: ptr(410.0), decode: ptr(64.0), seconds: ptr(150.0)}}}}}, true},
		{"sweep", &viewState{navigationViewState: navigationViewState{selected: "benchmarks"}, refreshRuntimeState: refreshRuntimeState{loaded: true}, sweepsViewState: sweepsViewState{sweeps: []core.SweepRecord{{ID: "sw-1", State: core.SweepStateCompleted, Family: "llama.cpp", Base: core.StandaloneStartRequest{Model: "Qwen4-35B-A3B"}, Items: []core.SweepItem{{SweepPlanItem: core.SweepPlanItem{Index: 0, Status: core.SweepItemDone}, Metrics: m}}}}, sweepResult: &sweepResultState{openedID: "sw-1"}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt := renderThemed(func(c *ui.Context) { tc.state.shellContentTitle(c, nil) }, 900, 80)
			click(t, tt, exportLabel)
			if tc.state.shareCard == nil || !tc.state.shareCard.open || tc.state.shareCard.spec.IsSpeedCard != tc.wantSpeed {
				t.Fatalf("%s header export state invalid: %+v", tc.name, tc.state.shareCard)
			}
		})
	}
}

func TestShareCardCompareRedactsHostnamesPathsAndHardware(t *testing.T) {
	m := &core.ReportCompareMetrics{Passed: ptr(int64(103)), Valid: ptr(int64(120)), Rate: ptr(103.0 / 120), DecodeTokensPerSecond: ptr(64.0)}
	spec := buildCompareShareCard(l10n.LanguageZhHans, &core.ReportComparison{
		LeftRef: "remote:node-secret-host/report-1", RightRef: "local-report-2", LeftBackend: "cuda", RightBackend: "metal",
		Runs: []core.ReportCompareRun{{LeftModel: "/Users/alice/private/Qwen4-35B-A3B.gguf", RightModel: `C:\Users\bob\models\Qwen4-35B-A3B.gguf`, SpeedMetric: "decode", Left: m, Right: m}},
		Cases: []core.ReportCompareCase{
			{CaseID: "c1", Left: &core.ReportRequest{CategoryLabel: "math", State: "completed", Quality: ptr("pass")}, Right: &core.ReportRequest{CategoryLabel: "math", State: "failed"}},
			{CaseID: "c2", Left: &core.ReportRequest{CategoryLabel: "math", State: "failed"}, Right: &core.ReportRequest{CategoryLabel: "math", State: "completed", Quality: ptr("pass")}},
		},
	})
	allText := strings.Join([]string{spec.Title, spec.Subtitle, spec.Hardware, spec.SuggestedFilename, spec.Entries[0].Name, spec.Entries[0].Subtitle, spec.Entries[1].Name, spec.Entries[1].Subtitle}, " ")
	for _, forbidden := range []string{"secret-host", "alice", "bob", "/Users/", `C:\Users`} {
		if strings.Contains(allText, forbidden) {
			t.Fatalf("compare share card leaked %q in %q", forbidden, allText)
		}
	}
	if spec.Hardware != "" || spec.Entries[0].Name == spec.Entries[1].Name {
		t.Fatalf("unexpected hardware=%q or duplicate names %q/%q", spec.Hardware, spec.Entries[0].Name, spec.Entries[1].Name)
	}
	for i, e := range spec.Entries {
		if len(e.Categories) != 1 || e.Categories[0].Passed != 1 || e.Categories[0].Total != 2 {
			t.Fatalf("entry %d category missed failed request: %+v", i, e.Categories)
		}
	}
}

func TestShareCardPreservesCategoryDenominatorsAndUnscoredDash(t *testing.T) {
	run := sampleBatchRuns()[0]
	run.Dashboard.Categories = []core.ReportCategory{
		{ID: "math", Label: "数学计算", Rate: core.ReportCounts{Numerator: ptr(int64(3)), Denominator: ptr(int64(8))}},
		{ID: "qa", Label: "知识问答", Rate: core.ReportCounts{Numerator: ptr(int64(4)), Denominator: ptr(int64(5))}},
		{ID: "classification", Label: "文本分类", Rate: core.ReportCounts{Numerator: ptr(int64(2)), Denominator: ptr(int64(4))}},
		{ID: "extraction", Label: "信息提取", Rate: core.ReportCounts{Numerator: ptr(int64(0)), Denominator: ptr(int64(4))}},
	}
	spec := buildSingleRunShareCard(l10n.LanguageZhHans, run, "")
	opts := shareCardOptions{Template: shareTemplateSingle, Accent: core.AccentCobalt, Locale: l10n.LanguageZhHans}
	if _, _, err := renderShareCardPNG(spec, opts); err != nil {
		t.Fatalf("render mixed-denominator single card failed: %v", err)
	}
	renderCard := func(sp shareCardSpec, opts shareCardOptions) *ui.Tester {
		return ui.NewTesterWith(func(c *ui.Context) { renderShareCardView(c, sp, opts, nil) }, 1120, 900, ui.TesterOptions{})
	}
	mixed := renderCard(spec, opts)
	requireTexts(t, mixed, "3 / 8", "4 / 5", "2 / 4", "0 / 4", l10n.T(l10n.LanguageZhHans, "share_card.unit.score_pct"))
	if requireFind(t, mixed, "2 / 4").Y >= requireFind(t, mixed, "3 / 8").Y {
		t.Fatal("2/4 must plot higher than 3/8 when category totals differ")
	}
	zeroY := requireFind(t, mixed, "0 / 4").Y
	for i := range run.Dashboard.Categories {
		run.Dashboard.Categories[i].Rate.Numerator = ptr(int64(0))
	}
	zero := renderCard(buildSingleRunShareCard(opts.Locale, run, ""), opts)
	requireTexts(t, zero, "0 / 8", "0 / 5", "0 / 4")
	if requireFind(t, zero, "0 / 4").Y >= zeroY {
		t.Fatal("all-zero categories must keep the counts without reserving empty chart space")
	}

	unscored := sampleBatchRuns()[0]
	unscored.Dashboard.Quality = core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: ptr(int64(0)), Denominator: ptr(int64(0))}}
	unscored.Dashboard.Categories = nil
	unscoredSpec := buildSingleRunShareCard(l10n.LanguageZhHans, unscored, "")
	requireNoTexts(t, renderCard(unscoredSpec, shareCardOptions{Template: shareTemplateSingle, Accent: core.AccentCobalt, Locale: l10n.LanguageZhHans}), "0/0", "0 / 0")
	requireNoTexts(t, renderCard(unscoredSpec, shareCardOptions{Template: shareTemplateLeaderboard, Accent: core.AccentCobalt, HideHardware: true, Locale: l10n.LanguageZhHans}), "0/0", "本地设备")
}

func TestShareCardNeverMixesDecodeAndOutputSpeed(t *testing.T) {
	entries := []shareCardEntry{
		{Name: "RunA", ScorePct: ptr(85.8), DecodeTPS: ptr(64.0), OutputTPS: ptr(37.3)},
		{Name: "RunB", ScorePct: ptr(85.8), OutputTPS: ptr(45.0)},
	}
	if got := shareCardBatchSpeedMetric(entries); got != "output" {
		t.Fatalf("mixed decode/output entries must unify on output, got %q", got)
	}
	for _, pt := range computeParetoPoints(shareCardParetoEntries(entries)) {
		if (pt.entry.Name == "RunA" && pt.pareto) || (pt.entry.Name == "RunB" && !pt.pareto) {
			t.Fatalf("wrong Pareto classification for %s: %+v", pt.entry.Name, pt)
		}
	}
	onlyDecode := []shareCardEntry{{Name: "WithDecode", ScorePct: ptr(85.8), DecodeTPS: ptr(64.0)}, {Name: "NoSpeed", ScorePct: ptr(85.8)}}
	if visible, metric := shareCardParetoEntries(onlyDecode); metric != "decode" || len(visible) != 1 {
		t.Fatal("decode-only Pareto filtering mismatch")
	}
}

func TestShareCardRemoteHardwareAndAsyncDialogIsolation(t *testing.T) {
	s := &viewState{
		refreshRuntimeState: refreshRuntimeState{device: core.DeviceResponse{Snapshot: json.RawMessage(`{"hardware":{"cpu_model":"Local M5 Pro","memory_total_bytes":68719476736}}`)}},
		nodes: nodeViewState{snapshots: []core.NodeSnapshot{{
			Record:         core.NodeRecord{NodeID: "node-linux"},
			DeviceSnapshot: core.DeviceResponse{Snapshot: json.RawMessage(`{"hardware":{"cpu_model":"AMD EPYC 9354","memory_total_bytes":137438953472}}`)},
		}}},
	}
	if got := s.shareCardHardwareForNode("node-linux"); !strings.Contains(got, "EPYC") || strings.Contains(got, "M5 Pro") {
		t.Fatalf("remote node hardware resolved wrongly: %q", got)
	}
	if got := s.shareCardHardwareForNode("node-unknown"); got != "" {
		t.Fatalf("unknown remote node must not fall back to local hardware, got %q", got)
	}
	ch := make(chan func(), 4)
	s.updateWindow = func(fn func()) { ch <- fn }
	s.openShareCard(nil, buildSingleRunShareCard(l10n.LanguageZhHans, sampleBatchRuns()[0], ""))
	stA, cbA := s.shareCard, <-ch
	s.closeShareCard()
	s.openShareCard(nil, buildSingleRunShareCard(l10n.LanguageZhHans, sampleBatchRuns()[1], ""))
	stB := s.shareCard
	if stA == stB || stA.renderSeq != stB.renderSeq {
		t.Fatal("expected distinct dialog instances with matching initial renderSeq")
	}
	cbA()
	if !stB.rendering || stB.pngBytes != nil || stB.preview != nil {
		t.Fatalf("stale callback from dialog A overwrote dialog B: rendering=%v bytes=%d", stB.rendering, len(stB.pngBytes))
	}
	(<-ch)()
	if stB.rendering || len(stB.pngBytes) == 0 || stB.preview == nil {
		t.Fatal("expected dialog B real callback to populate preview bitmap")
	}
}
