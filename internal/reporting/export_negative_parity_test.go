package reporting

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func TestParityExportAndCSVFormulaEscaping(t *testing.T) {
	fx := generateParityFixtures(t)
	tmp := t.TempDir()

	// 1. Export from sealed v2 run.
	goExpDir := filepath.Join(tmp, "go-export-run")
	pyExpDir := filepath.Join(tmp, "py-export-run")
	goManifest, err := WriteExport(fx.V2Sealed, "", goExpDir, fx.ToolVersion)
	if err != nil {
		t.Fatalf("WriteExport(run): %v", err)
	}
	runPython(t, `
import sys
from pathlib import Path
from inferyard.reporting.export import write_export
write_export(Path(sys.argv[1]), run=Path(sys.argv[2]))
`, nil, pyExpDir, fx.V2Sealed)

	for _, fname := range []string{"analysis.json", "metrics.csv", "metrics.md", "export.json"} {
		goBytes, err := os.ReadFile(filepath.Join(goExpDir, fname))
		if err != nil {
			t.Fatalf("read go export %s: %v", fname, err)
		}
		pyBytes, err := os.ReadFile(filepath.Join(pyExpDir, fname))
		if err != nil {
			t.Fatalf("read py export %s: %v", fname, err)
		}
		assertBytesParity(t, "WriteExport/run/"+fname, goBytes, pyBytes)
	}
	goVer, err := VerifyExport(goExpDir, "", nil)
	if err != nil {
		t.Fatalf("VerifyExport(run): %v", err)
	}
	pyVer := runPython(t, `
import sys
from pathlib import Path
from inferyard.reporting.export import verify_export
from inferyard.contracts.validation import json_bytes
sys.stdout.buffer.write(json_bytes(verify_export(Path(sys.argv[1]))))
`, nil, goExpDir)
	assertJSONParity(t, "VerifyExport/run", goVer, pyVer)
	if goManifest["analysis_id"] != goVer["analysis_id"] {
		t.Fatalf("export analysis_id mismatch")
	}
	if _, err := VerifyExport(goExpDir, fx.V2Sealed, nil); err != nil {
		t.Fatalf("VerifyExport with sourceRun override: %v", err)
	}

	// 2. Export from an existing v1 rescore analysis.json.
	rescoreDir := filepath.Join(tmp, "rescore-for-export")
	if _, err := WriteRescore(fx.V1Sealed, rescoreDir, "phase2.v2", "export from rescore", "", fx.ToolVersion); err != nil {
		t.Fatalf("WriteRescore(v1): %v", err)
	}
	analysisPath := filepath.Join(rescoreDir, "analysis.json")
	goExpA := filepath.Join(tmp, "go-export-analysis")
	pyExpA := filepath.Join(tmp, "py-export-analysis")
	if _, err := WriteExport("", analysisPath, goExpA, fx.ToolVersion); err != nil {
		t.Fatalf("WriteExport(analysis): %v", err)
	}
	runPython(t, `
import sys
from pathlib import Path
from inferyard.reporting.export import write_export
write_export(Path(sys.argv[1]), analysis_path=Path(sys.argv[2]))
`, nil, pyExpA, analysisPath)
	for _, fname := range []string{"analysis.json", "metrics.csv", "metrics.md", "export.json"} {
		goBytes, _ := os.ReadFile(filepath.Join(goExpA, fname))
		pyBytes, _ := os.ReadFile(filepath.Join(pyExpA, fname))
		assertBytesParity(t, "WriteExport/analysis/"+fname, goBytes, pyBytes)
	}
	if _, err := VerifyExport(goExpA, "", nil); err != nil {
		t.Fatalf("VerifyExport(analysis): %v", err)
	}
	if _, err := VerifyExport(goExpA, rescoreDir, nil); err != nil {
		t.Fatalf("VerifyExport(analysis) with dir override: %v", err)
	}

	// 3. Exhaustive CSV formula-escaping and Markdown escaping parity.
	syntheticAnalysis := map[string]any{
		"analysis_id": "test_id![1]|*`()",
		"metrics": []map[string]any{
			{
				"metric_id":      "=SUM(A1:A2)",
				"statistic":      "  +cmd|' /C calc'!A0",
				"missing_reason": "-1+1",
				"source":         "@evil\r\n<tag>&\"'\\`*_[]()!",
				"unit":           "\tleading_tab",
				"value":          -42.5,
				"sample_count":   0,
				"flag":           true,
				"empty":          nil,
				"limitations":    []string{"a,b", "quote\"here", "=nested"},
				"group": map[string]any{
					"workload_id":    "\nleading_nl",
					"category":       "\rleading_cr",
					"error_category": "normal",
				},
			},
		},
	}
	goFiles, err := FormattedFiles(syntheticAnalysis)
	if err != nil {
		t.Fatalf("FormattedFiles(formula): %v", err)
	}
	rawIn, _ := canonicaljson.MarshalCompact(syntheticAnalysis)
	pyOut := runPython(t, `
import json, sys
from inferyard.reporting.export import formatted_files
files = formatted_files(json.loads(sys.stdin.read()))
sys.stdout.write(json.dumps({k: v.decode("utf-8") for k, v in files.items()}))
`, rawIn)
	var pyFiles map[string]string
	if err := json.Unmarshal(pyOut, &pyFiles); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"analysis.json", "metrics.csv", "metrics.md"} {
		assertBytesParity(t, "FormattedFiles/formula/"+name, goFiles[name], []byte(pyFiles[name]))
	}
	csvText := string(goFiles["metrics.csv"])
	for _, want := range []string{"'=SUM(A1:A2)", "'  +cmd", "'-1+1", "'@evil", "'\tleading_tab", "-42.5"} {
		if !strings.Contains(csvText, want) {
			t.Fatalf("metrics.csv missing expected escaped cell %q:\n%s", want, csvText)
		}
	}
}

func TestNegativeReportingAndTamperRejection(t *testing.T) {
	fx := generateParityFixtures(t)
	tmp := t.TempDir()

	// 1. WriteStudioReport with outDir inside input root -> report_output_inside_original_evidence.
	insideOut := filepath.Join(fx.V2Sealed, "nested-report")
	if _, err := WriteStudioReport([]string{fx.V2Sealed}, insideOut); !evidence.IsEvidenceCode(err, "report_output_inside_original_evidence") {
		t.Fatalf("expected report_output_inside_original_evidence, got %v", err)
	}

	// 2. Empty or duplicate roots rejected.
	if _, err := BuildStudioReport(nil); !evidence.IsEvidenceCode(err, "report_requires_1_to_100_trials") {
		t.Fatalf("expected report_requires_1_to_100_trials, got %v", err)
	}
	if _, err := BuildStudioReport([]string{fx.V2Sealed, fx.V2Sealed}); !evidence.IsEvidenceCode(err, "duplicate_report_run") {
		t.Fatalf("expected duplicate_report_run, got %v", err)
	}

	// 3. Invalid rescore reason (blank or >500 runes) & unknown scorer version.
	if _, err := BuildRescore(fx.V2Sealed, "phase2.v2", "   ", "", fx.ToolVersion); !evidence.IsEvidenceCode(err, "rescore_reason_required") {
		t.Fatalf("expected rescore_reason_required for blank reason, got %v", err)
	}
	if _, err := BuildRescore(fx.V2Sealed, "phase2.v2", strings.Repeat("a", 501), "", fx.ToolVersion); !evidence.IsEvidenceCode(err, "rescore_reason_required") {
		t.Fatalf("expected rescore_reason_required for >500 chars, got %v", err)
	}
	if _, err := BuildRescore(fx.V2Sealed, "phase2.v99", "valid reason", "", fx.ToolVersion); !evidence.IsEvidenceCode(err, "unsupported_rescore_version") {
		t.Fatalf("expected unsupported_rescore_version, got %v", err)
	}

	// 4. Lineage depth > 16 rejected.
	if _, err := ReplayLineage(fx.V2Sealed, map[string]any{}, 17); !evidence.IsEvidenceCode(err, "rescore_lineage_depth_exceeded") {
		t.Fatalf("expected rescore_lineage_depth_exceeded, got %v", err)
	}

	// 5. Export on unsealed run rejected.
	if _, err := WriteExport(fx.V2Unsealed, "", filepath.Join(tmp, "unsealed-exp"), fx.ToolVersion); !evidence.IsEvidenceCode(err, "analysis_requires_sealed_source") {
		t.Fatalf("expected analysis_requires_sealed_source, got %v", err)
	}

	// 6. Tampered export file fails VerifyExport.
	expDir := filepath.Join(tmp, "tamper-export")
	if _, err := WriteExport(fx.V2Sealed, "", expDir, fx.ToolVersion); err != nil {
		t.Fatal(err)
	}
	csvPath := filepath.Join(expDir, "metrics.csv")
	origCSV, _ := os.ReadFile(csvPath)
	if err := os.WriteFile(csvPath, append(origCSV, []byte("# tampered\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyExport(expDir, "", nil); !evidence.IsEvidenceCode(err, "export_recomputation_mismatch") {
		t.Fatalf("expected export_recomputation_mismatch, got %v", err)
	}

	// 7. Tampered rescore analysis.json and parent-lineage.json fail VerifyRescore.
	rev1Dir := filepath.Join(tmp, "tamper-rev1")
	rev2Dir := filepath.Join(tmp, "tamper-rev2")
	if _, err := WriteRescore(fx.V2Sealed, rev1Dir, "phase2.v2", "rev1", "", fx.ToolVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteRescore(fx.V2Sealed, rev2Dir, "phase2.v1", "rev2", filepath.Join(rev1Dir, "analysis.json"), fx.ToolVersion); err != nil {
		t.Fatal(err)
	}
	linPath := filepath.Join(rev2Dir, "parent-lineage.json")
	linDoc, err := evidence.ReadJSONObject(linPath)
	if err != nil {
		t.Fatal(err)
	}
	asMap(linDoc["analysis.json"])["reason"] = "tampered lineage"
	tamperedLin, _ := canonicaljson.MarshalCompact(linDoc)
	if err := os.WriteFile(linPath, tamperedLin, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRescore(rev2Dir, "", nil); !evidence.IsEvidenceCode(err, "rescore_parent_recomputation_mismatch") {
		t.Fatalf("expected rescore_parent_recomputation_mismatch on tampered lineage, got %v", err)
	}

	aPath := filepath.Join(rev1Dir, "analysis.json")
	aDoc, err := evidence.ReadJSONObject(aPath)
	if err != nil {
		t.Fatal(err)
	}
	aDoc["reason"] = "tampered reason"
	tamperedBytes, _ := canonicaljson.MarshalCompact(aDoc)
	if err := os.WriteFile(aPath, tamperedBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRescore(rev1Dir, "", nil); err == nil {
		t.Fatalf("expected VerifyRescore to fail on tampered analysis.json")
	}
}
