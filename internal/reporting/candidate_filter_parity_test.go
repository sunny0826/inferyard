package reporting

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const pyCandidateFilterScript = `
import json, sys
from pathlib import Path
from types import SimpleNamespace
from inferyard.application.candidates import execute
from inferyard.contracts.validation import json_bytes

payload = json.loads(sys.stdin.read())
req = SimpleNamespace(
    command="filter-candidates",
    filter_spec=Path(payload["spec"]).resolve(),
    out=Path(payload["out"]).resolve(),
)
_, result = execute(req)
sys.stdout.buffer.write(json_bytes(result.details))
`

func runPyFilterCandidates(t *testing.T, specPath, outDir string) []byte {
	t.Helper()
	stdin, err := json.Marshal(map[string]string{"spec": specPath, "out": outDir})
	if err != nil {
		t.Fatal(err)
	}
	return runPython(t, pyCandidateFilterScript, stdin)
}

func writeSpecFile(t *testing.T, path string, spec any) {
	t.Helper()
	raw, err := canonicaljson.MarshalCompact(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCandidateFilterParity(t *testing.T) {
	fx := buildCompareReportsFixtures(t)
	ctx := context.Background()

	// Build a verified overhead-backed comparison (left -> right) so performance_analysis
	// qualifies trial-level L03 and all_requests C01 constraints.
	tmp := t.TempDir()
	linkedCmpDir := filepath.Join(tmp, "linked-cmp")
	if _, err := WriteComparison(ctx, fx.LeftRun, fx.RightRun, linkedCmpDir, BuildComparisonOptions{
		Mode:          "model",
		LeftOverhead:  fx.LeftOverhead,
		RightOverhead: fx.RightOverhead,
	}); err != nil {
		t.Fatalf("WriteComparison for linked spec: %v", err)
	}

	t.Run("trial_level_and_all_requests_with_linked_and_unlinked_comparisons", func(t *testing.T) {
		specDirRaw := filepath.Join(tmp, "spec-all")
		if err := os.MkdirAll(specDirRaw, 0o755); err != nil {
			t.Fatal(err)
		}
		specDir, err := evidence.ResolvePath(specDirRaw)
		if err != nil {
			t.Fatal(err)
		}
		resolvedCmpDir, err := evidence.ResolvePath(linkedCmpDir)
		if err != nil {
			t.Fatal(err)
		}
		rel := func(target string) string {
			p, err := filepath.Rel(specDir, target)
			if err != nil {
				t.Fatal(err)
			}
			return filepath.ToSlash(p)
		}
		refRel := rel(fx.LeftRun)
		rightRel := rel(fx.RightRun)
		failRel := rel(fx.FailRun)
		incRel := rel(fx.IncompleteRun)
		cmpRel := rel(resolvedCmpDir)

		rightTD, err := analysis.ComparisonInput(fx.RightRun, false)
		if err != nil {
			t.Fatalf("ComparisonInput(right): %v", err)
		}
		pickSelector := func(metricID, stat string, cat any, wantReq bool) map[string]any {
			for _, m := range asMapSlice(rightTD.Summary["metric_observations"]) {
				if (m["request_id"] != nil) != wantReq {
					continue
				}
				grp := asMap(m["group"])
				if asString(m["metric_id"]) == metricID && asString(m["statistic"]) == stat &&
					evidence.ValuesEqual(grp["category"], cat) && grp["error_category"] == nil {
					return map[string]any{
						"metric_id":          m["metric_id"],
						"statistic":          m["statistic"],
						"category":           cat,
						"error_category":     nil,
						"source":             m["source"],
						"unit":               m["unit"],
						"definition_version": m["definition_version"],
					}
				}
			}
			t.Fatalf("selector not found: metric=%s stat=%s cat=%v req=%v", metricID, stat, cat, wantReq)
			return nil
		}
		withThresh := func(sel map[string]any, op string, thresh any, agg string) map[string]any {
			out := cloneMap(sel)
			out["operator"] = op
			out["threshold"] = thresh
			if agg != "" {
				out["aggregation"] = agg
			}
			return out
		}

		spec := map[string]any{
			"version":    1,
			"reference":  refRel,
			"candidates": []string{rightRel, failRel, incRel},
			"comparisons": map[string]any{
				rightRel: cmpRel,
			},
			"constraints": []map[string]any{
				withThresh(pickSelector("R01", "completion_rate", "qa", false), ">=", 1.0, ""),
				withThresh(pickSelector("L03", "p50", "qa", false), "<=", 100.0, ""),
				withThresh(pickSelector("C02", "observed_peak", "qa", true), "<=", 9000000000, "all_requests"),
			},
		}
		specPath := filepath.Join(specDir, "spec.json")
		writeSpecFile(t, specPath, spec)

		goOut := filepath.Join(tmp, "go-cands")
		pyOut := filepath.Join(tmp, "py-cands")
		goRes, err := WriteFilteredCandidates(ctx, specPath, goOut)
		if err != nil {
			t.Fatalf("WriteFilteredCandidates: %v", err)
		}
		pyRes := runPyFilterCandidates(t, specPath, pyOut)
		assertJSONParity(t, "WriteFilteredCandidates result", goRes, pyRes)

		goDisk, err := os.ReadFile(filepath.Join(goOut, "candidates.json"))
		if err != nil {
			t.Fatal(err)
		}
		pyDisk, err := os.ReadFile(filepath.Join(pyOut, "candidates.json"))
		if err != nil {
			t.Fatal(err)
		}
		assertBytesParity(t, "candidates.json on-disk", goDisk, pyDisk)

		// right (linked overhead comparison) passes R01/L03/C02; fail (unlinked) & incomplete are unknown.
		cands := asMapSlice(goRes["candidates"])
		if len(cands) != 3 {
			t.Fatalf("expected 3 candidates, got %d", len(cands))
		}
		if asString(cands[0]["status"]) != "pass" || !asBool(cands[0]["matched"]) {
			t.Fatalf("expected right candidate pass, got status=%v constraints=%v", cands[0]["status"], cands[0]["constraints"])
		}
		if asString(cands[1]["status"]) != "unknown" || asBool(cands[1]["matched"]) {
			t.Fatalf("expected unlinked fail candidate unknown for gated perf metrics, got status=%v", cands[1]["status"])
		}
		if asString(cands[2]["status"]) != "unknown" || asBool(cands[2]["matched"]) {
			t.Fatalf("expected incomplete candidate unknown, got status=%v", cands[2]["status"])
		}

		// Also verify trial-level fail (R01 <= 0.5) + Q01 unknown + all_requests fail (<=) and pass (>=) across all categories.
		c02All := cloneMap(pickSelector("C02", "observed_peak", "qa", true))
		c02All["category"] = nil
		specAllReq := map[string]any{
			"version":     1,
			"reference":   refRel,
			"candidates":  []string{rightRel},
			"comparisons": map[string]any{rightRel: cmpRel},
			"constraints": []map[string]any{
				withThresh(pickSelector("Q01", "pass_rate", "qa", false), ">=", 0.9, ""),
				withThresh(pickSelector("R01", "completion_rate", "qa", false), "<=", 0.5, ""),
				withThresh(c02All, "<=", 1000, "all_requests"),
				withThresh(c02All, ">=", 1000, "all_requests"),
			},
		}
		specAllPath := filepath.Join(specDir, "spec-allreq.json")
		writeSpecFile(t, specAllPath, specAllReq)
		goAllRes, err := WriteFilteredCandidates(ctx, specAllPath, filepath.Join(tmp, "go-allreq"))
		if err != nil {
			t.Fatalf("WriteFilteredCandidates(all_requests): %v", err)
		}
		pyAllRes := runPyFilterCandidates(t, specAllPath, filepath.Join(tmp, "py-allreq"))
		assertJSONParity(t, "WriteFilteredCandidates all_requests min/max + trial fail", goAllRes, pyAllRes)
		allCands := asMapSlice(goAllRes["candidates"])
		if asString(allCands[0]["status"]) != "fail" {
			t.Fatalf("expected all_requests fail status, got %v", allCands[0]["status"])
		}

		// Writing inside a protected input (performance_evidence overhead dir) must fail.
		if _, err := WriteFilteredCandidates(ctx, specPath, filepath.Join(fx.RightOverhead, "nested-out")); !evidence.IsEvidenceCode(err, "report_output_inside_original_evidence") {
			t.Fatalf("expected report_output_inside_original_evidence, got %v", err)
		}
	})

	t.Run("negative_spec_and_binding_errors", func(t *testing.T) {
		errDir := filepath.Join(tmp, "neg-specs")
		if err := os.MkdirAll(errDir, 0o755); err != nil {
			t.Fatal(err)
		}
		baseConstraint := map[string]any{
			"metric_id": "Q01", "statistic": "pass_rate", "category": nil, "error_category": nil,
			"source": "scoring", "unit": "ratio", "definition_version": "phase2.v1",
			"operator": ">=", "threshold": 0.5,
		}

		cases := []struct {
			name string
			spec any
			code string
		}{
			{
				name: "bad_version_schema",
				spec: map[string]any{
					"version": 2, "reference": fx.LeftRun, "candidates": []string{}, "constraints": []any{baseConstraint},
				},
				code: "candidate_filter_spec_invalid",
			},
			{
				name: "non_object_json_spec",
				spec: []any{"not-an-object"},
				code: "candidate_filter_spec_invalid",
			},
			{
				name: "comparison_for_unknown_candidate",
				spec: map[string]any{
					"version": 1, "reference": fx.LeftRun, "candidates": []string{fx.RightRun},
					"comparisons": map[string]any{"unknown-cand": linkedCmpDir},
					"constraints": []any{baseConstraint},
				},
				code: "comparison_for_unknown_candidate",
			},
			{
				name: "all_requests_non_resource_metric",
				spec: map[string]any{
					"version": 1, "reference": fx.LeftRun, "candidates": []string{fx.RightRun},
					"constraints": []map[string]any{{
						"metric_id": "L03", "statistic": "median", "category": nil, "error_category": nil,
						"source": "client_monotonic_ns", "unit": "ms", "definition_version": "phase2.v1",
						"operator": "<=", "threshold": 100.0, "aggregation": "all_requests",
					}},
				},
				code: "all_requests_requires_resource_metric_without_error_category",
			},
			{
				name: "duplicate_candidate_run",
				spec: map[string]any{
					"version": 1, "reference": fx.LeftRun,
					"candidates":  []string{fx.RightRun, filepath.Join(fx.RightRun, ".") + "/../" + filepath.Base(fx.RightRun)},
					"constraints": []any{baseConstraint},
				},
				code: "duplicate_candidate_run",
			},
			{
				name: "comparison_sources_order_mismatch",
				spec: map[string]any{
					"version": 1, "reference": fx.LeftRun, "candidates": []string{fx.FailRun},
					"comparisons": map[string]any{fx.FailRun: linkedCmpDir},
					"constraints": []any{baseConstraint},
				},
				code: "candidate_comparison_sources_or_order_mismatch",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				sp := filepath.Join(errDir, tc.name+".json")
				writeSpecFile(t, sp, tc.spec)
				_, _, err := FilterCandidates(ctx, sp)
				if !evidence.IsEvidenceCode(err, tc.code) {
					t.Fatalf("%s: got %v, want EvidenceError(%s)", tc.name, err, tc.code)
				}
			})
		}
	})
}
