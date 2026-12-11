package reporting

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/schemas"
)

func TestVerifyRunAndProjections(t *testing.T) {
	fx := generateParityFixtures(t)
	cases := []struct {
		name     string
		dir      string
		wantExit int
		wantSeal bool
		wantComp string
	}{
		{"v2_sealed", fx.V2Sealed, 0, true, "complete"},
		{"v1_sealed", fx.V1Sealed, 0, true, "complete"},
		{"v2_unsealed", fx.V2Unsealed, 3, false, "incomplete"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goRes, err := analysis.VerifyRun(tc.dir)
			if err != nil {
				t.Fatalf("VerifyRun(%s): %v", tc.name, err)
			}
			if goRes.ExitCode != tc.wantExit || goRes.Completeness != tc.wantComp {
				t.Fatalf("VerifyRun(%s): got exit=%d comp=%s, want exit=%d comp=%s",
					tc.name, goRes.ExitCode, goRes.Completeness, tc.wantExit, tc.wantComp)
			}
			if asBool(goRes.Details["sealed"]) != tc.wantSeal {
				t.Fatalf("VerifyRun(%s): sealed=%v want %v", tc.name, goRes.Details["sealed"], tc.wantSeal)
			}
			assertCanonicalValid(t, "VerifyRun/"+tc.name, goRes.CommandPayload())
		})
	}

	t.Run("comparison_input_unsealed_digest", func(t *testing.T) {
		td, err := analysis.ComparisonInput(fx.V2Unsealed, true)
		if err != nil {
			t.Fatalf("ComparisonInput(unsealed): %v", err)
		}
		assertCanonicalValid(t, "ComparisonInput/unsealed_ref", td.SourceRef)
		if td.SourceRef["manifest_sha256"] != nil || len(asString(td.SourceRef["unsealed_content_sha256"])) != 64 {
			t.Fatalf("unexpected unsealed SourceRef: %#v", td.SourceRef)
		}
	})

	t.Run("run_projection_and_unsealed_trial", func(t *testing.T) {
		proj, err := analysis.ReadRunProjection(fx.V2Sealed)
		if err != nil {
			t.Fatalf("ReadRunProjection: %v", err)
		}
		if len(proj.Requests) != 8 {
			t.Fatalf("ReadRunProjection requests = %d, want 8", len(proj.Requests))
		}
		assertCanonicalValid(t, "ReadRunProjection", proj.Summary)

		unsealed, err := analysis.ReadUnsealedTrial(fx.V2Unsealed)
		if err != nil {
			t.Fatalf("ReadUnsealedTrial: %v", err)
		}
		if len(unsealed.Requests) != 8 {
			t.Fatalf("ReadUnsealedTrial requests = %d, want 8", len(unsealed.Requests))
		}
		assertCanonicalValid(t, "ReadUnsealedTrial", unsealed.Summary)
	})
}

func TestStudioReportV3(t *testing.T) {
	fx := generateParityFixtures(t)
	roots := []string{fx.V2Sealed, fx.V1Sealed, fx.V2Unsealed}

	goOutDir := filepath.Join(t.TempDir(), "go-studio")
	goRes, err := WriteStudioReport(roots, goOutDir)
	if err != nil {
		t.Fatalf("WriteStudioReport: %v", err)
	}
	if goRes.Runs != 3 {
		t.Fatalf("WriteStudioReport runs = %d, want 3", goRes.Runs)
	}

	goRaw, err := os.ReadFile(filepath.Join(goOutDir, "studio.json"))
	if err != nil {
		t.Fatal(err)
	}
	sch, err := schemas.Compile("studio_report")
	if err != nil {
		t.Fatalf("compile studio_report schema: %v", err)
	}
	var generic any
	if err := json.Unmarshal(goRaw, &generic); err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(generic); err != nil {
		t.Fatalf("studio_report schema validation failed: %v", err)
	}

	fromDir, err := ReadStudioReport(goOutDir)
	if err != nil {
		t.Fatalf("ReadStudioReport(dir): %v", err)
	}
	fromFile, err := ReadStudioReport(filepath.Join(goOutDir, "studio.json"))
	if err != nil {
		t.Fatalf("ReadStudioReport(file): %v", err)
	}
	assertCanonicalEqual(t, "ReadStudioReport/dir", fromDir, goRaw)
	assertCanonicalEqual(t, "ReadStudioReport/file", fromFile, goRaw)

	pinnedReport := filepath.Join(repoRoot(t), "studio", "internal", "inferyard", "testdata", "studio-report.json")
	if doc, err := ReadStudioReport(pinnedReport); err != nil {
		t.Fatalf("ReadStudioReport(pinned fixture): %v", err)
	} else if asString(doc["kind"]) != StudioReportKind {
		t.Fatalf("pinned studio report kind=%v", doc["kind"])
	}

	run0 := asMapSlice(goRes.Document["runs"])[0]
	svgs := asMapSlice(run0["svg_outputs"])
	if len(svgs) != 2 || svgs[0]["status"] != "ok" || svgs[1]["status"] != "malformed" {
		t.Fatalf("unexpected svg_outputs: %#v", svgs)
	}
	dash := asMap(run0["dashboard"])
	if asMap(dash["throughput"])["decode_tokens_per_second"] == nil {
		t.Fatalf("expected non-nil L07 decode_tokens_per_second: %#v", dash["throughput"])
	}
	if iv := asMap(dash["output_block_intervals"]); iv["min"] == nil || iv["interval_count"] == 0 {
		t.Fatalf("expected non-empty pooled L05 intervals: %#v", iv)
	}
	if dash["sampled_peak_rss_bytes"] == nil || dash["sampled_minimum_available_bytes"] == nil {
		t.Fatalf("expected populated memory cards: %#v", dash)
	}
}

func TestRescoreAllVersionsAndLineage(t *testing.T) {
	fx := generateParityFixtures(t)
	tmp := t.TempDir()

	steps := []struct {
		name, version, reason string
	}{
		{"rev1-v2", "phase2.v2", "evaluate phase2.v2 strict indentation divergence"},
		{"rev2-v1", "phase2.v1", "chained audit under legacy phase2.v1"},
		{"rev3-v3", "phase2.v3", "return to phase2.v3 line-edge policy"},
	}

	var goParent string
	var goDirs []string
	for _, st := range steps {
		goDir := filepath.Join(tmp, "go-"+st.name)
		goDirs = append(goDirs, goDir)

		goAnalysis, err := WriteRescore(fx.V2Sealed, goDir, st.version, st.reason, goParent, fx.ToolVersion)
		if err != nil {
			t.Fatalf("WriteRescore(%s): %v", st.name, err)
		}

		expectedFiles := []string{"analysis.json", "rescore.json", "parent-analysis.json"}
		if goParent != "" {
			expectedFiles = append(expectedFiles, "parent-lineage.json")
		}
		if err := RequireOnlyFiles(goDir, expectedFiles); err != nil {
			t.Fatalf("RequireOnlyFiles(%s): %v", st.name, err)
		}

		recBytes, err := os.ReadFile(filepath.Join(goDir, "rescore.json"))
		if err != nil {
			t.Fatal(err)
		}
		var recDoc map[string]any
		if err := json.Unmarshal(recBytes, &recDoc); err != nil {
			t.Fatal(err)
		}
		foundInst17 := false
		for _, ch := range asMapSlice(recDoc["changes"]) {
			if asString(ch["case_id"]) == "instruction-17" {
				foundInst17 = true
				gotState := asString(asMap(ch["new_score"])["quality_state"])
				wantState := "fail"
				if st.version == "phase2.v3" {
					wantState = "pass"
				}
				if gotState != wantState {
					t.Fatalf("%s instruction-17 quality_state=%s want %s", st.name, gotState, wantState)
				}
			}
		}
		if !foundInst17 {
			t.Fatalf("%s: instruction-17 missing from rescore changes", st.name)
		}

		goVer, err := VerifyRescore(goDir, "", nil)
		if err != nil {
			t.Fatalf("VerifyRescore(go %s): %v", st.name, err)
		}
		if goVer["analysis_id"] != goAnalysis["analysis_id"] {
			t.Fatalf("%s: analysis_id mismatch", st.name)
		}

		goParent = filepath.Join(goDir, "analysis.json")
	}

	if _, err := VerifyRescore(goDirs[2], fx.V2Sealed, nil); err != nil {
		t.Fatalf("VerifyRescore with sourceRun override: %v", err)
	}
	if _, err := VerifyRescore(goDirs[2], "", [][2]string{{filepath.Dir(fx.V2Sealed), filepath.Dir(fx.V2Sealed)}}); err != nil {
		t.Fatalf("VerifyRescore with sourceRemaps: %v", err)
	}
}
