package config

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/evidence"
)

func TestDescribeLegacyAndLocalCandidatesContract(t *testing.T) {
	fixture := validFixturePath(t)
	goDesc, err := DescribeCandidate(context.Background(), fixture, DescribeOptions{})
	if err != nil {
		t.Fatalf("DescribeCandidate(legacy): %v", err)
	}
	if goDesc["definition"] != LegacyDescriptionDefinition || goDesc["adapter"] != "prism_llama_server_v1" {
		t.Fatalf("unexpected legacy description: %+v", goDesc)
	}

	llamaFix := buildLlamaCppCandidateFixture(t, t.TempDir())
	llamaDesc, err := DescribeCandidate(context.Background(), llamaFix.candidatePath, DescribeOptions{})
	if err != nil {
		t.Fatalf("DescribeCandidate(llama-cpp): %v", err)
	}
	if llamaDesc["definition"] != LocalDescriptionDefinition || llamaDesc["family"] != "llama-cpp" || llamaDesc["bound"] != false {
		t.Fatalf("unexpected llama-cpp description: %+v", llamaDesc)
	}

	strataFix := buildQwen4StrataCandidateFixture(t, t.TempDir())
	strataDesc, err := DescribeCandidate(context.Background(), strataFix.candidatePath, DescribeOptions{})
	if err != nil {
		t.Fatalf("DescribeCandidate(qwen4 strata): %v", err)
	}
	if strataDesc["definition"] != LocalDescriptionDefinition || strataDesc["family"] != "strata" {
		t.Fatalf("unexpected strata description: %+v", strataDesc)
	}
}

func TestDescribeLocalMLXExistingScript(t *testing.T) {
	requireDarwinArm64(t)
	tmp := t.TempDir()
	scriptPath := filepath.Join(tmp, "local_engine", "mlx_server.py")
	if err := os.MkdirAll(filepath.Dir(scriptPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptPath, []byte("# mlx server\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fix := buildMLXCandidateFixture(t, tmp, []string{scriptPath, "--model", "$MODEL", "--max-model-len", "8192"})
	goDesc, err := DescribeCandidate(context.Background(), fix.candidatePath, DescribeOptions{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("DescribeCandidate(mlx-lm): %v", err)
	}
	if goDesc["definition"] != LocalDescriptionDefinition || goDesc["family"] != "mlx-lm" {
		t.Fatalf("unexpected mlx-lm description: %+v", goDesc)
	}
}

func TestCompilePlanFixedSeededAndDuration(t *testing.T) {
	hex64 := strings.Repeat("b", 64)
	cases := []string{"c01", "c02", "c03", "c04", "c05", "c06", "c07", "c08", "c09", "c10", "c11", "c12"}

	orders := map[string][]any{}
	for _, tc := range []struct {
		name  string
		order string
		seed  any
	}{
		{"fixed", "fixed", nil},
		{"seeded-0", "seeded", int64(0)},
		{"seeded-42", "seeded", int64(42)},
		{"seeded-999999", "seeded", int64(999999)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exp := buildValidExperimentMap(t, "config.toml", hex64, "bundle.json", hex64, cases, tc.order, tc.seed)
			p1, err := CompilePlan(exp)
			if err != nil {
				t.Fatalf("CompilePlan(%s): %v", tc.name, err)
			}
			p2, err := CompilePlan(exp)
			if err != nil {
				t.Fatalf("CompilePlan(%s) repeat: %v", tc.name, err)
			}
			if p1["plan_sha256"] != p2["plan_sha256"] {
				t.Fatalf("non-deterministic plan_sha256: %v vs %v", p1["plan_sha256"], p2["plan_sha256"])
			}
			trial := p1["trials"].([]any)[0].(map[string]any)
			order := trial["case_order"].([]any)
			if len(order) != len(cases) {
				t.Fatalf("case_order len = %d, want %d", len(order), len(cases))
			}
			orders[tc.name] = order
		})
	}
	if reflect.DeepEqual(orders["fixed"], orders["seeded-42"]) {
		t.Fatalf("expected seeded-42 order to differ from fixed order")
	}
	if reflect.DeepEqual(orders["seeded-42"], orders["seeded-999999"]) {
		t.Fatalf("expected distinct seeds to produce different case_order")
	}

	t.Run("duration-float", func(t *testing.T) {
		exp := buildValidExperimentMap(t, "config.toml", hex64, "bundle.json", hex64, []string{"c01", "c02"}, "fixed", nil)
		w := exp["workloads"].([]any)[0].(map[string]any)
		w["purpose"] = "stability"
		w["timeout_seconds"] = float64(12.5)
		w["overhead_budget_seconds"] = float64(1.5)
		w["protocol"] = map[string]any{
			"kind":                              "duration",
			"case_ids":                          []any{"c01", "c02"},
			"duration_seconds":                  float64(60.0),
			"max_requests":                      int64(20),
			"window_seconds":                    float64(15.0),
			"min_completed_per_case_per_window": int64(1),
			"drain_timeout_seconds":             float64(15.0),
		}
		goPlan, err := CompilePlan(exp)
		if err != nil {
			t.Fatalf("CompilePlan(duration-float): %v", err)
		}
		if hash, err := PlanHash(goPlan); err != nil || hash != goPlan["plan_sha256"] {
			t.Fatalf("duration plan hash mismatch: %s vs %v (err=%v)", hash, goPlan["plan_sha256"], err)
		}
		if _, ok := goPlan["total_budget_seconds"].(float64); !ok {
			t.Fatalf("expected float64 total_budget_seconds for float duration budgets, got %T", goPlan["total_budget_seconds"])
		}
	})
}

func TestWriteReadFrozenPlanAndClassifyVerifiedInputs(t *testing.T) {
	srcDir := t.TempDir()
	_, bndRaw := writeTestBundle(t, srcDir)
	bndSHA := evidence.SHA256Bytes(bndRaw)
	fixtureTOML, err := os.ReadFile(validFixturePath(t))
	if err != nil {
		t.Fatal(err)
	}
	cfgText := strings.Replace(string(fixtureTOML), `path = "../contracts/bundle.valid.json"`, `path = "bundle.json"`, 1)
	if err := os.WriteFile(filepath.Join(srcDir, "config.toml"), []byte(cfgText), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgSHA := evidence.SHA256Bytes([]byte(cfgText))
	bdoc, err := bundles.ValidateBundleBytes(bndRaw)
	if err != nil {
		t.Fatal(err)
	}
	var caseIDs []string
	for _, rc := range bdoc["cases"].([]any) {
		caseIDs = append(caseIDs, rc.(map[string]any)["case_id"].(string))
	}
	exp := buildValidExperimentMap(t, "config.toml", cfgSHA, "bundle.json", bndSHA, caseIDs, "seeded", int64(1337))
	expPath := filepath.Join(srcDir, "experiment.json")
	writeCanonicalJSONFile(t, expPath, exp)

	planDir := filepath.Join(t.TempDir(), "frozen-plan")
	writtenPlan, err := WritePlan(expPath, planDir, "")
	if err != nil {
		t.Fatalf("WritePlan: %v", err)
	}
	goFrozen, err := ReadFrozenPlan(filepath.Join(planDir, "plan.json"))
	if err != nil {
		t.Fatalf("ReadFrozenPlan: %v", err)
	}
	if goFrozen.Plan["plan_sha256"] != writtenPlan["plan_sha256"] || len(goFrozen.Workloads) != 1 {
		t.Fatalf("ReadFrozenPlan mismatch: sha=%v vs %v workloads=%d", goFrozen.Plan["plan_sha256"], writtenPlan["plan_sha256"], len(goFrozen.Workloads))
	}

	// Verify ClassifyVerifiedInputs on real zh-context-speed bundle.
	rawCSBundle, err := bundles.BundleBytes("zh-context-speed")
	if err != nil {
		t.Fatal(err)
	}
	csBundle, err := bundles.ValidateBundleBytes(rawCSBundle)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(validFixturePath(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg["bundle"].(map[string]any)["version"] = ContextSpeedBundleVersion
	cfg["generation"] = ContextSpeedGeneration()
	cfg["conditions"].(map[string]any)["context_size"] = int64(131072)
	cfg["conditions"].(map[string]any)["cache_policy"] = "disabled"
	cfg["engine"].(map[string]any)["startup_args"] = []any{
		"-m", "/models/m.gguf", "-c", "131072", "-np", "1", "--reasoning", "off",
		"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0",
	}
	hex64 := strings.Repeat("c", 64)
	csExp := map[string]any{
		"schema_version": int64(3), "experiment_id": "exp-cs-128k", "name": "CS 128k",
		"profile": ContextSpeedProfile,
		"definition_versions": map[string]any{"measurement": "phase2.v1", "scoring": "phase2.v3", "comparison": "phase2.v1"},
		"execution":           map[string]any{"concurrency": int64(1), "automatic_retries": int64(0), "order": "fixed", "seed": nil, "service_transition": "operator_verified"},
		"comparison":          map[string]any{"mode": "model", "factor": nil},
		"budget":              map[string]any{"max_requests": int64(5), "max_wall_seconds": int64(10000), "min_disk_bytes": int64(1024), "min_available_memory_bytes": int64(1024)},
		"workloads": []any{map[string]any{
			"workload_id": "wl-128k", "purpose": "performance",
			"config": map[string]any{"path": "c.toml", "sha256": hex64},
			"bundle": map[string]any{"path": "b.json", "sha256": hex64},
			"protocol": map[string]any{"kind": "fixed", "case_ids": []any{"context-speed-128k"}},
			"repeats": int64(5), "timeout_seconds": int64(180), "overhead_budget_seconds": int64(0),
			"input_target_tokens": nil, "output_budget_tokens": int64(256), "output_mode": FixedOutputMode,
		}},
	}
	csPlan, err := CompilePlan(csExp)
	if err != nil {
		t.Fatal(err)
	}
	goClass, err := ClassifyVerifiedInputs(csPlan, cfg, csBundle)
	if err != nil {
		t.Fatalf("ClassifyVerifiedInputs: %v", err)
	}
	if goClass != ContextSpeedProfile {
		t.Fatalf("ClassifyVerifiedInputs = %q, want %q", goClass, ContextSpeedProfile)
	}
}

func TestReadGGUFMetadataContract(t *testing.T) {
	tmp := t.TempDir()
	ggufPath := filepath.Join(tmp, "contract.gguf")
	raw := buildSyntheticGGUF(t, 3, 16, []ggufKV{
		{key: "general.name", kind: 8, val: "Qwen4-Contract"},
		{key: "general.architecture", kind: 8, val: "qwen4exp"},
		{key: "general.file_type", kind: 4, val: uint32(143)},
		{key: "qwen4exp.context_length", kind: 4, val: uint32(262144)},
		{key: "qwen4exp.block_count", kind: 4, val: uint32(32)},
		{key: "tokenizer.ggml.tokens", kind: 9, val: []string{"a", "b", "c"}},
		{key: "qwen4exp.strata_experts", kind: 8, val: "Qwen4-35B-A3B-Ultra.strata"},
		{key: "qwen4exp.strata_tier", kind: 8, val: "ultra"},
	})
	if err := os.WriteFile(ggufPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	goMeta, err := ReadGGUFMetadata(ggufPath, "qwen4exp.strata_experts", "qwen4exp.strata_tier")
	if err != nil {
		t.Fatalf("ReadGGUFMetadata: %v", err)
	}
	if goMeta["general.name"] != "Qwen4-Contract" || goMeta["general.architecture"] != "qwen4exp" ||
		goMeta["qwen4exp.strata_experts"] != "Qwen4-35B-A3B-Ultra.strata" || goMeta["qwen4exp.strata_tier"] != "ultra" {
		t.Fatalf("unexpected GGUF metadata: %+v", goMeta)
	}
}
