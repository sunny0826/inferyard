package pages

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func TestReportViewReadsStudioJSONOnly(t *testing.T) {
	noCLI := filepath.Join(t.TempDir(), "no-cli")
	service, root := newTestService(t, core.UserSettings{InferyardPath: &noCLI}, func(context.Context, string, ...string) (inferyard.Execution, error) {
		panic("report view must not call CLI")
	})
	fixture := reportFixture(t)
	writeTestFile(t, filepath.Join(root, "reports", "good", "studio.json"), fixture)
	writeTestFile(t, filepath.Join(root, "reports", "bad", "studio.json"), []byte("{broken"))
	legacy := filepath.Join(root, "reports", "legacy")
	for _, name := range []string{"report.html", "index.json"} {
		writeTestFile(t, filepath.Join(legacy, name), []byte("retired "+name))
	}

	s := testState()
	s.selected, s.service = "reports", service
	_, s.reports, s.reportsError = service.Reports()
	if s.reportsError != nil || len(s.reports) != 2 {
		t.Fatal("old report directory was listed", s.reportsError, s.reports)
	}
	if _, e := service.ReportIndex("legacy"); e == nil || e.Code != "unsupported_report_format" {
		t.Fatal("legacy report did not explain its unsupported format", e)
	}
	tt := testUI(s.view, 1120, 1200)
	requireTexts(t, tt, "Fixture Model Q4", "无法读取")
	requireNoTexts(t, tt, "legacy")

	click(t, tt, "打开报告 · good")
	tt.Frame()
	requireTexts(t, tt, "数学计算", "知识问答", "2 个有效样本", "排除 1", "null-case", "timed-case")

	click(t, tt, "返回报告列表")
	click(t, tt, "打开报告 · bad")
	tt.Frame()
	settleMotion(tt)
	requireTexts(t, tt, "报告 bad", "无法读取")

	writeTestFile(t, filepath.Join(root, "reports", "bad", "studio.json"), fixture)
	click(t, tt, "重新读取报告")
	requireFind(t, tt, "53.8%")
	requireTexts(t, tt, "7 / 13 · 通过 / 评分题", "9.40\u00a0GiB")

	for _, name := range []string{"report.html", "index.json"} {
		if raw, e := os.ReadFile(filepath.Join(legacy, name)); e != nil || string(raw) != "retired "+name {
			t.Fatal("legacy report bytes changed")
		}
	}
	if _, e := service.ReportIndex("../outside"); e == nil {
		t.Fatal("accepted traversal")
	}
}

func TestReportMissingMeasurementsAndEmptyIndex(t *testing.T) {
	s := testState()
	s.service, _ = reportFixtureService(t)
	s.openReport("summary-1")
	run := &s.openedReport.index.Runs[0]
	run.Dashboard.SampledPeakRSSBytes, run.Dashboard.SampledPeakRSSReason = nil, ptr("resource_samples_missing")
	run.Dashboard.SampledMinimumAvailableBytes, run.Dashboard.MinimumAvailableReason = nil, ptr("multiple_sources")
	run.Dashboard.Latency.P50 = nil
	tt := testUI(func(c *ui.Context) { ui.Column(c).Children(func() { s.reportView(c) }) }, 1120, 2200)
	requireTexts(t, tt, "缺少资源采样", "最低可用 —", "系统可用内存：多个采样来源，未合并")
	requireNoTexts(t, tt, "0.00 s", "0.00 GiB")
	s.openedReport.index.Runs = nil
	tt.Frame()
	requireTexts(t, tt, "报告中暂无运行数据。")
}

func TestReportCardsKeepRunsSeparateAndNeverZeroFill(t *testing.T) {
	s := testState()
	s.reports = []core.ReportSummary{{
		ReportId: "multi", Path: "/reports/multi", RunIds: []string{"a", "b"}, RunPaths: []*string{nil, nil},
		RunSummaries: []core.ReportListRun{
			{RunID: "a", Model: "Model-A", BundleLabel: "zh-core", Quality: core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: ptr(int64(3)), Denominator: ptr(int64(5))}, Complete: true}},
			{RunID: "b", Model: "Model-B", BundleLabel: "zh-svg-pelican"},
		},
	}}
	tt := testUI(func(c *ui.Context) { ui.Column(c).Children(func() { s.reportsTableView(c) }) }, 1120, 1200)
	tt.Frame()
	requireTexts(t, tt, "2 次运行", "展开 2 次运行")
	click(t, tt, "展开 2 次运行")
	tt.Frame()
	settleMotion(tt)
	requireTexts(t, tt, "Model-A · zh-core · 答案通过 3 / 5", "Model-B · zh-svg-pelican · 答案通过未记录")
	requireNoTexts(t, tt, "3 / 5 · 0 / 0", "100%", "合计", "报告详情")
}

func TestReportPartialScoringAndCompareSpeedMetric(t *testing.T) {
	quality := core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: ptr(int64(4)), Denominator: ptr(int64(6))}}
	if value, detail := reportPassRate(nil, quality); value != "4 / 6" || detail != tr(nil, "reports.metrics.answer_pass_detail") {
		t.Fatalf("unexpected partial result %q, %q", value, detail)
	}
	left := &core.ReportCompareMetrics{DecodeTokensPerSecond: ptr(10.0), OutputTokensPerSecond: ptr(30.0)}
	right := &core.ReportCompareMetrics{DecodeTokensPerSecond: ptr(20.0), OutputTokensPerSecond: ptr(90.0)}
	if speed, ratio := compareSpeedKeys(core.CompareSpeedDecode); speed != "nodes.compare.decode" || ratio != "nodes.compare.speedup_decode" {
		t.Fatalf("decode labels %s / %s", speed, ratio)
	}
	if l, r := core.CompareSpeed(left, core.CompareSpeedDecode), core.CompareSpeed(right, core.CompareSpeedDecode); *l != 10 || *r != 20 {
		t.Fatalf("decode values %v / %v", *l, *r)
	}
	if speed, ratio := compareSpeedKeys(core.CompareSpeedOutput); speed != "nodes.compare.output" || ratio != "nodes.compare.speedup" {
		t.Fatalf("output labels %s / %s", speed, ratio)
	}
}

func decodeEmbeddedSVG(t *testing.T, html string) string {
	t.Helper()
	const marker = `src="data:image/svg+xml;base64,`
	_, rest, ok := strings.Cut(html, marker)
	if !ok {
		t.Fatalf("missing svg data URI in %s", html)
	}
	b64, _, ok := strings.Cut(rest, `"`)
	if !ok {
		t.Fatalf("unterminated data URI in %s", html)
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("decode embedded base64: %v", err)
	}
	return string(raw)
}

func TestBuildSVGPreviewHTMLSandboxNamespaceAndSizeLimit(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><circle r="6"><animate attributeName="r" values="6;9;6" dur="1s" repeatCount="indefinite"/></circle></svg>`
	html, ok := buildSVGPreviewHTML(svg)
	if !ok || !strings.Contains(html, "default-src 'none'; img-src data:; style-src 'unsafe-inline';") {
		t.Fatalf("invalid SVG preview HTML / CSP: ok=%v html=%s", ok, html)
	}
	if got := decodeEmbeddedSVG(t, html); got != svg {
		t.Fatalf("expected existing xmlns SVG preserved verbatim, got %q", got)
	}
	if strings.Contains(html, "<svg") || strings.Contains(html, "<script>") {
		t.Fatalf("raw SVG markup must never be embedded directly in HTML: %s", html)
	}

	for _, tc := range []struct {
		name, input, want string
		wantOK            bool
	}{
		{"existing default SVG namespace preserved", `<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`, `<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`, true},
		{"prefixed SVG namespace preserved", `<svg:svg xmlns:svg="http://www.w3.org/2000/svg"><svg:circle r="4"/></svg:svg>`, `<svg:svg xmlns:svg="http://www.w3.org/2000/svg"><svg:circle r="4"/></svg:svg>`, true},
		{"bare svg injects default namespace", `<svg viewBox="0 0 64 64"><circle r="6"><animate attributeName="r" values="6;9;6" dur="1s"/></circle></svg>`, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><circle r="6"><animate attributeName="r" values="6;9;6" dur="1s"/></circle></svg>`, true},
		{"empty double-quoted xmlns replaced in place", `<svg xmlns="" viewBox="0 0 64 64"><circle r="4"/></svg>`, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><circle r="4"/></svg>`, true},
		{"empty single-quoted xmlns replaced while preserving xmlns:xlink", `<svg xmlns:xlink="http://www.w3.org/1999/xlink" xmlns=''><circle r="4"/></svg>`, `<svg xmlns:xlink="http://www.w3.org/1999/xlink" xmlns='http://www.w3.org/2000/svg'><circle r="4"/></svg>`, true},
		{"xmlns inside another attribute value is never corrupted", `<svg aria-label="sample xmlns=''"><circle r="6"/></svg>`, `<svg xmlns="http://www.w3.org/2000/svg" aria-label="sample xmlns=''"><circle r="6"/></svg>`, true},
		{"utf8 BOM bare svg injects namespace after BOM", "\ufeff<svg><circle r=\"4\"/></svg>", "\ufeff<svg xmlns=\"http://www.w3.org/2000/svg\"><circle r=\"4\"/></svg>", true},
		{"xml decl and comment prolog injects namespace on root svg", "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- pelican -->\n<svg xmlns:xlink=\"http://www.w3.org/1999/xlink\"><circle r=\"4\"/></svg>", "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- pelican -->\n<svg xmlns=\"http://www.w3.org/2000/svg\" xmlns:xlink=\"http://www.w3.org/1999/xlink\"><circle r=\"4\"/></svg>", true},
		{"non-SVG namespace rejected without rewriting", `<svg xmlns="http://example.com"><circle r="4"/></svg>`, "", false},
		{"ISO-8859-1 bare svg still gets SVG namespace", `<?xml version="1.0" encoding="ISO-8859-1"?><svg><circle r="4"/></svg>`, `<?xml version="1.0" encoding="ISO-8859-1"?><svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`, true},
		{"US-ASCII bare svg still gets SVG namespace", `<?xml version="1.0" encoding="US-ASCII"?><svg><circle r="4"/></svg>`, `<?xml version="1.0" encoding="US-ASCII"?><svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, ok := buildSVGPreviewHTML(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("buildSVGPreviewHTML ok=%v, want %v", ok, tc.wantOK)
			}
			if ok {
				if got := decodeEmbeddedSVG(t, doc); got != tc.want {
					t.Fatalf("embedded svg = %q, want %q", got, tc.want)
				}
			}
		})
	}
	if _, ok := buildSVGPreviewHTML(""); ok {
		t.Fatal("empty SVG must be rejected")
	}
	if _, ok := buildSVGPreviewHTML(strings.Repeat("a", inferyard.StudioMaxSVGBytes+1)); ok {
		t.Fatal("oversized SVG must be rejected")
	}
}
