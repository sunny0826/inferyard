package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

type resilViewport struct {
	name string
	w, h int
}

type resilRunSeed struct {
	id, model, ts string
	passed        int64
	tps, memGB    float64
}

var (
	resilViewports = []resilViewport{
		{"wide", 1440, 800},
		{"default", 1120, 800},
		{"narrowest", 800, 600},
	}
	resilSeeds = [2]resilRunSeed{
		{resilRunID, resilModelQ4, resilTimestamp, 108, 128.4, 48.2},
		{resilRunID + "-q8", resilModelQ8, resilTimestampEnd, 96, 96.5, 38.4},
	}
)

const (
	resilCtx       = int64(32768)
	resilGiB       = float64(1 << 30)
	resilMacHWJSON = `{"hardware":{"platform":"Darwin","architecture":"arm64","apple_silicon":true,"cpu_model":"Apple M4 Max","memory_total_bytes":137438953472,"memory_available_bytes":85899345920,"models_disk_free_bytes":549755813888,"gpu":{"devices":[{"vendor":"Apple","name":"Apple M4 Max","metal_supported":true}]}}}`
)

func newResilReportRuns() []core.ReportRun {
	out := make([]core.ReportRun, len(resilSeeds))
	for i, d := range resilSeeds {
		r := makeBatchReportRun(d.id, d.model, "llama-cpp", resilCtx, ptr(d.passed), ptr(d.tps))
		r.Dashboard.Throughput.DecodeTokensPerSecond, r.Dashboard.SampledPeakRSSBytes = ptr(d.tps), ptr(d.memGB*resilGiB)
		out[i] = r
	}
	return out
}

func newResilState(t *testing.T) *viewState {
	t.Helper()
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", t.TempDir())
	mkModel := func(name string, gb int64) core.ModelAsset {
		return core.ModelAsset{Name: name, Format: "gguf", Available: true, SizeBytes: ptr(gb << 30), ContextLength: ptr(resilCtx), Path: "/models/" + name}
	}
	s := newRegistryState("overview",
		[]core.EngineAsset{{Name: resilBuildID, Family: "llama-cpp", Backend: "cuda", Path: "/engines/" + resilBuildID}},
		[]core.ModelAsset{mkModel(resilModelQ4, 24), mkModel(resilModelQ8, 38), mkModel(resilModelStrata, 18)},
	)
	s.settingsLoaded, s.workspace, s.themeMode, s.languageMode = true, "/tmp/ws", core.ThemeSystem, core.LanguageSystem
	s.device = core.DeviceResponse{Snapshot: json.RawMessage(resilMacHWJSON)}
	attachResilServices(s)
	attachResilBenchAndReports(s)
	return s
}

func attachResilServices(s *viewState) {
	q4, q8, eng, mem48 := resilModelQ4, resilModelQ8, resilBuildID, 48.2
	svc := runningStandaloneSvc("svc-q4", q4, eng, "llama-cpp", resilCtx, 8080)
	svc.Pid, svc.Endpoint, svc.RuntimeMemoryGB, svc.EstimatedMemoryGB = 43210, "http://127.0.0.1:8080", &mem48, mem48
	s.managedServices, s.engineState = []core.EngineState{svc}, svc
	s.memorySummary = core.ServiceMemoryBudget{TotalGB: 128, AvailableGB: 96, UsedGB: mem48, RemainingGB: 47.8, Enough: true, Known: true}
	rec := core.EngineSpeedRecord{Engine: "llama-cpp", TokensPerSecond: 128.4, ReportRef: "rep-resil-1"}
	s.modelEvidence = map[string]core.ModelEvidenceSummary{
		core.NormalizeModelEvidenceKey(q4): {Model: q4, Best: &rec, ByEngine: []core.EngineSpeedRecord{rec}},
	}
	s.recentServices = []core.ServicePreset{
		{PresetName: "q4-daily", Model: q4, Engine: eng, ContextSize: 16384, LastStartedAt: resilTimestamp},
		{PresetName: "q8-eval", Model: q8, Engine: eng, ContextSize: resilCtx, LastStartedAt: resilTimestampEnd},
	}
	s.buildInfo = func() core.BuildInfo {
		return core.BuildInfo{Version: "0.9.4", BuildTime: resilTimestamp, GitCommit: resilGitSHA, Dirty: true}
	}
}

func attachResilBenchAndReports(s *viewState) {
	q4, q8, eng, fam, bk, bdl := resilModelQ4, resilModelQ8, resilBuildID, "llama-cpp", "cuda", "zh-core-v2"
	s.tasks = []core.RunTask{{
		TaskId: resilRunID, Kind: "benchmark", State: "done", EngineName: eng, EngineFamily: fam, Backend: bk,
		ModelName: q4, Bundle: ptr(bdl), StartedAt: ptr(resilTimestamp), FinishedAt: ptr(resilTimestampEnd), RunPath: ptr("/ws/results/" + resilRunID),
	}}
	var listRuns []core.ReportListRun
	var cmp [2]core.ReportCompareMetrics
	for i, d := range resilSeeds {
		s.history.StandaloneRuns = append(s.history.StandaloneRuns, core.RunSummary{
			RunId: d.id, Path: "/ws/results/" + d.id, ModelName: ptr(d.model), Engine: ptr(eng), EngineFamily: ptr(fam),
			Backend: ptr(bk), Bundle: ptr(bdl), Status: "completed", Sealed: true, StartedAt: ptr(d.ts),
			Score: &core.RunScore{Passed: d.passed, Valid: 120, Rate: ptr(float64(d.passed) / 120.0)},
		})
		listRuns = append(listRuns, core.ReportListRun{
			RunID: d.id, Model: d.model, Engine: eng, Backend: bk, BundleLabel: bdl, ContextSize: ptr(resilCtx),
			Quality:   core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: ptr(d.passed), Denominator: ptr(int64(120))}, Complete: true},
			OutputTPS: ptr(d.tps), PeakRSSBytes: ptr(d.memGB * resilGiB),
		})
		cmp[i] = core.ReportCompareMetrics{
			Passed: ptr(d.passed), Valid: ptr(int64(120)), Rate: ptr(float64(d.passed) / 120.0),
			DecodeTokensPerSecond: ptr(d.tps), PeakMemoryBytes: ptr(d.memGB * resilGiB),
		}
	}
	s.detail = &core.RunTaskDetail{
		Task: s.tasks[0],
		Progress: &core.RunProgress{
			Done: 108, Total: ptr(int64(120)),
			Cases: []core.CaseProgress{{CaseId: "C-001", Category: ptr("math"), State: "completed", QualityState: ptr("pass")}},
		},
	}
	sample := speedSample{context: ptr(65536), prompt: ptr(4096), seconds: ptr(31.9), prefill: ptr(512.0), decode: ptr(128.4)}
	s.speed = &speedWorkspace{context: 65536, history: []*speedTask{{
		id: resilRunID, stage: speedDone, model: q4, engine: eng, backend: bk,
		context: 65536, summary: &sample, samples: []speedSample{sample},
	}}}
	sw := sweepResultFixture()
	sw.ID, sw.Base.Model, sw.Base.Engine = resilRunID, q4, eng
	sw.Items[0].Request.Model, sw.Items[0].Request.Engine = q4, eng
	sw.Items[0].Metrics.OutputTokensPerSecond, sw.Items[0].Metrics.DecodeTokensPerSecond = ptr(128.4), ptr(128.4)
	sw.Items[0].Metrics.PeakMemoryBytes = ptr(48.2 * resilGiB)
	s.sweeps = []core.SweepRecord{sw}

	s.reports = []core.ReportSummary{{
		ReportId: "rep-resil-1", Path: "/ws/reports/rep-resil-1", ModifiedAt: ptr(resilTimestamp),
		RunIds: []string{resilSeeds[0].id, resilSeeds[1].id}, RunPaths: []*string{nil, nil}, RunSummaries: listRuns,
	}}
	s.nodes.comparison = &core.ReportComparison{
		LeftRef: "rep-resil-1", RightRef: "rep-resil-2", LeftBackend: bk, RightBackend: bk, LeftQuality: cmp[0], RightQuality: cmp[1],
		Runs: []core.ReportCompareRun{{
			Model: q4, LeftModel: q4, RightModel: q8, LeftBackend: bk, RightBackend: bk,
			SpeedMetric: core.CompareSpeedDecode, SpeedupRatio: ptr(1.33), Left: &cmp[0], Right: &cmp[1],
		}},
	}
}

func openResilShareCard(s *viewState, loc string) {
	spec := buildBatchReportShareCard(loc, newResilReportRuns(), 0, "Apple M4 Max · 128 GB")
	spec.AllowedTemplates = []shareCardTemplate{shareTemplateQwenGrid, shareTemplatePareto, shareTemplateLeaderboard}
	s.shareCard = &shareCardDialogState{
		open: true, spec: spec,
		opts: shareCardOptions{Template: shareTemplateQwenGrid, Ratio: shareRatioLandscape, ThemeMode: core.ThemeSystem, Locale: loc},
	}
	s.triggerShareCardRender()
}

type resilRunner struct {
	t             *testing.T
	s             *viewState
	loc, fontSize string
	vp            resilViewport
}

func (r resilRunner) tr(key string) string { return l10n.T(r.loc, key) }
func (r resilRunner) render(fn func(*ui.Context)) *ui.Tester {
	return newResilienceTester(r.loc, r.fontSize, fn, r.vp.w, r.vp.h)
}

func (r resilRunner) check(tt *ui.Tester, keys ...string) *ui.Tester {
	r.t.Helper()
	labels := make([]string, len(keys))
	for i, k := range keys {
		labels[i] = r.tr(k)
	}
	assertAccessWithinViewport(r.t, tt, float32(r.vp.w), labels...)
	assertNoVisibleControlOverflowsWidth(r.t, tt, float32(r.vp.w))
	return tt
}

func (r resilRunner) checkView(texts []string, keys ...string) *ui.Tester {
	r.t.Helper()
	tt := r.render(r.s.view)
	if len(texts) > 0 {
		requireTexts(r.t, tt, texts...)
	}
	return r.check(tt, keys...)
}

func (r resilRunner) requireAccess(tt *ui.Tester, needles ...string) {
	r.t.Helper()
	for _, n := range needles {
		if _, ok := findAccessMatching(tt, n); !ok {
			r.t.Fatalf("missing accessible %q", n)
		}
	}
}

func (r resilRunner) checkShareCardFooter(tt *ui.Tester) {
	r.t.Helper()
	winW, winH := float32(r.vp.w), float32(r.vp.h)
	save := requireRole(r.t, tt, ui.RoleButton, r.tr("share_card.dialog.save")).Bounds
	copyB := requireRole(r.t, tt, ui.RoleButton, r.tr("share_card.dialog.copy")).Bounds
	for _, b := range []ui.Rect{
		requireRole(r.t, tt, ui.RoleButton, r.tr("common.cancel")).Bounds, save, copyB,
		requireRole(r.t, tt, ui.RoleDialog, r.tr("share_card.action.export")).Bounds,
	} {
		assertRectInViewport(r.t, "share-card", b, winW, winH, true)
	}
	if save.X+save.W > copyB.X+1 {
		r.t.Fatalf("share card footer overlap: save=%+v copy=%+v", save, copyB)
	}
}

func (r resilRunner) verifyOverviewServicesAndModels() {
	s := r.s
	s.selected = "overview"
	r.checkView([]string{r.tr("models.catalog.spot.primary_badge")}, "nav.overview", "services.section.managed")

	s.selected = "services"
	r.checkView([]string{"48.2", "GiB", "128.4"}, "services.kpi.active", "services.section.managed")

	ttRecent := r.check(r.render(func(c *ui.Context) {
		ui.Column(c).FillWidth().Padding(12).Children(func() { s.renderRecentServicesBlock(c) })
	}), "services.section.recent")
	r.requireAccess(ttRecent, resilModelQ4, resilModelQ8)

	r.check(r.render(func(c *ui.Context) {
		ui.Box(c).Width(min(float32(360), float32(r.vp.w)-32)).Padding(12).Children(func() {
			s.engineStatusPanel(c, false, func() {})
		})
	}), "engine.card.title")

	s.selected = "models"
	r.requireAccess(r.checkView(nil, "models.section.installed_models"), resilModelQ4, resilModelQ8, resilModelStrata)
}

func (r resilRunner) verifyBenchmarksSpeedAndSweep() {
	s := r.s
	s.selected, s.detailID, s.benchmarksTab, s.sweepResult = "benchmarks", "", benchmarksTabTasks, nil
	r.checkView(nil, "benchmarks.tab.tasks", "reports.tab.history")

	s.benchmarksTab = benchmarksTabHistory
	r.checkView([]string{"108/120"}, "dashboard.history.table_label")

	s.detailID = resilRunID
	r.checkView(nil, "common.loading.live_progress_title")
	s.detailID = ""

	s.selected, s.reportsTab, s.speed.opened = "reports", reportsTabSpeed, nil
	r.checkView(nil, "speed.history.card_title")
	s.speed.opened = s.speed.history[0]
	r.checkView([]string{"128.40"}, "speed.result.card_title")
	s.speed.opened = nil

	s.selected, s.sweepResult = "benchmarks", &sweepResultState{openedID: resilRunID}
	r.checkView([]string{"108/120", "128.40 tok/s", "48.20 GiB"}, "sweep.kpi.progress", "sweep.result.items_title")
	s.sweepResult = nil
}

func (r resilRunner) verifyReportsSettingsAndShareCard() {
	s := r.s
	s.selected, s.reportsTab, s.openedReport, s.nodes.compareOpen = "reports", reportsTabList, nil, false
	r.checkView([]string{"108 / 120", "128.40", "48.20 GiB"}, "reports.tab.reports")

	s.openedReport = &reportViewState{
		reference: "rep-resil-1",
		index:     &core.ReportIndex{SchemaVersion: 3, Kind: inferyard.StudioReportKind, Runs: newResilReportRuns()},
	}
	r.checkView([]string{"108 / 120", "128.4"}, "nav.reports")
	s.openedReport = nil

	s.nodes.compareOpen = true
	r.checkView([]string{"128.4 tok/s", "48.2 GiB"}, "nodes.compare.quality")
	s.nodes.compareOpen = false

	s.selected, s.settingsTab = "settings", settingsTabGeneral
	ttSet := r.checkView(nil, "common.follow_system", "settings.appearance.font_size_label")
	assertRectInViewport(r.t, "follow-system", requireRole(r.t, ttSet, ui.RoleRadio, r.tr("common.follow_system")).Bounds, float32(r.vp.w), 0, false)

	s.settingsTab = settingsTabAbout
	ttAbout := r.checkView(nil, "settings.about.title")
	fullSHA := resilGitSHA + "-dirty"
	if got := truncateCodeGroups(resilGitSHA, 2, 2); got == resilGitSHA || !strings.Contains(got, "…") {
		r.t.Fatalf("Git SHA not shortened: %q", got)
	}
	shaInfo, ok := findAccessMatching(ttAbout, fullSHA)
	if !ok || !strings.Contains(shaInfo.Description, fullSHA) {
		r.t.Fatalf("missing full Git SHA %q: %+v", fullSHA, shaInfo)
	}
	assertRectInViewport(r.t, "git-sha", shaInfo.Bounds, float32(r.vp.w), 0, false)
	if r.vp.name == "narrowest" {
		assertHoverTooltipState(r.t, ttAbout, shaInfo.Bounds, fullSHA, true)
	}

	openResilShareCard(s, r.loc)
	r.checkShareCardFooter(r.render(s.shareCardDialog))
	s.closeShareCard()
}

func TestOverflowResilienceMainScreensMatrix(t *testing.T) {
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		for _, fontSize := range []string{core.FontSizeDefault, core.FontSizeLarger} {
			for _, vp := range resilViewports {
				t.Run(loc+"/"+fontSize+"/"+vp.name, func(t *testing.T) {
					withResilienceEnv(t, loc, fontSize)
					r := resilRunner{t: t, s: newResilState(t), loc: loc, fontSize: fontSize, vp: vp}
					r.verifyOverviewServicesAndModels()
					r.verifyBenchmarksSpeedAndSweep()
					r.verifyReportsSettingsAndShareCard()
				})
			}
		}
	}
}

func dragAcrossViewports(tt *ui.Tester, check func(resilViewport)) {
	for _, vp := range resilViewports[1:] {
		tt.SetSize(vp.w, vp.h)
		tt.Frame()
		tt.Frame()
		check(vp)
	}
}

func TestOverflowResilienceResponsiveResizeDrag(t *testing.T) {
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		t.Run(loc, func(t *testing.T) {
			withResilienceEnv(t, loc, core.FontSizeLarger)
			s := newResilState(t)
			s.selected, s.reportsTab = "reports", reportsTabList
			tt := newResilienceTester(loc, core.FontSizeLarger, s.view, 1440, 800)
			hdr := l10n.T(loc, "reports.list.col.model")
			if !tt.HasText(hdr) {
				t.Fatalf("expected wide header %q", hdr)
			}
			rFor := func(vp resilViewport) resilRunner { return resilRunner{t: t, s: s, loc: loc, vp: vp} }
			dragAcrossViewports(tt, func(vp resilViewport) {
				requireTexts(t, tt, "108 / 120", "128.40", "48.20 GiB")
				rFor(vp).check(tt, "reports.tab.reports")
			})
			if tt.HasText(hdr) {
				t.Fatalf("expected 800x600 compact layout without %q", hdr)
			}
			for _, pg := range [][2]string{{"services", "services.kpi.active"}, {"models", "models.section.installed_models"}} {
				s.selected = pg[0]
				ttPg := newResilienceTester(loc, core.FontSizeLarger, s.view, 1440, 800)
				dragAcrossViewports(ttPg, func(vp resilViewport) { rFor(vp).check(ttPg, pg[1]) })
			}
			openResilShareCard(s, loc)
			ttShare := newResilienceTester(loc, core.FontSizeLarger, s.shareCardDialog, 1440, 800)
			dragAcrossViewports(ttShare, func(vp resilViewport) { rFor(vp).checkShareCardFooter(ttShare) })
		})
	}
}

func TestOverflowResilienceSimilarPrefixDisambiguation(t *testing.T) {
	withResilienceEnv(t, l10n.LanguageEn, core.FontSizeDefault)
	q4, q8 := resilModelQ4, resilModelQ8
	var mid [2]string
	enResilTester(func(c *ui.Context) {
		ui.Box(c).Size(240, 60).Draw(func(p *ui.Painter, _ ui.Rect) {
			for i, name := range []string{q4, q8} {
				sp, _ := fitCanvasMiddleLine(p, ui.Span{Text: name, Size: 12, Weight: 600}, 200)
				mid[i] = sp.Text
			}
		})
	}, 260, 80)
	if !strings.Contains(mid[0], "…") || !strings.Contains(mid[1], "…") || mid[0] == mid[1] ||
		!strings.HasSuffix(mid[0], "Q4_K_M.gguf") || !strings.HasSuffix(mid[1], "Q8_0.gguf") {
		t.Fatalf("disambiguation lost: %q vs %q", mid[0], mid[1])
	}
	var trunc [2]bool
	tt := enResilTester(func(c *ui.Context) {
		tok := tokens(c)
		ui.Column(c).Width(240).Padding(8).Gap(8).Children(func() {
			for i, pair := range [][2]string{{q4, resilBuildID}, {q8, resilModelStrata}} {
				trunc[i] = truncTextMiddle(c, pair[0], tok.Type.Body, 600, tok.Color.FgPrimary, false).Truncated()
				listRow(c, listRowOptions{Title: pair[0], Subtitle: pair[1], MiddleTruncate: true, OnClick: func() {}})
			}
		})
	}, 800, 600)
	if !trunc[0] || !trunc[1] {
		t.Fatalf("expected narrow truncTextMiddle to truncate both: %v", trunc)
	}
	for _, full := range []string{q4, q8} {
		info := requireRole(t, tt, ui.RoleButton, full)
		if !strings.Contains(info.Description, full) {
			t.Fatalf("Description lost full model %q: %q", full, info.Description)
		}
		assertRectInViewport(t, full, info.Bounds, 800, 600, true)
	}
}
