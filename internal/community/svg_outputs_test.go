package community

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

const testPelicanSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4"/></svg>`

func svgOutput(caseID, status, svg string) map[string]any {
	out := map[string]any{"case_id": caseID, "prompt": "p", "status": status, "svg": nil, "bytes": len(svg)}
	if status == "ok" {
		out["svg"] = svg
	}
	return out
}

func TestPelicanSubmissionCarriesInspectedSVGs(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", filepath.Join(tmp, "empty-cache"))
	oversized := "<svg>" + strings.Repeat("x", maxSubmissionSVGBytes) + "</svg>"
	outputs := []any{
		svgOutput("svg-pelican-01", "ok", testPelicanSVG),
		svgOutput("svg-pelican-02", "not_found", ""),
		svgOutput("svg-pelican-03", "ok", oversized),
		svgOutput("svg-pelican-01", "ok", testPelicanSVG),
	}

	pelican := filepath.Join(tmp, "run-pelican")
	writeTestSealedRun(t, pelican, testSealedRunOpts{
		bundleLabel: "zh-svg-pelican · 1.0.0",
		complete:    true,
		runExtra:    map[string]any{"svg_outputs": outputs},
	})
	res, err := SubmitRunDir(context.Background(), pelican, ProjectOptions{}, true, nil)
	if err != nil {
		t.Fatalf("SubmitRunDir pelican: %v", err)
	}
	want := []SubmissionSVG{{CaseID: "svg-pelican-01", SVG: testPelicanSVG}}
	if got := res.Submission.SVGOutputs; len(got) != 1 || got[0] != want[0] {
		t.Fatalf("svg_outputs = %+v, want %+v", got, want)
	}

	core := filepath.Join(tmp, "run-core")
	writeTestSealedRun(t, core, testSealedRunOpts{
		complete: true,
		runExtra: map[string]any{"svg_outputs": outputs},
	})
	res, err = SubmitRunDir(context.Background(), core, ProjectOptions{}, true, nil)
	if err != nil {
		t.Fatalf("SubmitRunDir core: %v", err)
	}
	raw, _ := json.Marshal(res.Submission)
	if strings.Contains(string(raw), "svg_outputs") {
		t.Fatalf("non-pelican payload must omit svg_outputs: %s", raw)
	}
}

func TestSelectSubmissionSVGsCapsAndRejectsUnsafeCaseIDs(t *testing.T) {
	svg := testPelicanSVG
	var in []RunSVGOutput
	in = append(in, RunSVGOutput{CaseID: "../escape", Status: "ok", SVG: &svg})
	for i := range maxSubmissionSVGs + 2 {
		in = append(in, RunSVGOutput{CaseID: fmt.Sprintf("case-%d", i), Status: "ok", SVG: &svg})
	}
	got := selectSubmissionSVGs(in)
	if len(got) != maxSubmissionSVGs || got[0].CaseID != "case-0" {
		t.Fatalf("selected = %+v", got)
	}
}
