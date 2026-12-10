package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const pyDescribeScript = `
import sys
from pathlib import Path
from types import SimpleNamespace
from inferyard.config.local_engines.binding import describe
from inferyard.contracts.validation import json_bytes

result = describe(SimpleNamespace(candidate=Path(sys.argv[1])))
sys.stdout.buffer.write(json_bytes(result))
`

func TestParityDescribeLegacyValidTOML(t *testing.T) {
	fixture := filepath.Join(repoRoot(t), "cli", "tests", "fixtures", "config", "valid.toml")
	pyBytes := runPython(t, pyDescribeScript, nil, fixture)
	goDesc, err := DescribeCandidate(context.Background(), fixture, DescribeOptions{})
	if err != nil {
		t.Fatalf("Go DescribeCandidate(legacy): %v", err)
	}
	assertJSONParity(t, "describe_legacy(valid.toml)", goDesc, pyBytes)
}

func TestParityDescribeLocalLlamaCpp(t *testing.T) {
	fix := buildLlamaCppCandidateFixture(t, t.TempDir())
	pyBytes := runPython(t, pyDescribeScript, nil, fix.candidatePath)
	goDesc, err := DescribeCandidate(context.Background(), fix.candidatePath, DescribeOptions{})
	if err != nil {
		t.Fatalf("Go DescribeCandidate(llama-cpp): %v", err)
	}
	assertJSONParity(t, "describe_local(llama-cpp)", goDesc, pyBytes)
}

func TestParityDescribeLocalMLXExistingScript(t *testing.T) {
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
	pyBytes := runPython(t, pyDescribeScript, nil, fix.candidatePath)
	goDesc, err := DescribeCandidate(context.Background(), fix.candidatePath, DescribeOptions{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Go DescribeCandidate(mlx-lm): %v", err)
	}
	assertJSONParity(t, "describe_local(mlx-lm)", goDesc, pyBytes)
}

func TestParityDescribePolystrataQwen4(t *testing.T) {
	fix := buildQwen4StrataCandidateFixture(t, t.TempDir())
	pyBytes := runPython(t, pyDescribeScript, nil, fix.candidatePath)
	goDesc, err := DescribeCandidate(context.Background(), fix.candidatePath, DescribeOptions{})
	if err != nil {
		t.Fatalf("Go DescribeCandidate(qwen4 strata): %v", err)
	}
	assertJSONParity(t, "describe_local(qwen4 strata)", goDesc, pyBytes)
}

func TestParityCompilePlanFixedAndSeeded(t *testing.T) {
	const pyCompileScript = `
import json, sys
from inferyard.config.planning import compile_plan
from inferyard.contracts.validation import json_bytes

exp = json.loads(sys.stdin.read())
plan = compile_plan(exp)
sys.stdout.buffer.write(json_bytes(plan))
`
	hex64 := strings.Repeat("b", 64)
	cases := []string{"c01", "c02", "c03", "c04", "c05", "c06", "c07", "c08", "c09", "c10", "c11", "c12"}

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
			inBytes, err := canonicaljson.MarshalCompact(exp)
			if err != nil {
				t.Fatal(err)
			}
			pyBytes := runPython(t, pyCompileScript, inBytes)
			goPlan, err := CompilePlan(exp)
			if err != nil {
				t.Fatalf("Go CompilePlan(%s): %v", tc.name, err)
			}
			assertJSONParity(t, "compile_plan("+tc.name+")", goPlan, pyBytes)
		})
	}

	// Duration protocol with float budgets matches Python byte-for-byte.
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
		inBytes, err := canonicaljson.MarshalCompact(exp)
		if err != nil {
			t.Fatal(err)
		}
		pyBytes := runPython(t, pyCompileScript, inBytes)
		goPlan, err := CompilePlan(exp)
		if err != nil {
			t.Fatalf("Go CompilePlan(duration-float): %v", err)
		}
		assertJSONParity(t, "compile_plan(duration-float)", goPlan, pyBytes)
	})
}

func TestParityReadFrozenPlanAndClassifyVerifiedInputs(t *testing.T) {
	// Python writes a frozen plan; Go ReadFrozenPlan reads it and matches Python read_frozen_plan byte-for-byte.
	srcDir := t.TempDir()
	_, bndRaw := writeTestBundle(t, srcDir)
	bndSHA := evidence.SHA256Bytes(bndRaw)
	fixtureTOML, err := os.ReadFile(filepath.Join(repoRoot(t), "cli", "tests", "fixtures", "config", "valid.toml"))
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

	planDir := filepath.Join(t.TempDir(), "frozen-from-py")
	const pyWriteAndRead = `
import sys
from pathlib import Path
from inferyard.config.planning import write_plan
from inferyard.config.plan_inputs import read_frozen_plan
from inferyard.contracts.validation import json_bytes

write_plan(Path(sys.argv[1]), Path(sys.argv[2]))
plan, loaded = read_frozen_plan(Path(sys.argv[2]) / "plan.json")
out = {
    "plan": plan,
    "configs": {k: v.config.to_dict() for k, v in loaded.items()},
}
sys.stdout.buffer.write(json_bytes(out))
`
	pyOut := runPython(t, pyWriteAndRead, nil, expPath, planDir)

	goFrozen, err := ReadFrozenPlan(filepath.Join(planDir, "plan.json"))
	if err != nil {
		t.Fatalf("Go ReadFrozenPlan: %v", err)
	}
	goConfigs := map[string]any{}
	for k, v := range goFrozen.Workloads {
		goConfigs[k] = v.Config
	}
	assertJSONParity(t, "read_frozen_plan", map[string]any{
		"plan":    goFrozen.Plan,
		"configs": goConfigs,
	}, pyOut)

	// Cross-check ClassifyVerifiedInputs against Python on real zh-context-speed bundle.
	rawCSBundle, err := bundles.BundleBytes("zh-context-speed")
	if err != nil {
		t.Fatal(err)
	}
	csBundle, err := bundles.ValidateBundleBytes(rawCSBundle)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(filepath.Join(repoRoot(t), "cli", "tests", "fixtures", "config", "valid.toml"))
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
		t.Fatalf("Go ClassifyVerifiedInputs: %v", err)
	}
	const pyClassify = `
import json, sys
from inferyard.config.context_speed_profile import classify_verified_inputs
from inferyard.contracts.validation import json_bytes

payload = json.loads(sys.stdin.read())
res = classify_verified_inputs(payload["plan"], payload["config"], payload["bundle"])
sys.stdout.buffer.write(json_bytes({"profile": res}))
`
	inPayload, err := canonicaljson.MarshalCompact(map[string]any{"plan": csPlan, "config": cfg, "bundle": csBundle})
	if err != nil {
		t.Fatal(err)
	}
	pyClassBytes := runPython(t, pyClassify, inPayload)
	assertJSONParity(t, "classify_verified_inputs", map[string]any{"profile": goClass}, pyClassBytes)
}

func TestParityReadGGUFMetadata(t *testing.T) {
	tmp := t.TempDir()
	ggufPath := filepath.Join(tmp, "parity.gguf")
	raw := buildSyntheticGGUF(t, 3, 16, []ggufKV{
		{key: "general.name", kind: 8, val: "Qwen4-Parity"},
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
		t.Fatalf("Go ReadGGUFMetadata: %v", err)
	}
	const pyGGUF = `
import sys
from inferyard.platforms.gguf_metadata import read_metadata
from inferyard.contracts.validation import json_bytes

md = read_metadata(sys.argv[1], extra_keys=("qwen4exp.strata_experts", "qwen4exp.strata_tier"))
sys.stdout.buffer.write(json_bytes(md))
`
	pyMetaBytes := runPython(t, pyGGUF, nil, ggufPath)
	assertJSONParity(t, "read_gguf_metadata", goMeta, pyMetaBytes)
}
