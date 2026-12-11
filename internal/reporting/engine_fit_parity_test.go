package reporting

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func TestEngineFitPlanContracts(t *testing.T) {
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
			wantBytes, err := canonicaljson.MarshalCompact(plan)
			if err != nil {
				t.Fatal(err)
			}
			assertCanonicalEqual(t, "LoadEngineFitPlan/"+name, got, wantBytes)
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
		if asMapSlice(got["cases"])[0]["prompt"] != "emoji \U0001f600 and literal \\ud800" {
			t.Fatalf("prompt roundtrip mismatch: %q", asMapSlice(got["cases"])[0]["prompt"])
		}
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

func TestEngineFitVerifyContracts(t *testing.T) {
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

	// 1 completed (int elapsed_ms) + 1 failed -> odd completed count tests median int preservation!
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
	if compRes := ExecuteEngineFitCompare(context.Background(), []string{runV3VllmDir, runV3MlxDir}, compDir); compRes.ExitCode != 0 {
		t.Fatalf("ExecuteEngineFitCompare failed: %+v", compRes)
	}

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
		name, dir, wantStat, wantComp, wantKind string
		wantExit                                int
	}{
		{"sealed_v1", runV1Dir, "verified", "complete", "engine_fit_run", 0},
		{"sealed_v2_mac", runV2Dir, "verified", "complete", "engine_fit_run", 0},
		{"sealed_v3_vllm", runV3VllmDir, "verified", "complete", "engine_fit_run", 0},
		{"sealed_v3_mlx", runV3MlxDir, "verified", "incomplete", "engine_fit_run", 0},
		{"sealed_v5_override", runV5Dir, "verified", "complete", "engine_fit_run", 0},
		{"sealed_v6_windows", runV6Dir, "verified", "complete", "engine_fit_run", 0},
		{"sealed_comparison", compDir, "verified", "complete", "engine_fit_comparison", 0},
		{"checkpoint_partial", ckptDir, "partial", "incomplete", "engine_fit_run", 3},
		{"unsealed_run", unsealedDir, "partial", "complete", "engine_fit_run", 3},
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
			if asString(res.Details["kind"]) != tc.wantKind {
				t.Fatalf("kind = %v, want %s", res.Details["kind"], tc.wantKind)
			}
			assertCanonicalValid(t, "VerifyEngineFit/"+tc.name, res.Details)
		})
	}
}
