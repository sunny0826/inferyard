package reporting

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/evidence"
)

const efPyPlanOracle = `
import sys
from pathlib import Path
from inferyard.config.engine_fit import load_plan
from inferyard.contracts.validation import json_bytes

plan = load_plan(Path(sys.argv[1]))
sys.stdout.buffer.write(json_bytes(plan))
`

const efPyVerifyCLIOracle = `
import sys
from pathlib import Path
from inferyard.application.types import CommandRequest
from inferyard.application.verification import execute
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat

target = Path(sys.argv[1]).resolve()
try:
    code, res = execute(CommandRequest("verify", run=target))
    out = {
        "ok": True,
        "exit_code": code,
        "status": res.status,
        "completeness": res.completeness,
        "evidence_dir": res.evidence_dir,
        "details": res.details,
    }
except UnsupportedFormat as exc:
    out = {"ok": False, "exit_code": 2, "err": "UnsupportedFormat", "artifact": exc.artifact, "saved": exc.saved, "supported": exc.supported}
except EvidenceError as exc:
    out = {"ok": False, "exit_code": 4, "err": "EvidenceError", "code": str(exc)}
except ContractError as exc:
    out = {"ok": False, "exit_code": 2, "err": "ContractError", "field": exc.path}
sys.stdout.buffer.write(json_bytes(out))
`

const efPyCompareBuilder = `
import sys
from pathlib import Path
from inferyard.reporting.engine_fit import compare
compare([Path(sys.argv[1]), Path(sys.argv[2])], Path(sys.argv[3]))
`

func efRunPyVerifyOracle(t *testing.T, path string) ([]byte, map[string]any) {
	t.Helper()
	raw := runPython(t, efPyVerifyCLIOracle, nil, path)
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal py oracle: %v\nraw=%s", err, raw)
	}
	return raw, parsed
}

func efVerifyToCLIEnvelope(res *EngineFitVerifyResult) map[string]any {
	cliDetails := make(map[string]any, len(res.Details)+1)
	for k, v := range res.Details {
		cliDetails[k] = v
	}
	cliDetails["artifact_type"] = "engine-fit"
	return map[string]any{
		"ok":           true,
		"exit_code":    res.ExitCode,
		"status":       res.Status,
		"completeness": res.Completeness,
		"evidence_dir": res.EvidenceDir,
		"details":      cliDetails,
	}
}

func TestEngineFitPlanParity(t *testing.T) {
	tmp := t.TempDir()
	validPlans := map[string]map[string]any{
		"v1_linux":    efPlanV1(t, "Linux"),
		"v2_dir":      efPlanV2Dir(t, "Darwin", []any{"vllm", "mlx-lm"}),
		"v2_win_gguf": efPlanV2WindowsGGUF(t),
		"v4_override": efPlanV4Override(t),
	}
	for name, plan := range validPlans {
		t.Run("valid/"+name, func(t *testing.T) {
			p := filepath.Join(tmp, name+".json")
			efWriteCanonFile(t, tmp, name+".json", plan)
			got, err := LoadEngineFitPlan(p)
			if err != nil {
				t.Fatalf("LoadEngineFitPlan(%s): %v", name, err)
			}
			pyBytes := runPython(t, efPyPlanOracle, nil, p)
			assertJSONParity(t, "LoadEngineFitPlan/"+name, got, pyBytes)
		})
	}

	t.Run("valid/surrogate_pair_and_escaped_backslash", func(t *testing.T) {
		p := efPlanV1(t, "Linux")
		delete(p, "plan_id")
		asMapSlice(p["cases"])[0]["prompt"] = "emoji \U0001f600 and literal \\ud800"
		p = efFinalizePlan(t, p)
		fpath := filepath.Join(tmp, "pair.json")
		efWriteCanonFile(t, tmp, "pair.json", p)
		got, err := LoadEngineFitPlan(fpath)
		if err != nil {
			t.Fatalf("valid surrogate/escaped plan failed: %v", err)
		}
		assertJSONParity(t, "LoadEngineFitPlan/pair", got, runPython(t, efPyPlanOracle, nil, fpath))
	})

	t.Run("negative/tampered_plan_id", func(t *testing.T) {
		bad := deepCopyMap(validPlans["v2_dir"])
		bad["request_count"] = 99
		_, err := ValidateEngineFitPlan(bad)
		var ce *evidence.ContractError
		if !errors.As(err, &ce) || ce.Field != "engine_fit.plan_id" {
			t.Fatalf("got %v, want ContractError engine_fit.plan_id", err)
		}
	})

	t.Run("negative/float_temperature_count_budget_and_model_assets", func(t *testing.T) {
		badTemp := deepCopyMap(validPlans["v1_linux"])
		delete(badTemp, "plan_id")
		asMap(badTemp["parameters"])["temperature"] = 0.0
		if _, err := ValidateEngineFitPlan(efFinalizePlan(t, badTemp)); err == nil {
			t.Fatal("expected strict int temperature error")
		}
		badCount := deepCopyMap(validPlans["v1_linux"])
		delete(badCount, "plan_id")
		badCount["request_count"] = 3
		if _, err := ValidateEngineFitPlan(efFinalizePlan(t, badCount)); err == nil {
			t.Fatal("expected request_count mismatch")
		}
		badBudget := deepCopyMap(validPlans["v1_linux"])
		delete(badBudget, "plan_id")
		badBudget["max_request_wall_seconds"] = 61
		if _, err := ValidateEngineFitPlan(efFinalizePlan(t, badBudget)); err == nil {
			t.Fatal("expected max_request_wall_seconds mismatch")
		}
		badModel := deepCopyMap(validPlans["v2_dir"])
		delete(badModel, "plan_id")
		delete(asMap(badModel["model"]), "definition")
		_, err := ValidateEngineFitPlan(efFinalizePlan(t, badModel))
		var uf *evidence.UnsupportedFormatError
		if !errors.As(err, &uf) || uf.Artifact != "model-assets" || uf.SavedVersion != "unversioned" {
			t.Fatalf("got %v, want UnsupportedFormatError model-assets/unversioned", err)
		}
	})

	t.Run("negative/lone_surrogate_plan_file", func(t *testing.T) {
		p := filepath.Join(tmp, "surrogate_plan.json")
		if err := os.WriteFile(p, []byte(`{"prompt":"\ud800"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadEngineFitPlan(p); !evidence.IsEvidenceCode(err, "invalid_json_evidence") {
			t.Fatalf("got %v, want EvidenceError invalid_json_evidence", err)
		}
	})
}

func TestEngineFitVerifyParity(t *testing.T) {
	tmp := t.TempDir()
	rowsStd := efCompletedRows(100, 200, false)

	planV1Linux := efPlanV1(t, "Linux")
	runV1Dir := filepath.Join(tmp, "run-v1")
	efSealRunDir(t, runV1Dir, planV1Linux, efBuildRun(planV1Linux, "engine_fit_run.v1", "vllm", "Linux", "run-v1", rowsStd, true, nil), rowsStd, efManifestDef)

	planV1Mac := efPlanV1(t, "Darwin")
	runV2Dir := filepath.Join(tmp, "run-v2-mac")
	efSealRunDir(t, runV2Dir, planV1Mac, efBuildRun(planV1Mac, "engine_fit_run.v2", "vllm", "Darwin", "run-v2", rowsStd, true, nil), rowsStd, efManifestDef)

	planV2Pair := efPlanV2Dir(t, "Darwin", []any{"vllm", "mlx-lm"})
	runV3VllmDir := filepath.Join(tmp, "run-v3-vllm")
	rowsV3Vllm := efCompletedRows(100, 200, true)
	efSealRunDir(t, runV3VllmDir, planV2Pair, efBuildRun(planV2Pair, "engine_fit_run.v3", "vllm", "Darwin", "run-v3-vllm", rowsV3Vllm, true, nil), rowsV3Vllm, efManifestDef)

	// 1 completed (int elapsed_ms) + 1 failed -> odd completed count tests _median int preservation!
	runV3MlxDir := filepath.Join(tmp, "run-v3-mlx")
	rowsV3Mlx := []map[string]any{
		efCompletedRows(80, 120, false)[0],
		{"request_id": "r000002", "case_id": "chinese", "status": "failed", "reason": "request_timeout", "response": nil},
	}
	efSealRunDir(t, runV3MlxDir, planV2Pair, efBuildRun(planV2Pair, "engine_fit_run.v3", "mlx-lm", "Darwin", "run-v3-mlx", rowsV3Mlx, false, "request_timeout"), rowsV3Mlx, efManifestDef)

	planV4 := efPlanV4Override(t)
	runV5Dir := filepath.Join(tmp, "run-v5")
	efSealRunDir(t, runV5Dir, planV4, efBuildRun(planV4, "engine_fit_run.v5", "vllm", "Linux", "run-v5", rowsStd, true, nil), rowsStd, efManifestDef)

	planWin := efPlanV2WindowsGGUF(t)
	runV6Dir := filepath.Join(tmp, "run-v6-win")
	efSealRunDir(t, runV6Dir, planWin, efBuildRun(planWin, "engine_fit_run.v6", "llama-cpp", "Windows", "run-v6", rowsStd, true, nil), rowsStd, efManifestDef)

	compDir := filepath.Join(tmp, "comparison-v3")
	runPython(t, efPyCompareBuilder, nil, runV3VllmDir, runV3MlxDir, compDir)

	ckptDir := filepath.Join(tmp, "partial-checkpoint")
	if err := os.MkdirAll(ckptDir, 0o700); err != nil {
		t.Fatal(err)
	}
	efWriteCanonFile(t, ckptDir, "plan.json", planV2Pair)
	initRows := efRequestRows(planV2Pair)
	efWriteCanonFile(t, ckptDir, "checkpoint.json", map[string]any{
		"definition": efCheckpointDef,
		"run":        efBuildRun(planV2Pair, "engine_fit_run.v3", "vllm", "Darwin", "run-ckpt", initRows, false, "run_in_progress"),
	})
	efWriteCanonFile(t, ckptDir, "requests.json", []map[string]any{
		rowsV3Vllm[0],
		{"request_id": "r000002", "case_id": "chinese", "status": "not_executed", "reason": "not_started", "response": nil},
	})

	unsealedDir := filepath.Join(tmp, "partial-unsealed")
	if err := os.MkdirAll(unsealedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	efWriteCanonFile(t, unsealedDir, "plan.json", planV1Linux)
	efWriteCanonFile(t, unsealedDir, "run.json", efBuildRun(planV1Linux, "engine_fit_run.v1", "vllm", "Linux", "run-unsealed", rowsStd, true, nil))
	efWriteCanonFile(t, unsealedDir, "requests.json", rowsStd)

	cases := []struct {
		name, dir, wantStat, wantComp string
		wantExit                      int
	}{
		{"sealed_v1", runV1Dir, "verified", "complete", 0},
		{"sealed_v2_mac", runV2Dir, "verified", "complete", 0},
		{"sealed_v3_vllm", runV3VllmDir, "verified", "complete", 0},
		{"sealed_v3_mlx", runV3MlxDir, "verified", "incomplete", 0},
		{"sealed_v5_override", runV5Dir, "verified", "complete", 0},
		{"sealed_v6_windows", runV6Dir, "verified", "complete", 0},
		{"sealed_comparison", compDir, "verified", "complete", 0},
		{"checkpoint_partial", ckptDir, "partial", "incomplete", 3},
		{"unsealed_run", unsealedDir, "partial", "complete", 3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := VerifyEngineFit(context.Background(), tc.dir)
			if err != nil {
				t.Fatalf("VerifyEngineFit(%s): %v", tc.name, err)
			}
			if res.ExitCode != tc.wantExit || res.Status != tc.wantStat || res.Completeness != tc.wantComp {
				t.Fatalf("got (%d,%s,%s), want (%d,%s,%s)",
					res.ExitCode, res.Status, res.Completeness, tc.wantExit, tc.wantStat, tc.wantComp)
			}
			pyRaw, _ := efRunPyVerifyOracle(t, tc.dir)
			assertJSONParity(t, "VerifyEngineFit/"+tc.name, efVerifyToCLIEnvelope(res), pyRaw)
		})
	}
}
