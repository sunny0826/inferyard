package pages

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestReportsTableRemoteOfflineSweepRowDeclutteredAndAligned(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.ID = "remotesweepwin01"
	rec.NodeID = "node-win"
	rec.Items = rec.Items[:1]
	rec.Items[0].RunID = "win-lfm2-1"
	rec.Items[0].RunPath = `D:\inferyard\results\win-lfm2-1`
	rec.Items[0].ReportPath = "remote://node-win/rep-win-lfm2-1"
	s.sweeps = []core.SweepRecord{rec}

	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "local"}, Online: true},
		{Record: core.NodeRecord{NodeID: "node-win", DisplayName: "San3an-win"}, Online: false},
	}
	s.nodes.activeID = core.LocalNodeID

	passed, valid := int64(95), int64(120)
	outTPS := 93.28
	peakBytes := 5.09 * float64(1<<30)
	ctx8k := int64(8192)
	remoteRep := core.UnifiedReportSummary{
		ReportSummary: core.ReportSummary{
			ReportId:   "rep-win-lfm2-1",
			Path:       "/cache/remote_reports/node-win/rep-win-lfm2-1",
			ModifiedAt: ptr("2026-12-03T11:42:00Z"),
			RunIds:     []string{"win-lfm2-1"},
			RunSummaries: []core.ReportListRun{{
				RunID:        "win-lfm2-1",
				Model:        "Lfm2-8B-A1B",
				BundleLabel:  "zh-core-v2 · 2.0.0-draft",
				Backend:      "cuda",
				ContextSize:  &ctx8k,
				Quality:      core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: &passed, Denominator: &valid}, Complete: true},
				OutputTPS:    &outTPS,
				PeakRSSBytes: &peakBytes,
			}},
		},
		ReportRef:       "remote://node-win/rep-win-lfm2-1",
		NodeID:          "node-win",
		NodeName:        "San3an-win",
		IsRemote:        true,
		RemoteReportID:  "rep-win-lfm2-1",
		VerifiedFromRaw: true,
		Exclusivity:     core.ExclusivityExclusive,
		SourceOnline:    false,
		RemoteRunPaths:  []string{`D:\inferyard\results\win-lfm2-1`},
	}
	s.nodes.unifiedReports = []core.UnifiedReportSummary{remoteRep}
	s.nodes.reportsLoaded = true
	s.selected = "reports"

	tt := ui.NewTester(func(c *ui.Context) { s.reportsTableView(c) }, 1120, 900)
	tt.Frame()

	// Offline notice & verbose verification banner must not repeat inline on every row.
	if tt.HasText(l10n.TR("nodes.reports.offline")) {
		t.Fatalf("offline notice must not repeat as inline footer text on table rows: %v", tt.Texts())
	}
	if tt.HasText(l10n.TR("nodes.reports.verified")) {
		t.Fatalf("verbose raw verification pill must not clutter table rows: %v", tt.Texts())
	}
	if tt.HasText("—") {
		t.Fatalf("known CUDA backend must promote to engine cell instead of rendering a dangling dash: %v", tt.Texts())
	}
	for _, want := range []string{"Lfm2-8B-A1B", "San3an-win", "zh-core-v2", "GPU · CUDA", "8K", "95 / 120", "93.28", "5.09 GiB", l10n.TR("reports.exclusivity.exclusive")} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in remote offline sweep row: %v", want, tt.Texts())
		}
	}

	// Main row click target must never overlap trailing action buttons.
	mainRect, ok := tt.Find("Lfm2-8B-A1B")
	if !ok {
		t.Fatalf("missing main row button: %v", tt.Texts())
	}
	batchRect, ok := tt.Find(l10n.Tf(l10n.LanguageZhHans, "reports.list.open_batch_aria", "id", "rep-win-lfm2-1"))
	if !ok {
		t.Fatalf("missing batch action button")
	}
	openRect, ok := tt.Find(l10n.Tf(l10n.LanguageZhHans, "reports.list.open_aria", "id", "rep-win-lfm2-1"))
	if !ok {
		t.Fatalf("missing open action button")
	}
	if mainRect.X+mainRect.W > batchRect.X {
		t.Fatalf("main row button %+v overlaps batch button %+v", mainRect, batchRect)
	}
	if batchRect.X+batchRect.W > openRect.X || batchRect.Y != openRect.Y {
		t.Fatalf("misaligned action buttons batch=%+v open=%+v", batchRect, openRect)
	}
	if _, hasResume := tt.AccessByRole(ui.RoleButton, l10n.TR("nodes.reports.resume")); hasResume {
		t.Fatal("offline remote report must hide resume button")
	}
	if _, hasRerun := tt.AccessByRole(ui.RoleButton, l10n.TR("nodes.reports.rerun")); hasRerun {
		t.Fatal("offline remote report must hide rerun button")
	}

	// Long (80-char) renamed source machine names must truncate inside the model column without overflowing into actions.
	longName := "Workstation-NVIDIA-RTX-4090-CUDA-Benchmark-Runner-With-Maximum-Allowed-Node-Name"
	s.nodes.unifiedReports[0].NodeName = longName
	tt.Frame()
	longMainRect, ok := tt.Find("Lfm2-8B-A1B")
	if !ok {
		t.Fatalf("missing main row button with long node name")
	}
	longBatchRect, ok := tt.Find(l10n.Tf(l10n.LanguageZhHans, "reports.list.open_batch_aria", "id", "rep-win-lfm2-1"))
	if !ok {
		t.Fatalf("missing batch button with long node name")
	}
	if longMainRect.X+longMainRect.W > longBatchRect.X {
		t.Fatalf("80-char node name overflowed into actions: main=%+v batch=%+v", longMainRect, longBatchRect)
	}
	s.nodes.unifiedReports[0].NodeName = "San3an-win"

	// Report Detail's Data Source section preserves full remote machine + raw verification provenance.
	rawIdx, err := coreReportFromFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	s.openedReport = &reportViewState{reference: remoteRep.ReportRef, index: &rawIdx}
	detailTester := ui.NewTester(func(c *ui.Context) { s.reportView(c) }, 1120, 2200)
	detailTester.Frame()
	wantSource := "San3an-win · " + l10n.TR("nodes.reports.verified") + " · " + l10n.TR("nodes.remote.offline")
	if !detailTester.HasText(l10n.TR("reports.detail.source.machine")) || !detailTester.HasText(wantSource) {
		t.Fatalf("report detail missing remote provenance %q: %v", wantSource, detailTester.Texts())
	}
}

func TestReportsTableCompactModeKeepsMetricsVisible(t *testing.T) {
	prevFontSize := activeFontSize()
	t.Cleanup(func() { setActiveFontSize(prevFontSize) })

	passed, valid := int64(105), int64(120)
	tps := 158.87
	peak := 21.63 * float64(1<<30)
	ctx16k := int64(16384)
	s := testState()
	s.reports = []core.ReportSummary{{
		ReportId:   "rep-multi-compact",
		Path:       "/ws/reports/rep-multi-compact",
		ModifiedAt: ptr("2026-12-03T11:30:00Z"),
		RunIds:     []string{"r1", "r2"},
		RunPaths:   []*string{nil, nil},
		RunSummaries: []core.ReportListRun{
			{
				RunID:        "r1",
				Model:        "lfm2.5-8b-a1b-q4_k_m.gguf",
				Engine:       "llama.cpp",
				BundleLabel:  "zh-core-v2 · 2.0.0-draft",
				Backend:      "metal",
				ContextSize:  &ctx16k,
				Quality:      core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: &passed, Denominator: &valid}, Complete: true},
				OutputTPS:    &tps,
				PeakRSSBytes: &peak,
			},
			{
				RunID:        "r2",
				Model:        "Qwen3-8B-Q4_K_M.gguf",
				Backend:      "cuda",
				ContextSize:  &ctx16k,
				BundleLabel:  "zh-core-v2 · 2.0.0-draft",
				Quality:      core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: ptr(int64(90)), Denominator: &valid}, Complete: true},
				OutputTPS:    ptr(88.5),
				PeakRSSBytes: ptr(5.2 * float64(1<<30)),
			},
		},
	}}

	cases := []struct {
		name        string
		fontSize    string
		width       int
		wantCompact bool
	}{
		{"narrow-default-font", core.FontSizeDefault, 800, true},
		{"compact-largest-font", core.FontSizeLarger, 960, true},
		{"wide-largest-font", core.FontSizeLarger, 1120, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setActiveFontSize(tc.fontSize)
			s.expandedReportCards = map[string]bool{}
			tt := ui.NewTester(func(c *ui.Context) {
				c.SetTheme(studioTheme(c))
				s.reportsTableView(c)
			}, tc.width, 1400)
			tt.Frame()

			hasHeader := tt.HasText(l10n.TR("reports.list.col.model"))
			if tc.wantCompact && hasHeader {
				t.Fatalf("expected compact layout without table header at width=%d font=%s", tc.width, tc.fontSize)
			}
			if !tc.wantCompact && !hasHeader {
				t.Fatalf("expected full table header at width=%d font=%s", tc.width, tc.fontSize)
			}

			for _, want := range []string{
				"lfm2.5-8b-a1b-q4_k_m.gguf",
				l10n.TRf("reports.list.models_count", "count", 2),
				l10n.TRf("reports.list.run_count", "count", 2),
				l10n.TRf("reports.list.best_inline", "value", "105 / 120"),
				"158.87",
				"21.63 GiB",
				"llama.cpp",
			} {
				if !tt.HasText(want) {
					t.Fatalf("mode=%s dropped %q: %v", tc.name, want, tt.Texts())
				}
			}

			// Expand toggle must sit inline beside the open action button (same row, same size, non-overlapping).
			expandLabel := l10n.TRf("reports.list.expand_runs", "count", 2)
			openLabel := l10n.Tf(l10n.LanguageZhHans, "reports.list.open_aria", "id", "rep-multi-compact")
			expandRect, ok := tt.Find(expandLabel)
			if !ok {
				t.Fatalf("mode=%s missing expand button %q", tc.name, expandLabel)
			}
			openRect, ok := tt.Find(openLabel)
			if !ok {
				t.Fatalf("mode=%s missing open button %q", tc.name, openLabel)
			}
			if math.Abs(float64(expandRect.W-expandRect.H)) > 0.5 || math.Abs(float64(expandRect.W-openRect.W)) > 0.5 || math.Abs(float64(expandRect.Y-openRect.Y)) > 0.5 || expandRect.X+expandRect.W > openRect.X {
				t.Fatalf("mode=%s misaligned inline expand=%+v open=%+v", tc.name, expandRect, openRect)
			}

			click(t, tt, expandLabel)
			tt.Frame()
			settleMotion(tt)
			for _, want := range []string{"Qwen3-8B-Q4_K_M.gguf", "GPU · CUDA", "16K", "90 / 120", "88.50", "5.20 GiB"} {
				if !tt.HasText(want) {
					t.Fatalf("mode=%s expanded sub-run dropped %q: %v", tc.name, want, tt.Texts())
				}
			}
			// Mixed-backend sub-run already renders the GPU · CUDA badge; it must not repeat GPU · CUDA in adjacent engine text.
			if tt.HasText("GPU · CUDA · 16K") {
				t.Fatalf("mode=%s duplicated backend text beside compute backend badge: %v", tc.name, tt.Texts())
			}
		})
	}
}

func TestShortReportBundleLabelAndJoinNonEmptyParts(t *testing.T) {
	if got := shortReportBundleLabel("zh-core-v2 · 2.0.0-draft"); got != "zh-core-v2" {
		t.Fatalf("shortReportBundleLabel = %q, want zh-core-v2", got)
	}
	if got := shortReportBundleLabel("zh-core"); got != "zh-core" {
		t.Fatalf("shortReportBundleLabel = %q, want zh-core", got)
	}
	if got := joinNonEmptyParts("GPU · Metal", "", "  "); got != "GPU · Metal" {
		t.Fatalf("joinNonEmptyParts = %q, want GPU · Metal", got)
	}
	if got := joinNonEmptyParts("GPU · CUDA", "8K"); got != "GPU · CUDA · 8K" {
		t.Fatalf("joinNonEmptyParts = %q, want GPU · CUDA · 8K", got)
	}
}
