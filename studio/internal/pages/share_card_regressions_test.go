package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestShareCardCompareRedactsHostnamesPathsAndHardware(t *testing.T) {
	passed, total, dec := int64(103), int64(120), 64.0
	rate := float64(passed) / float64(total)
	passStr := "pass"
	cmp := &core.ReportComparison{
		LeftRef:      "remote:node-secret-host/report-1",
		RightRef:     "local-report-2",
		LeftBackend:  "cuda",
		RightBackend: "metal",
		Runs: []core.ReportCompareRun{{
			LeftModel:   "/Users/alice/private/Qwen4-35B-A3B.gguf",
			RightModel:  `C:\Users\bob\models\Qwen4-35B-A3B.gguf`,
			SpeedMetric: "decode",
			Left:        &core.ReportCompareMetrics{Passed: &passed, Valid: &total, Rate: &rate, DecodeTokensPerSecond: &dec},
			Right:       &core.ReportCompareMetrics{Passed: &passed, Valid: &total, Rate: &rate, DecodeTokensPerSecond: &dec},
		}},
		Cases: []core.ReportCompareCase{
			{
				CaseID: "c1",
				Left:   &core.ReportRequest{CategoryLabel: "math", State: "completed", Quality: &passStr},
				Right:  &core.ReportRequest{CategoryLabel: "math", State: "failed", Quality: nil},
			},
			{
				CaseID: "c2",
				Left:   &core.ReportRequest{CategoryLabel: "math", State: "failed", Quality: nil},
				Right:  &core.ReportRequest{CategoryLabel: "math", State: "completed", Quality: &passStr},
			},
		},
	}

	spec := buildCompareShareCard(l10n.LanguageZhHans, cmp)
	allText := strings.Join([]string{
		spec.Title, spec.Subtitle, spec.Hardware, spec.SuggestedFilename,
		spec.Entries[0].Name, spec.Entries[0].Subtitle,
		spec.Entries[1].Name, spec.Entries[1].Subtitle,
	}, " ")
	for _, forbidden := range []string{"secret-host", "alice", "bob", "/Users/", `C:\Users`} {
		if strings.Contains(allText, forbidden) {
			t.Fatalf("compare share card leaked %q in %q", forbidden, allText)
		}
	}
	if spec.Hardware != "" {
		t.Fatalf("cross-machine compare card must not fabricate single-device hardware, got %q", spec.Hardware)
	}
	// Duplicate model names across sides must be disambiguated using Report A / Report B.
	if spec.Entries[0].Name == spec.Entries[1].Name {
		t.Fatalf("duplicate compare model names were not disambiguated: %q", spec.Entries[0].Name)
	}
	// Failed executions with nil quality must still count toward category denominator (1/2 on both sides).
	if len(spec.Entries[0].Categories) != 1 || spec.Entries[0].Categories[0].Passed != 1 || spec.Entries[0].Categories[0].Total != 2 {
		t.Fatalf("left compare category missed failed request in denominator: %+v", spec.Entries[0].Categories)
	}
	if len(spec.Entries[1].Categories) != 1 || spec.Entries[1].Categories[0].Passed != 1 || spec.Entries[1].Categories[0].Total != 2 {
		t.Fatalf("right compare category missed failed request in denominator: %+v", spec.Entries[1].Categories)
	}
}

func TestShareCardPreservesCategoryDenominatorsAndUnscoredDash(t *testing.T) {
	// 1. Mixed denominators (3/8 and 4/5) must not be rewritten as /20.
	p1, d1, p2, d2 := int64(3), int64(8), int64(4), int64(5)
	run := sampleBatchRuns()[0]
	run.Dashboard.Categories = []core.ReportCategory{
		{ID: "math", Label: "数学计算", Rate: core.ReportCounts{Numerator: &p1, Denominator: &d1}},
		{ID: "qa", Label: "知识问答", Rate: core.ReportCounts{Numerator: &p2, Denominator: &d2}},
	}
	spec := buildSingleRunShareCard(l10n.LanguageZhHans, run, "")
	if _, _, err := renderShareCardPNG(spec, shareCardOptions{Template: shareTemplateSingle, Accent: core.AccentCobalt, Locale: l10n.LanguageZhHans}); err != nil {
		t.Fatalf("render mixed-denominator single card failed: %v", err)
	}
	ttMixed := ui.NewTesterWith(func(c *ui.Context) {
		renderShareCardView(c, spec, shareCardOptions{Template: shareTemplateSingle, Accent: core.AccentCobalt, Locale: l10n.LanguageZhHans}, nil)
	}, 1120, 900, ui.TesterOptions{})
	if ttMixed.HasText("每类满分 20") {
		t.Fatalf("mixed-denominator single card wrongly claimed max 20: %v", ttMixed.Texts())
	}

	// 2. Unscored 0/0 report (e.g. zh-svg-pelican) must show "—" and omit "0 / 0".
	zero := int64(0)
	unscored := sampleBatchRuns()[0]
	unscored.Dashboard.Quality = core.ReportQuality{
		StudioCounts: core.ReportCounts{Numerator: &zero, Denominator: &zero},
		Complete:     false,
	}
	unscored.Dashboard.Categories = nil
	unscoredSpec := buildSingleRunShareCard(l10n.LanguageZhHans, unscored, "")
	ttUnscored := ui.NewTesterWith(func(c *ui.Context) {
		renderShareCardView(c, unscoredSpec, shareCardOptions{Template: shareTemplateSingle, Accent: core.AccentCobalt, Locale: l10n.LanguageZhHans}, nil)
	}, 1120, 900, ui.TesterOptions{})
	if ttUnscored.HasText("0/0") || ttUnscored.HasText("0 / 0") {
		t.Fatalf("unscored 0/0 report must render dash instead of 0/0: %v", ttUnscored.Texts())
	}
	ttLeader := ui.NewTesterWith(func(c *ui.Context) {
		renderShareCardView(c, unscoredSpec, shareCardOptions{Template: shareTemplateLeaderboard, Accent: core.AccentCobalt, HideHardware: true, Locale: l10n.LanguageZhHans}, nil)
	}, 1120, 900, ui.TesterOptions{})
	if ttLeader.HasText("0/0") {
		t.Fatalf("leaderboard must omit 0/0 for unscored entries: %v", ttLeader.Texts())
	}
	if ttLeader.HasText("本地设备") {
		t.Fatalf("hidden hardware label must remain source-neutral, got: %v", ttLeader.Texts())
	}
}

func TestShareCardNeverMixesDecodeAndOutputSpeed(t *testing.T) {
	decA, outA := 64.0, 37.3
	outB := 45.0
	scoreA, scoreB := 85.8, 85.8
	entries := []shareCardEntry{
		{Name: "RunA", ScorePct: &scoreA, DecodeTPS: &decA, OutputTPS: &outA},
		{Name: "RunB", ScorePct: &scoreB, DecodeTPS: nil, OutputTPS: &outB},
	}
	if got := shareCardBatchSpeedMetric(entries); got != "output" {
		t.Fatalf("mixed decode/output entries must unify on output, got %q", got)
	}
	// Under unified output throughput, RunB (45.0) dominates RunA (37.3) at identical score.
	pts := computeParetoPoints(entries)
	for _, pt := range pts {
		if pt.entry.Name == "RunA" && pt.pareto {
			t.Fatalf("RunA (37.3 output) must not beat RunB (45.0 output) by mixing decode speed")
		}
		if pt.entry.Name == "RunB" && !pt.pareto {
			t.Fatalf("RunB (45.0 output) should be on Pareto frontier")
		}
	}

	// If one entry only has decode and another has neither decode nor output, unified metric is decode
	// and the entry missing decode must be excluded from Pareto points.
	onlyDecode := []shareCardEntry{
		{Name: "WithDecode", ScorePct: &scoreA, DecodeTPS: &decA},
		{Name: "NoSpeed", ScorePct: &scoreB},
	}
	if got := shareCardBatchSpeedMetric(onlyDecode); got != "decode" {
		t.Fatalf("expected decode metric when only decode exists, got %q", got)
	}
	if len(computeParetoPoints(onlyDecode)) != 1 {
		t.Fatalf("entry missing unified speed must be excluded from Pareto points")
	}
}

func TestShareCardRemoteHardwareAndAsyncDialogIsolation(t *testing.T) {
	// 1. Hardware lookup must match source node, never leaking local device onto remote results.
	s := &viewState{
		device: core.DeviceResponse{
			Snapshot: json.RawMessage(`{"hardware":{"cpu_model":"Local M5 Pro","memory_total_bytes":68719476736}}`),
		},
		nodes: nodeViewState{
			snapshots: []core.NodeSnapshot{{
				Record: core.NodeRecord{NodeID: "node-linux"},
				DeviceSnapshot: core.DeviceResponse{
					Snapshot: json.RawMessage(`{"hardware":{"cpu_model":"AMD EPYC 9354","memory_total_bytes":137438953472}}`),
				},
			}},
		},
	}
	if got := s.shareCardHardwareForNode("node-linux"); !strings.Contains(got, "EPYC") || strings.Contains(got, "M5 Pro") {
		t.Fatalf("remote node hardware resolved wrongly: %q", got)
	}
	if got := s.shareCardHardwareForNode("node-unknown"); got != "" {
		t.Fatalf("unknown remote node must not fall back to local hardware, got %q", got)
	}

	// 2. Real stale async render callback from dialog A must not overwrite reopened dialog B.
	ch := make(chan func(), 4)
	s.updateWindow = func(fn func()) { ch <- fn }
	specA := buildSingleRunShareCard(l10n.LanguageZhHans, sampleBatchRuns()[0], "")
	specB := buildSingleRunShareCard(l10n.LanguageZhHans, sampleBatchRuns()[1], "")

	s.openShareCard(nil, specA)
	stA := s.shareCard
	cbA := <-ch // Wait for real goroutine A to finish rendering before invoking callback.

	s.closeShareCard()
	s.openShareCard(nil, specB)
	stB := s.shareCard
	if stA == stB || stA.renderSeq != stB.renderSeq {
		t.Fatalf("expected distinct dialog instances with matching initial renderSeq")
	}

	// Execute stale callback from dialog A while dialog B is still rendering.
	cbA()
	if !stB.rendering || stB.pngBytes != nil || stB.preview != nil {
		t.Fatalf("stale callback from dialog A overwrote dialog B: rendering=%v bytes=%d", stB.rendering, len(stB.pngBytes))
	}
	// Now let dialog B's real callback land and verify it populates stB cleanly.
	cbB := <-ch
	cbB()
	if stB.rendering || len(stB.pngBytes) == 0 || stB.preview == nil {
		t.Fatalf("expected dialog B real callback to populate preview bitmap")
	}
}
