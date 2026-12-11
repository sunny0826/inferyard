package reporting

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/evidence"
)

func TestEngineFitWriteComparisonAndVerify(t *testing.T) {
	tmp := t.TempDir()
	plan := efPlanV2Dir(t, "Darwin", []any{"vllm", "mlx-lm"})
	rowsA := efCompletedRows(120.5, 220.5, false)
	rowsB := efCompletedRows(80.0, 90.0, true)
	runA := efBuildRun(plan, "engine_fit_run.v3", "vllm", "Darwin", "run-a", rowsA, true, nil)
	runB := efBuildRun(plan, "engine_fit_run.v3", "mlx-lm", "Darwin", "run-b", rowsB, true, nil)

	dirA := filepath.Join(tmp, "run-a")
	dirB := filepath.Join(tmp, "run-b")
	if err := os.MkdirAll(dirA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o700); err != nil {
		t.Fatal(err)
	}
	initRows := efRequestRows(plan)
	initRunA := efBuildRun(plan, "engine_fit_run.v3", "vllm", "Darwin", "run-a", initRows, false, "run_in_progress")
	if err := WriteEngineFitCheckpoint(dirA, plan, initRunA, initRows); err != nil {
		t.Fatalf("WriteEngineFitCheckpoint: %v", err)
	}
	if err := SealEngineFitRun(dirA, plan, runA, rowsA); err != nil {
		t.Fatalf("SealEngineFitRun A: %v", err)
	}
	if err := SealEngineFitRun(dirB, plan, runB, rowsB); err != nil {
		t.Fatalf("SealEngineFitRun B: %v", err)
	}
	if err := SealEngineFitRun(dirA, plan, runA, rowsA); !evidence.IsEvidenceCode(err, "engine_fit_already_sealed") {
		t.Fatalf("expected already_sealed, got %v", err)
	}

	compDir := filepath.Join(tmp, "comparison")
	compExec := ExecuteEngineFitCompare(context.Background(), []string{dirA, dirB}, compDir)
	if compExec.ExitCode != 0 || compExec.Status != "compared" || compExec.Completeness != "complete" {
		t.Fatalf("ExecuteEngineFitCompare = %+v", compExec)
	}
	for _, rel := range []string{"comparison.json", "manifest.json", "sources/0/manifest.json", "sources/1/manifest.json"} {
		if _, err := os.Stat(filepath.Join(compDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing expected artifact %s: %v", rel, err)
		}
	}

	vExec := ExecuteEngineFitVerify(context.Background(), compDir)
	if vExec.ExitCode != 0 || vExec.Status != "verified" || vExec.Details["kind"] != "engine_fit_comparison" {
		t.Fatalf("ExecuteEngineFitVerify(comp) = %+v", vExec)
	}
	vRunA := ExecuteEngineFitVerify(context.Background(), dirA)
	if vRunA.ExitCode != 0 || vRunA.Status != "verified" || vRunA.Details["kind"] != "engine_fit_run" {
		t.Fatalf("ExecuteEngineFitVerify(runA) = %+v", vRunA)
	}

	// Cross-verify the Go-written comparison bundle with Python engine-fit verify oracle!
	const pyVerifyEF = `
import sys
from pathlib import Path
from inferyard.application.types import CommandRequest
from inferyard.application.engine_fit import execute
from inferyard.contracts.validation import json_bytes

code, res = execute(CommandRequest("engine-fit verify", run=Path(sys.argv[1])))
sys.stdout.buffer.write(json_bytes({"code": code, "status": res.status, "completeness": res.completeness, "details": res.details}))
`
	rawPy := runPython(t, pyVerifyEF, nil, compDir)
	var pyOut map[string]any
	if err := json.Unmarshal(rawPy, &pyOut); err != nil {
		t.Fatalf("unmarshal python verify output: %v\n%s", err, rawPy)
	}
	if int(pyOut["code"].(float64)) != 0 || pyOut["status"] != "verified" {
		t.Fatalf("Python engine-fit verify rejected Go comparison: %v", pyOut)
	}
}

func TestEngineFitWriteComparisonNegativesAndPartialVerify(t *testing.T) {
	tmp := t.TempDir()
	plan := efPlanV2Dir(t, "Darwin", []any{"vllm", "mlx-lm"})
	rows := efCompletedRows(50.0, 60.0, false)
	runA := efBuildRun(plan, "engine_fit_run.v3", "vllm", "Darwin", "run-a", rows, true, nil)
	runB := efBuildRun(plan, "engine_fit_run.v3", "mlx-lm", "Darwin", "run-b", rows, true, nil)

	dirA := filepath.Join(tmp, "run-a")
	dirB := filepath.Join(tmp, "run-b")
	efSealRunDir(t, dirA, plan, runA, rows, efManifestDef)
	efSealRunDir(t, dirB, plan, runB, rows, efManifestDef)

	// Output already exists.
	existing := filepath.Join(tmp, "exists")
	if err := os.MkdirAll(existing, 0o700); err != nil {
		t.Fatal(err)
	}
	resExist := ExecuteEngineFitCompare(context.Background(), []string{dirA, dirB}, existing)
	if resExist.ExitCode != 4 || len(resExist.Limitations) != 1 || resExist.Limitations[0] != "engine_fit_output_exists" {
		t.Fatalf("expected output_exists, got %+v", resExist)
	}

	// Output inside source.
	resInside := ExecuteEngineFitCompare(context.Background(), []string{dirA, dirB}, filepath.Join(dirA, "nested"))
	if resInside.ExitCode != 4 || len(resInside.Limitations) != 1 || resInside.Limitations[0] != "engine_fit_output_inside_source" {
		t.Fatalf("expected output_inside_source, got %+v", resInside)
	}

	// Duplicate engine.
	resDup := ExecuteEngineFitCompare(context.Background(), []string{dirA, dirA}, filepath.Join(tmp, "dup-out"))
	if resDup.ExitCode != 4 || len(resDup.Limitations) != 1 || resDup.Limitations[0] != "engine_fit_duplicate_engine" {
		t.Fatalf("expected duplicate_engine, got %+v", resDup)
	}

	// Legacy v2 manifest rejected in compare (exit 2 blocked unsupported_format).
	legacyDir := filepath.Join(tmp, "legacy")
	efSealRunDir(t, legacyDir, plan, runB, rows, efLegacyV2ManifestDef)
	resLeg := ExecuteEngineFitCompare(context.Background(), []string{dirA, legacyDir}, filepath.Join(tmp, "leg-out"))
	if resLeg.ExitCode != 2 || resLeg.Status != "blocked" || resLeg.Limitations[0] != "unsupported_format" {
		t.Fatalf("expected unsupported_format exit 2, got %+v", resLeg)
	}

	// Partial checkpoint directory -> ExitCode 3, Status "partial".
	partialDir := filepath.Join(tmp, "partial")
	if err := os.MkdirAll(partialDir, 0o700); err != nil {
		t.Fatal(err)
	}
	initRows := efRequestRows(plan)
	initRun := efBuildRun(plan, "engine_fit_run.v3", "vllm", "Darwin", "run-a", initRows, false, "run_in_progress")
	efWriteCanonFile(t, partialDir, "plan.json", plan)
	efWriteCanonFile(t, partialDir, "requests.json", initRows)
	if err := WriteEngineFitCheckpoint(partialDir, plan, initRun, initRows); err != nil {
		t.Fatal(err)
	}
	resPart := ExecuteEngineFitVerify(context.Background(), partialDir)
	if resPart.ExitCode != 3 || resPart.Status != "partial" || resPart.Details["sealed"] != false {
		t.Fatalf("expected partial exit 3, got %+v", resPart)
	}

	// Context cancelled -> exit 130, status "interrupted", limitations ["cancelled"].
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resCancelComp := ExecuteEngineFitCompare(ctx, []string{dirA, dirB}, filepath.Join(tmp, "cancel-out"))
	if resCancelComp.ExitCode != 130 || resCancelComp.Status != "interrupted" || len(resCancelComp.Limitations) != 1 || resCancelComp.Limitations[0] != "cancelled" {
		t.Fatalf("expected cancelled compare 130, got %+v", resCancelComp)
	}
	resCancelVer := ExecuteEngineFitVerify(ctx, dirA)
	if resCancelVer.ExitCode != 130 || resCancelVer.Status != "interrupted" || len(resCancelVer.Limitations) != 1 || resCancelVer.Limitations[0] != "cancelled" {
		t.Fatalf("expected cancelled verify 130, got %+v", resCancelVer)
	}
}
