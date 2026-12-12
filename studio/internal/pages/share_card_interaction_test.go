package pages

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestShareCardZoomScrollAndEscapeKeepSelection(t *testing.T) {
	loc := l10n.LanguageEn
	withResilienceEnv(t, loc, core.FontSizeLarger)
	s := readyState("reports")
	s.openShareCard(nil, buildBatchReportShareCard(loc, sampleBatchRuns(), 1, ""))
	tt := newResilienceTester(loc, core.FontSizeLarger, s.shareCardDialog, 800, 600)
	click(t, tt, l10n.T(loc, "share_card.ratio.portrait"))
	click(t, tt, l10n.T(loc, "share_card.field.hide_hardware"))
	st := s.shareCard
	if !st.opts.HideHardware || st.opts.Ratio != shareRatioPortrait {
		t.Fatal("expected a portrait without hardware")
	}
	seq := st.renderSeq
	click(t, tt, l10n.T(loc, "share_card.dialog.expand"))
	settleFrames(tt)
	preview := requireRole(t, tt, ui.RoleButton, l10n.T(loc, "share_card.dialog.collapse")).Bounds
	if !st.zoomed || preview.W < 570 || st.imgH <= st.imgW {
		t.Fatalf("expected a full-width portrait, got %+v", preview)
	}
	before := copyRGBA(tt.Image())
	copyButton := l10n.T(loc, "share_card.dialog.copy")
	footer := requireRole(t, tt, ui.RoleButton, copyButton).Bounds
	tt.Scroll(390, 250, 0, 250)
	settleFrames(tt)
	if countPixelDiffs(before, tt.Image()) < 5000 || requireRole(t, tt, ui.RoleButton, copyButton).Bounds != footer {
		t.Fatal("zoomed preview must scroll independently of export actions")
	}
	tt.Key(0, ui.KeyEscape)
	settleFrames(tt)
	if !st.open || st.zoomed || !st.opts.HideHardware || st.opts.Ratio != shareRatioPortrait || seq != st.renderSeq {
		t.Fatal("leaving zoom must keep the original PNG and options")
	}
	tt.Key(0, ui.KeyEscape)
	if st.open || st.canExport() {
		t.Fatal("second Escape must close the dialog")
	}
}

func TestShareCardRankingAndPreviewExportStayInSync(t *testing.T) {
	s := readyState("reports")
	sink := &stubShareCardSink{}
	s.shareCardSink = sink
	runs := sampleBatchRuns()
	runs[2].Dashboard.Throughput = nil
	s.openShareCard(nil, buildBatchReportShareCard(l10n.CurrentLocale(), runs, 3, ""))
	tt := renderThemed(s.shareCardDialog, 1000, 750)
	click(t, tt, l10n.TR("share_card.template.leaderboard"))
	st := s.shareCard
	ranked, metric := prepareShareCard(st.spec, st.opts, st.opts.Locale)
	if metric != "decode" || len(ranked.Entries) != 3 || ranked.Entries[0].Name != runs[0].Model {
		t.Fatalf("bad speed ranking %s / %d", metric, len(ranked.Entries))
	}
	speedPNG := st.pngBytes
	click(t, tt, l10n.TR("common.metric.score"))
	ranked, metric = prepareShareCard(st.spec, st.opts, st.opts.Locale)
	if metric != "score" || len(ranked.Entries) != 4 || ranked.Entries[0].Name != runs[1].Model || bytes.Equal(speedPNG, st.pngBytes) {
		t.Fatal("score ranking should include runs without speed and render a new order")
	}
	click(t, tt, l10n.TR("share_card.dialog.copy"))
	if len(sink.copied) != 1 || !bytes.Equal(sink.copied[0], st.pngBytes) {
		t.Fatal("clipboard should receive previewed PNG")
	}
	click(t, tt, l10n.TR("share_card.template.single"))
	single, _ := prepareShareCard(st.spec, st.opts, st.opts.Locale)
	if len(single.Entries) != 1 || single.Entries[0].Name != runs[3].Model {
		t.Fatal("ranking should not change the selected run")
	}
	click(t, tt, l10n.TR("share_card.dialog.save"))
	if len(sink.saved) != 1 || sink.saved[0] != shareCardFilename("inferyard", runs[3].Model) {
		t.Fatalf("unexpected filename %v", sink.saved)
	}
}

func TestShareCardBlocksStaleExportAndRetries(t *testing.T) {
	s := readyState("reports")
	sink := &stubShareCardSink{}
	s.shareCardSink = sink
	s.openShareCard(nil, buildSingleRunShareCard(l10n.CurrentLocale(), sampleBatchRuns()[0], ""))
	st := s.shareCard
	updates := make(chan func(), 1)
	s.updateWindow = func(cb func()) { updates <- cb }
	st.opts.ThemeMode = core.ThemeDark
	s.triggerShareCardRender()
	s.copyShareCardImage(nil)
	s.saveShareCardImage(nil)
	if st.canExport() || len(sink.copied) != 0 || len(sink.saved) != 0 {
		t.Fatal("cannot export the previous image while rendering")
	}
	(<-updates)()
	if !st.canExport() {
		t.Fatal("new preview not ready")
	}
	s.updateWindow = nil
	entries := st.spec.Entries
	st.spec.Entries = nil
	s.triggerShareCardRender()
	tt := renderThemed(s.shareCardDialog, 900, 670)
	if st.canExport() || st.preview != nil || !requireRole(t, tt, ui.RoleButton, l10n.TR("share_card.dialog.copy")).Disabled {
		t.Fatal("failed render must not expose old PNG")
	}
	st.spec.Entries = entries
	click(t, tt, l10n.TR("common.retry"))
	if !st.canExport() || st.renderErr != "" {
		t.Fatal("retry did not restore export")
	}
}

func TestShareCardCategoryCoverageAndHiddenDetails(t *testing.T) {
	runs := sampleBatchRuns()
	for i := range runs {
		runs[i].Model = "/private/models/qwen.gguf"
	}
	spec := buildBatchReportShareCard(l10n.LanguageEn, runs, 1, "")
	_, categories := buildQwenPanels(l10n.LanguageEn, spec.Entries)
	if len(categories) != 6 || categories[5].Title != l10n.T(l10n.LanguageEn, "share_card.category.structured") {
		t.Fatalf("incomplete category chart: %v", categories)
	}
	if strings.Contains(spec.SuggestedFilename, "private") || strings.Contains(spec.Entries[0].Subtitle, "private") {
		t.Fatal("batch should only use model basenames")
	}
	opts := shareCardOptions{Template: shareTemplateSingle, Locale: l10n.LanguageEn, HideHardware: true}
	single, _ := prepareShareCard(spec, opts, opts.Locale)
	if shareCardHardwareText(spec, opts) != "" || single.Entries[0].Name != "qwen.gguf" {
		t.Fatal("single-run identity or hidden hardware is incorrect")
	}
	if metrics := shareCardRankMetrics([]shareCardEntry{{ScorePct: ptr(0.0), DecodeTPS: ptr(17.0)}, {ScorePct: ptr(80.0)}}); !slices.Equal(metrics, []string{"score"}) {
		t.Fatalf("expected only score (including real zero), got %v", metrics)
	}
}

func TestShareCardCategoryPanelsCompareLikeForLike(t *testing.T) {
	entries := []shareCardEntry{
		{Categories: []shareCardCategory{
			{ID: "math", Passed: 3, Total: 8},
			{ID: "qa", Passed: 4, Total: 5},
		}},
		{Categories: []shareCardCategory{{ID: "qa", Passed: 0, Total: 5}}},
		{Categories: []shareCardCategory{{ID: "math", Passed: 3, Total: 4}}},
	}
	_, panels := buildQwenPanels(l10n.LanguageEn, entries)
	if len(panels) != 2 {
		t.Fatalf("expected two categories, got %d", len(panels))
	}
	math, qa := panels[0], panels[1]
	if math.Max != 100 || math.Subtitle != "%" || math.Values[0] == nil || *math.Values[0] != 37.5 ||
		math.Values[1] != nil || math.Values[2] == nil || *math.Values[2] != 75 {
		t.Fatalf("different totals need percentages with the missing run left blank: %+v", math)
	}
	if qa.Max != 5 || qa.Values[0] == nil || *qa.Values[0] != 4 ||
		qa.Values[1] == nil || *qa.Values[1] != 0 || qa.Values[2] != nil {
		t.Fatalf("matching totals need raw counts including zero: %+v", qa)
	}
}

func TestShareCardComparisonLegendPlacement(t *testing.T) {
	const loc = l10n.LanguageEn
	spec := buildBatchReportShareCard(loc, sampleBatchRuns(), 1, "")
	for _, ratio := range []shareCardRatio{shareRatioLandscape, shareRatioPortrait} {
		opts := shareCardOptions{Template: shareTemplateQwenGrid, Ratio: ratio, Locale: loc}
		tt := ui.NewTester(func(c *ui.Context) {
			renderShareCardView(c, spec, opts, nil)
		}, shareCardCanvasWidth(ratio), shareCardProbeHeight)
		score := requireFind(t, tt, l10n.T(loc, "common.metric.score"))
		last := requireFind(t, tt, l10n.T(loc, "share_card.category.structured"))
		for _, entry := range spec.Entries {
			key := requireFind(t, tt, entry.Name)
			if ratio == shareRatioPortrait && key.Y >= score.Y {
				t.Fatal("portrait readers need the legend before scrolling through the metrics")
			}
			if ratio == shareRatioLandscape && key.Y <= last.Y {
				t.Fatal("landscape legend must follow the category charts")
			}
		}
	}
}

func TestShareCardRanksOnlyComparableRuns(t *testing.T) {
	entries := []shareCardEntry{
		{Name: "a", DecodeTPS: ptr(20.0), ScorePct: ptr(80.0)},
		{Name: "b", DecodeTPS: ptr(30.0), ScorePct: ptr(90.0)},
		{Name: "c", OutputTPS: ptr(45.0), ScorePct: ptr(95.0)},
	}
	spec := shareCardSpec{Entries: entries}
	ranked, metric := prepareShareCard(spec, shareCardOptions{Template: shareTemplateLeaderboard}, l10n.LanguageEn)
	plot, plotMetric := prepareShareCard(spec, shareCardOptions{Template: shareTemplatePareto}, l10n.LanguageEn)
	if metric != "decode" || len(ranked.Entries) != 2 || ranked.Entries[0].Name != "b" || plotMetric != metric || len(plot.Entries) != 2 {
		t.Fatalf("expected comparable decode measurements only, got %s: %+v", metric, ranked.Entries)
	}
	if !strings.Contains(ranked.Subtitle, l10n.T(l10n.LanguageEn, "common.metric.decode_speed")) || !strings.Contains(ranked.Subtitle, "2") || !strings.Contains(ranked.Subtitle, "3") {
		t.Fatalf("ranking did not disclose metric and subset size: %q", ranked.Subtitle)
	}
	incomplete := shareCardEntryFromCompare("unscored", core.ReportCompareMetrics{Rate: ptr(.75), QualityComplete: ptr(false)}, "", false)
	if incomplete.ScorePct != nil {
		t.Fatal("a partial score cannot be ranked")
	}
}

func TestShareCardLabelsOnlyVisibleBundles(t *testing.T) {
	const scored, unscored = "zh-core-v3 · 3.1.0", "zh-svg-pelican · 1.0.0"
	runs := sampleBatchRuns()[:3]
	runs[0].Facets.BundleLabel = unscored
	runs[0].Dashboard.Quality = core.ReportQuality{}
	runs[0].Dashboard.Categories = nil
	runs[0].Dashboard.Throughput.DecodeTokensPerSecond = nil
	runs[1].Facets.BundleLabel, runs[2].Facets.BundleLabel = scored, scored
	spec := buildBatchReportShareCard(l10n.LanguageEn, runs, 0, "")
	for _, tpl := range []shareCardTemplate{shareTemplateLeaderboard, shareTemplatePareto} {
		view, metric := prepareShareCard(spec, shareCardOptions{Template: tpl, RankByScore: true}, l10n.LanguageEn)
		if len(view.Entries) != 2 || view.BundleLabel != scored {
			t.Fatalf("template %d attributed %d scored runs to %q", tpl, len(view.Entries), view.BundleLabel)
		}
		if tpl == shareTemplatePareto && metric != "output" {
			t.Fatalf("filtering out the unscored run changed the speed axis to %q", metric)
		}
	}
	for _, tpl := range []shareCardTemplate{shareTemplateQwenGrid, shareTemplateLeaderboard} {
		view, _ := prepareShareCard(spec, shareCardOptions{Template: tpl}, l10n.LanguageEn)
		if view.BundleLabel != "" {
			t.Fatalf("mixed bundles must not share a footer label: %q", view.BundleLabel)
		}
		tt := ui.NewTester(func(c *ui.Context) {
			renderShareCardView(c, spec, shareCardOptions{Template: tpl, Locale: l10n.LanguageEn}, nil)
		}, 1120, 900)
		requireTexts(t, tt, scored, unscored)
	}
	single, _ := prepareShareCard(spec, shareCardOptions{Template: shareTemplateSingle}, l10n.LanguageEn)
	if single.BundleLabel != unscored || single.Entries[0].Name != runs[0].Model {
		t.Fatalf("selected run lost its own bundle: %q", single.BundleLabel)
	}
}
