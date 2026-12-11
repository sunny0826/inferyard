package reporting

import (
	"context"
	"path/filepath"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/community"
	"inferyard/internal/evidence"
)

const pelicanFixtureSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4"/></svg>`

func TestCLIPelicanSubmissionMatchesReportSVGsWithoutReportInEvidence(t *testing.T) {
	base := t.TempDir()
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", filepath.Join(base, "empty-cache"))

	raw, err := bundles.BundleBytes("zh-svg-pelican")
	if err != nil {
		t.Fatal(err)
	}
	bnd, err := bundles.ValidateBundleBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	bnd["schema_version"] = evidence.SchemaVersion
	delete(bnd, "review_records")
	hash, err := bundles.ContentHash(bnd)
	if err != nil {
		t.Fatal(err)
	}
	bnd["review_records"] = []any{
		map[string]any{"reviewer": "fixture", "reviewed_at": "2026-12-11", "content_sha256": hash, "conclusion": "approved"},
	}
	bndPath := filepath.Join(base, "zh-svg-pelican.json")
	writeCanonicalFile(t, bndPath, bnd)

	caseID := asString(bnd["cases"].([]any)[0].(map[string]any)["case_id"])
	answers := map[string]string{caseID: "Here you go:\n```svg\n" + pelicanFixtureSVG + "\n```"}
	run := buildStudioV2Run(t, filepath.Join(base, "runs"), "pelican-parity", true, "pelican-model", bndPath, bnd, answers)

	report, err := BuildStudioReport([]string{run})
	if err != nil {
		t.Fatalf("BuildStudioReport: %v", err)
	}
	reportSVGs := asMapSlice(asMapSlice(report["runs"])[0]["svg_outputs"])
	if len(reportSVGs) != 1 || asString(reportSVGs[0]["status"]) != "ok" {
		t.Fatalf("report svg_outputs = %v", reportSVGs)
	}

	res, err := community.SubmitRunDir(context.Background(), run, community.ProjectOptions{}, true, nil)
	if err != nil {
		t.Fatalf("SubmitRunDir: %v", err)
	}
	got := res.Submission.SVGOutputs
	if res.Submission.Suite != "zh-svg-pelican" || len(got) != 1 {
		t.Fatalf("suite=%s svg_outputs=%+v", res.Submission.Suite, got)
	}
	if got[0].CaseID != asString(reportSVGs[0]["case_id"]) || got[0].SVG != asString(reportSVGs[0]["svg"]) || got[0].SVG != pelicanFixtureSVG {
		t.Fatalf("CLI svg %+v != report svg %v", got[0], reportSVGs[0])
	}
}
