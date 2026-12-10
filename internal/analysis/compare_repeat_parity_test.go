package analysis

import (
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func runPyCompareTrials(t *testing.T, left, right *TrialData, opts CompareTrialsOptions) []byte {
	t.Helper()
	def := "phase2.v4"
	if opts.LegacyV5 {
		def = "phase2.v3"
	}
	payload := map[string]any{
		"left": left.ComparisonMap(), "right": right.ComparisonMap(),
		"mode": opts.Mode, "performance_evidence": opts.PerformanceEvidence, "definition": def,
	}
	if opts.Mode == "" {
		payload["mode"] = nil
	}
	_, stdin := roundtripStrict(t, payload)
	script := `
import json, sys
from inferyard.analysis.comparison import compare_trials
from inferyard.contracts.validation import json_bytes
p = json.loads(sys.stdin.read())
res = compare_trials(p["left"], p["right"], mode=p["mode"], performance_evidence=p["performance_evidence"], definition=p["definition"])
sys.stdout.buffer.write(json_bytes(res))
`
	return runPython(t, script, stdin)
}

func TestCompareTrialsParityModesAndEdgeCases(t *testing.T) {
	t.Run("model_mode_with_perf_and_contextual_eligible", func(t *testing.T) {
		left, right := makeCompareTrial(0, "model", nil), makeCompareTrial(1, "model", nil)
		right.Config["model"].(map[string]any)["repo"] = "org/model-b"
		proofs := []map[string]any{makePerfProof("run-left", nil), makePerfProof("run-right", nil)}
		opts := CompareTrialsOptions{PerformanceEvidence: proofs}
		got, err := CompareTrials(left, right, opts)
		if err != nil {
			t.Fatalf("CompareTrials: %v", err)
		}
		assertParity(t, "model_mode_perf", got, runPyCompareTrials(t, left, right, opts))

		obs := asMapSlice(right.Summary["metric_observations"])
		if !ContextualMetricEligible(got, obs[2], "") {
			t.Fatal("expected L03 to be contextually eligible")
		}
		if ContextualMetricEligible(got, obs[1], "") {
			t.Fatal("expected L01 to be ineligible without first-event evidence")
		}
		if ContextualMetricEligible(got, obs[2], "c1") {
			t.Fatal("expected trial-level L03 to reject non-empty caseID")
		}
	})

	t.Run("tokenizer_diff_blocks_L04_keeps_L03", func(t *testing.T) {
		left, right := makeCompareTrial(0, "model", nil), makeCompareTrial(1, "model", nil)
		right.Config["model"].(map[string]any)["local_path"] = "/tmp/other.gguf"
		proofs := []map[string]any{makePerfProof("run-left", nil), makePerfProof("run-right", nil)}
		opts := CompareTrialsOptions{PerformanceEvidence: proofs}
		got, err := CompareTrials(left, right, opts)
		if err != nil {
			t.Fatalf("CompareTrials: %v", err)
		}
		assertParity(t, "tokenizer_diff", got, runPyCompareTrials(t, left, right, opts))
	})

	t.Run("config_threads_and_unchanged_factor", func(t *testing.T) {
		left, right := makeCompareTrial(0, "config", "conditions.threads"), makeCompareTrial(1, "config", "conditions.threads")
		right.Config["conditions"].(map[string]any)["threads"] = 8
		right.Config["engine"].(map[string]any)["startup_args"] = []string{"--threads=8", "--host", "127.0.0.1"}
		got, err := CompareTrials(left, right, CompareTrialsOptions{})
		if err != nil {
			t.Fatalf("CompareTrials: %v", err)
		}
		assertParity(t, "config_threads", got, runPyCompareTrials(t, left, right, CompareTrialsOptions{}))
		if len(ComparableArguments([]string{"-m", "a", "--threads", "4", "-c", "2048"}, "-t", "--threads")) != 2 {
			t.Fatal("unexpected ComparableArguments output")
		}
	})

	t.Run("config_quantization_lineage", func(t *testing.T) {
		left, right := makeCompareTrial(0, "config", "quantization"), makeCompareTrial(1, "config", "quantization")
		pL, linL, recL, bindL := writeTempLineageArtifacts(t, "Q4_K_M", "bytes-q4")
		pR, linR, recR, bindR := writeTempLineageArtifacts(t, "Q8_0", "bytes-q8")
		left.Config["model"].(map[string]any)["local_path"], left.Config["model"].(map[string]any)["packing"] = pL, "Q4_K_M"
		right.Config["model"].(map[string]any)["local_path"], right.Config["model"].(map[string]any)["packing"] = pR, "Q8_0"
		left.Config["quantization_artifact_binding"], right.Config["quantization_artifact_binding"] = bindL, bindR
		wL := asMapSlice(asMap(left.Plan["experiment"])["workloads"])[0]
		wR := asMapSlice(asMap(right.Plan["experiment"])["workloads"])[0]
		wL["model_lineage"], wL["model_lineage_records"] = linL, recL
		wR["model_lineage"], wR["model_lineage_records"] = linR, recR
		proofs := []map[string]any{makePerfProof("run-left", nil), makePerfProof("run-right", nil)}
		opts := CompareTrialsOptions{PerformanceEvidence: proofs}
		got, err := CompareTrials(left, right, opts)
		if err != nil {
			t.Fatalf("CompareTrials: %v", err)
		}
		assertParity(t, "config_quantization", got, runPyCompareTrials(t, left, right, opts))
	})

	t.Run("side_by_side_unknown_and_isclose", func(t *testing.T) {
		left, right := makeCompareTrial(0, "model", nil), makeCompareTrial(1, "config", "threads")
		left.Config["conditions"].(map[string]any)["cache_policy"] = "unknown"
		right.Identity["runtime_library_hashes"] = map[string]any{}
		effR := pathGet(right.Identity, "effective_parameters.parameters").(map[string]any)
		effR["temperature"] = map[string]any{"verification": "verified", "effective": 1e-7}
		effR["top_p"] = map[string]any{"verification": "verified", "effective": 1.001}
		got, err := CompareTrials(left, right, CompareTrialsOptions{})
		if err != nil {
			t.Fatalf("CompareTrials: %v", err)
		}
		assertParity(t, "side_by_side_unknown_isclose", got, runPyCompareTrials(t, left, right, CompareTrialsOptions{}))
	})

	t.Run("darwin_power_policy_normalization", func(t *testing.T) {
		left, right := makeCompareTrial(0, "model", nil), makeCompareTrial(1, "model", nil)
		pp := map[string]any{
			"source": PowerPolicySource, "ac_online": true,
			"low_power_mode": 0, "power_mode": "unsupported", "power_mode_supported": false,
		}
		for _, td := range []*TrialData{left, right} {
			td.EnvironmentStart = map[string]any{
				"platform": "Darwin", "architecture": "arm64", "cpu_model": "M3", "kernel": "23.0",
				"ac_online": true, "profile": "normal", "macos_power_policy": pp,
				"logical_cpus": 8, "memory_total_bytes": int64(16_000_000_000),
			}
			c := td.Config["conditions"].(map[string]any)
			c["governor"], c["epp"], c["require_epp_match"], c["macos_power_policy"] = "schedutil", "balance", true, pp
		}
		right.Config["conditions"].(map[string]any)["governor"] = "powersave"
		got, err := CompareTrials(left, right, CompareTrialsOptions{})
		if err != nil {
			t.Fatalf("CompareTrials: %v", err)
		}
		assertParity(t, "darwin_power_policy", got, runPyCompareTrials(t, left, right, CompareTrialsOptions{}))
	})

	t.Run("engine_mode_and_local_profile_blocker", func(t *testing.T) {
		left := makeLocalEngineTrial(0, "llama-cpp", "/tmp/a.gguf", "Q4_K_M", 101, 1_060_000_000, 10)
		right := makeLocalEngineTrial(1, "mlx-lm", "/tmp/b-dir", "4bit", 102, 1_055_000_000, 12)
		gotEng, err := CompareTrials(left, right, CompareTrialsOptions{Mode: "engine"})
		if err != nil {
			t.Fatalf("CompareTrials engine: %v", err)
		}
		assertParity(t, "engine_mode_cross_format", gotEng, runPyCompareTrials(t, left, right, CompareTrialsOptions{Mode: "engine"}))

		gotModel, err := CompareTrials(left, right, CompareTrialsOptions{Mode: "model"})
		if err != nil {
			t.Fatalf("CompareTrials local model: %v", err)
		}
		assertParity(t, "local_profile_non_engine", gotModel, runPyCompareTrials(t, left, right, CompareTrialsOptions{Mode: "model"}))
	})

	t.Run("legacy_v5_implementation_identity", func(t *testing.T) {
		left, right := makeCompareTrial(0, "model", nil), makeCompareTrial(1, "model", nil)
		left.Run["implementation_identity"] = makeLegacyImplIdentity(t, "1.0.0", nil)
		right.Run["implementation_identity"] = makeLegacyImplIdentity(t, "1.0.0", nil)
		opts := CompareTrialsOptions{LegacyV5: true}
		got, err := CompareTrials(left, right, opts)
		if err != nil {
			t.Fatalf("CompareTrials v5: %v", err)
		}
		assertParity(t, "legacy_v5_impl_identity", got, runPyCompareTrials(t, left, right, opts))
	})

	t.Run("perf_engine_rate_and_resource_windows", func(t *testing.T) {
		left, right := makeCompareTrial(0, "model", nil), makeCompareTrial(1, "model", nil)
		addEngineRateFixture(left, 50.0)
		addEngineRateFixture(right, 40.0)
		assess := map[string]any{
			"engine_rate_assessments": map[string]any{
				"L06": map[string]any{"passed": true, "definition": "engine_rate_abba.v1", "timing_definition": "prism.adfffbe41.timings.v1", "tolerance_ratio": 0.05},
			},
		}
		opts := CompareTrialsOptions{PerformanceEvidence: []map[string]any{makePerfProof("run-left", assess), makePerfProof("run-right", assess)}}
		gotRate, err := CompareTrials(left, right, opts)
		if err != nil {
			t.Fatalf("CompareTrials engine_rate: %v", err)
		}
		assertParity(t, "perf_engine_rate", gotRate, runPyCompareTrials(t, left, right, opts))

		leftR, rightR := makeCompareTrial(0, "model", nil), makeCompareTrial(1, "model", nil)
		addResourceWindowFixture(leftR, 1_000_000, 10_000_000)
		addResourceWindowFixture(rightR, 1_500_000, 10_000_000)
		optsR := CompareTrialsOptions{PerformanceEvidence: []map[string]any{makePerfProof("run-left", nil), makePerfProof("run-right", nil)}}
		gotRes, err := CompareTrials(leftR, rightR, optsR)
		if err != nil {
			t.Fatalf("CompareTrials resource: %v", err)
		}
		assertParity(t, "perf_resource_windows", gotRes, runPyCompareTrials(t, leftR, rightR, optsR))
	})
}

func TestFirstBodyParity(t *testing.T) {
	events := []map[string]any{
		{"request_id": "r1", "event_type": "content", "monotonic_ns": int64(10), "data": map[string]any{"text": "  <think>"}},
		{"request_id": "r1", "event_type": "content", "monotonic_ns": int64(20), "data": map[string]any{"text": "\n</think>\n"}},
		{"request_id": "r1", "event_type": "content", "monotonic_ns": int64(30), "data": map[string]any{"text": "正文"}},
		{"request_id": "r2", "event_type": "content", "monotonic_ns": int64(40), "data": map[string]any{"text": "<t"}},
		{"request_id": "r3", "event_type": "content", "monotonic_ns": int64(50), "data": map[string]any{"text": "<think>\n</think>"}},
		{"request_id": "r4", "event_type": "reasoning", "monotonic_ns": int64(60), "data": map[string]any{"text": "<think>thought"}},
	}
	td := &TrialData{
		Requests: []map[string]any{
			{"request_id": "r1"}, {"request_id": "r2"}, {"request_id": "r3"}, {"request_id": "r4"}, {"request_id": "r5"},
		},
	}
	_, stdin := roundtripStrict(t, map[string]any{"requests": td.Requests, "events": events})
	AttachFirstBody(td, events)
	script := `
import json, sys
from inferyard.analysis.first_body import attach_first_body
from inferyard.contracts.validation import json_bytes
p = json.loads(sys.stdin.read())
data = {"requests": p["requests"]}
attach_first_body(data, p["events"])
sys.stdout.buffer.write(json_bytes(data["requests"]))
`
	assertParity(t, "attach_first_body", td.Requests, runPython(t, script, stdin))
}

func TestRepetitionMetricsParity(t *testing.T) {
	plan, trials, pyRuns := makeRepetitionFixture(t)
	gotGroups, err := ComputeRepetitionMetrics(plan, trials)
	if err != nil {
		t.Fatalf("ComputeRepetitionMetrics: %v", err)
	}
	_, stdin := roundtripStrict(t, map[string]any{"plan": plan, "runs": pyRuns})
	script := `
import json, sys
from pathlib import Path
from inferyard.analysis.repetition_metrics import repetition_metrics
from inferyard.contracts.validation import json_bytes
p = json.loads(sys.stdin.read())
for r in p["runs"]:
    if "path" in r:
        r["path"] = Path(r["path"])
sys.stdout.buffer.write(json_bytes(repetition_metrics(p["plan"], p["runs"])))
`
	assertParity(t, "repetition_metrics", gotGroups, runPython(t, script, stdin))

	versions := asMap(asMap(plan["experiment"])["definition_versions"])
	evRefs := []map[string]any{{"path": "plan.json", "sha256": strings.Repeat("e", 64)}}
	producer := strings.Repeat("9", 64)
	gotAnalysis, err := MakeRepetitionAnalysis(gotGroups[0], trials, versions, evRefs, producer)
	if err != nil {
		t.Fatalf("MakeRepetitionAnalysis: %v", err)
	}
	_, stdinA := roundtripStrict(t, map[string]any{
		"group": gotGroups[0], "runs": pyRuns, "versions": versions, "evidence": evRefs, "producer": producer,
	})
	scriptA := `
import json, sys
from pathlib import Path
from inferyard.analysis.repetition_metrics import make_analysis
from inferyard.contracts.validation import json_bytes
p = json.loads(sys.stdin.read())
for r in p["runs"]:
    if "path" in r:
        r["path"] = Path(r["path"])
res = make_analysis(p["group"], p["runs"], p["versions"], p["evidence"], producer=p["producer"])
sys.stdout.buffer.write(json_bytes(res))
`
	assertParity(t, "make_repetition_analysis", gotAnalysis, runPython(t, scriptA, stdinA))

	// Error edge case: case order mismatch
	trials[0].Requests[0]["case_id"], trials[0].Requests[1]["case_id"] = "c-qa-2", "c-qa-1"
	if _, err := ComputeRepetitionMetrics(plan, trials); err == nil || !strings.Contains(err.Error(), "repetition_case_order_mismatch") {
		t.Fatalf("expected repetition_case_order_mismatch, got %v", err)
	}
	_, _ = canonicaljson.MarshalCompact(gotGroups)
}
