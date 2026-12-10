package reporting

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/analysis"
)

func TestParityVerifyRunAndProjections(t *testing.T) {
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

	pyVerifyScript := `
import sys
from pathlib import Path
from inferyard.application.types import CommandRequest
from inferyard.application.verification import execute
from inferyard.contracts.validation import json_bytes

code, res = execute(CommandRequest("verify", run=Path(sys.argv[1])))
sys.stdout.buffer.write(json_bytes({
    "exit_code": code, "status": res.status, "completeness": res.completeness,
    "limitations": list(res.limitations), "details": res.details,
}))
`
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
			pyOut := runPython(t, pyVerifyScript, nil, tc.dir)
			assertJSONParity(t, "VerifyRun/"+tc.name, map[string]any{
				"exit_code": goRes.ExitCode, "status": goRes.Status,
				"completeness": goRes.Completeness, "limitations": goRes.Limitations,
				"details": goRes.Details,
			}, pyOut)
		})
	}

	t.Run("comparison_input_unsealed_digest", func(t *testing.T) {
		td, err := analysis.ComparisonInput(fx.V2Unsealed, true)
		if err != nil {
			t.Fatalf("ComparisonInput(unsealed): %v", err)
		}
		pyRef := runPython(t, `
import sys
from pathlib import Path
from inferyard.analysis.comparison_input import comparison_input
from inferyard.contracts.validation import json_bytes
_, ref = comparison_input(Path(sys.argv[1]), bind_unsealed=True)
sys.stdout.buffer.write(json_bytes(ref))
`, nil, fx.V2Unsealed)
		assertJSONParity(t, "ComparisonInput/unsealed_ref", td.SourceRef, pyRef)
	})

	t.Run("run_projection_and_unsealed_trial", func(t *testing.T) {
		proj, err := analysis.ReadRunProjection(fx.V2Sealed)
		if err != nil {
			t.Fatalf("ReadRunProjection: %v", err)
		}
		pyProj := runPython(t, `
import sys
from pathlib import Path
from inferyard.analysis.run_projection import read_run_projection
from inferyard.contracts.validation import json_bytes
d = read_run_projection(Path(sys.argv[1]))
sys.stdout.buffer.write(json_bytes({"summary": d["summary"], "requests": d["requests"], "service_drain": d["service_drain"]}))
`, nil, fx.V2Sealed)
		assertJSONParity(t, "ReadRunProjection", map[string]any{
			"summary": proj.Summary, "requests": proj.Requests, "service_drain": proj.ServiceDrain,
		}, pyProj)

		unsealed, err := analysis.ReadUnsealedTrial(fx.V2Unsealed)
		if err != nil {
			t.Fatalf("ReadUnsealedTrial: %v", err)
		}
		pyUnsealed := runPython(t, `
import sys
from pathlib import Path
from inferyard.analysis.run_projection import read_unsealed_trial
from inferyard.contracts.validation import json_bytes
d = read_unsealed_trial(Path(sys.argv[1]))
sys.stdout.buffer.write(json_bytes({"summary": d["summary"], "requests": d["requests"]}))
`, nil, fx.V2Unsealed)
		assertJSONParity(t, "ReadUnsealedTrial", map[string]any{
			"summary": unsealed.Summary, "requests": unsealed.Requests,
		}, pyUnsealed)
	})
}

func TestParityStudioReportV3(t *testing.T) {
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
	pyOutDir := filepath.Join(t.TempDir(), "py-studio")
	runPython(t, `
import sys
from pathlib import Path
from inferyard.reporting.studio_report import write_studio_report
write_studio_report([Path(p) for p in sys.argv[2:]], Path(sys.argv[1]))
`, nil, append([]string{pyOutDir}, roots...)...)

	goRaw, err := os.ReadFile(filepath.Join(goOutDir, "studio.json"))
	if err != nil {
		t.Fatal(err)
	}
	pyRaw, err := os.ReadFile(filepath.Join(pyOutDir, "studio.json"))
	if err != nil {
		t.Fatal(err)
	}
	assertJSONParity(t, "WriteStudioReport/studio.json", goRes.Document, pyRaw)
	assertBytesParity(t, "WriteStudioReport/raw-bytes", goRaw, pyRaw)

	fromDir, err := ReadStudioReport(goOutDir)
	if err != nil {
		t.Fatalf("ReadStudioReport(dir): %v", err)
	}
	fromFile, err := ReadStudioReport(filepath.Join(goOutDir, "studio.json"))
	if err != nil {
		t.Fatalf("ReadStudioReport(file): %v", err)
	}
	assertJSONParity(t, "ReadStudioReport/dir", fromDir, pyRaw)
	assertJSONParity(t, "ReadStudioReport/file", fromFile, pyRaw)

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

func TestParityRescoreAllVersionsAndLineage(t *testing.T) {
	fx := generateParityFixtures(t)
	tmp := t.TempDir()

	steps := []struct {
		name, version, reason string
	}{
		{"rev1-v2", "phase2.v2", "evaluate phase2.v2 strict indentation divergence"},
		{"rev2-v1", "phase2.v1", "chained audit under legacy phase2.v1"},
		{"rev3-v3", "phase2.v3", "return to phase2.v3 line-edge policy"},
	}

	var goParent, pyParent string
	var goDirs, pyDirs []string
	for _, st := range steps {
		goDir := filepath.Join(tmp, "go-"+st.name)
		pyDir := filepath.Join(tmp, "py-"+st.name)
		goDirs = append(goDirs, goDir)
		pyDirs = append(pyDirs, pyDir)

		goAnalysis, err := WriteRescore(fx.V2Sealed, goDir, st.version, st.reason, goParent, fx.ToolVersion)
		if err != nil {
			t.Fatalf("WriteRescore(%s): %v", st.name, err)
		}
		runPython(t, `
import sys
from pathlib import Path
from inferyard.reporting.rescore import write_rescore
run_root, out_dir, scorer_id, reason, parent = sys.argv[1:6]
write_rescore(Path(run_root), Path(out_dir), scorer_id=scorer_id, reason=reason, parent_path=Path(parent) if parent else None)
`, nil, fx.V2Sealed, pyDir, st.version, st.reason, pyParent)

		expectedFiles := []string{"analysis.json", "rescore.json", "parent-analysis.json"}
		if goParent != "" {
			expectedFiles = append(expectedFiles, "parent-lineage.json")
		}
		if err := RequireOnlyFiles(goDir, expectedFiles); err != nil {
			t.Fatalf("RequireOnlyFiles(%s): %v", st.name, err)
		}
		for _, fname := range expectedFiles {
			goBytes, err := os.ReadFile(filepath.Join(goDir, fname))
			if err != nil {
				t.Fatalf("read go %s/%s: %v", st.name, fname, err)
			}
			pyBytes, err := os.ReadFile(filepath.Join(pyDir, fname))
			if err != nil {
				t.Fatalf("read py %s/%s: %v", st.name, fname, err)
			}
			assertBytesParity(t, "WriteRescore/"+st.name+"/"+fname, goBytes, pyBytes)
		}

		recBytes, _ := os.ReadFile(filepath.Join(goDir, "rescore.json"))
		var recDoc map[string]any
		_ = json.Unmarshal(recBytes, &recDoc)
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
		pyVer := runPython(t, `
import sys
from pathlib import Path
from inferyard.reporting.rescore import verify_rescore
from inferyard.contracts.validation import json_bytes
sys.stdout.buffer.write(json_bytes(verify_rescore(Path(sys.argv[1]))))
`, nil, goDir)
		assertJSONParity(t, "VerifyRescore/"+st.name, goVer, pyVer)
		if goVer["analysis_id"] != goAnalysis["analysis_id"] {
			t.Fatalf("%s: analysis_id mismatch", st.name)
		}

		goParent = filepath.Join(goDir, "analysis.json")
		pyParent = filepath.Join(pyDir, "analysis.json")
	}

	if _, err := VerifyRescore(goDirs[2], fx.V2Sealed, nil); err != nil {
		t.Fatalf("VerifyRescore with sourceRun override: %v", err)
	}
	if _, err := VerifyRescore(pyDirs[2], "", [][2]string{{filepath.Dir(fx.V2Sealed), filepath.Dir(fx.V2Sealed)}}); err != nil {
		t.Fatalf("VerifyRescore with sourceRemaps: %v", err)
	}
}
