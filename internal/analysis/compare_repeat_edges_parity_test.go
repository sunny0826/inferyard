package analysis

import (
	"strings"
	"testing"
)

func TestCompareTrialsAdditionalModesParity(t *testing.T) {
	t.Run("config_cache_policy_factor", func(t *testing.T) {
		left := makeCompareTrial(0, "config", "cache_policy")
		right := makeCompareTrial(1, "config", "cache_policy")
		left.Config["conditions"].(map[string]any)["cache_policy"] = "disabled"
		right.Config["conditions"].(map[string]any)["cache_policy"] = "warm"
		got, err := CompareTrials(left, right, CompareTrialsOptions{})
		if err != nil {
			t.Fatalf("CompareTrials cache_policy: %v", err)
		}
		assertParity(t, "cache_policy", got, runPyCompareTrials(t, left, right, CompareTrialsOptions{}))
	})

	t.Run("perf_first_event_and_block_gap_modes", func(t *testing.T) {
		left := makeCompareTrial(0, "model", nil)
		right := makeCompareTrial(1, "model", nil)
		right.Config["model"].(map[string]any)["repo"] = "org/model-b"
		for i, td := range []*TrialData{left, right} {
			delta := int64(i * 5_000_000)
			td.Requests[0]["t_first_content_ns"] = int64(1_050_000_000) + delta
			td.Requests[0]["t_first_answer_ns"] = int64(1_050_000_000) + delta
			td.Requests[0]["arrival_capture"] = map[string]any{"streaming": true, "source": "decoded_delta"}
			td.Requests[0]["block_arrivals"] = []map[string]any{
				{"index": int64(1), "channel": "content", "monotonic_ns": int64(1_050_000_000)},
				{"index": int64(2), "channel": "content", "monotonic_ns": int64(1_070_000_000) + delta},
				{"index": int64(3), "channel": "content", "monotonic_ns": int64(1_090_000_000) + 2*delta},
			}
			obs := asMapSlice(td.Summary["metric_observations"])
			obs = append(obs,
				map[string]any{
					"metric_id": "L02", "statistic": "p50", "group": map[string]any{"category": "qa", "error_category": nil},
					"request_id": nil, "source": "same", "layer": "client", "definition_version": "v2",
					"unit": "ms", "value": 50.0 + 5.0*float64(i), "missing_reason": nil, "sample_count": 1, "excluded": 0,
					"comparison_eligible": false, "limitations": []string{"performance_comparison_gate_pending"},
				},
				map[string]any{
					"metric_id": "L05", "statistic": "within_request_p50", "group": map[string]any{"category": "qa", "error_category": nil},
					"request_id": td.Requests[0]["request_id"], "source": "decoded_delta_arrivals", "layer": "client", "definition_version": "v2",
					"unit": "ms", "value": 20.0 + 5.0*float64(i), "missing_reason": nil, "sample_count": 2, "excluded": 0,
					"comparison_eligible": false, "limitations": []string{"performance_comparison_gate_pending"},
				},
			)
			td.Summary["metric_observations"] = obs
		}
		feAssess := map[string]any{
			"first_event_assessments": map[string]any{
				"L01": map[string]any{"passed": true, "definition": "first_event_abba.v1", "tolerance_ratio": 0.05},
				"L02": map[string]any{"passed": true, "definition": "first_event_abba.v1", "tolerance_ratio": 0.05},
			},
		}
		optsFE := CompareTrialsOptions{PerformanceEvidence: []map[string]any{
			makePerfProof("run-left", feAssess), makePerfProof("run-right", feAssess),
		}}
		gotFE, err := CompareTrials(left, right, optsFE)
		if err != nil {
			t.Fatalf("CompareTrials first_event: %v", err)
		}
		assertParity(t, "perf_first_event", gotFE, runPyCompareTrials(t, left, right, optsFE))

		bgAssess := map[string]any{
			"block_gap_assessments": map[string]any{
				"within_request_p50": map[string]any{"passed": true, "definition": "block_gap_abba.v1", "tolerance_ms": 2.0},
			},
		}
		optsBG := CompareTrialsOptions{PerformanceEvidence: []map[string]any{
			makePerfProof("run-left", bgAssess), makePerfProof("run-right", bgAssess),
		}}
		gotBG, err := CompareTrials(left, right, optsBG)
		if err != nil {
			t.Fatalf("CompareTrials block_gap: %v", err)
		}
		assertParity(t, "perf_block_gap", gotBG, runPyCompareTrials(t, left, right, optsBG))
	})
}

func TestEngineCompareRunSetRejectionsParity(t *testing.T) {
	planSHA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	defVers := map[string]any{"measurement": "phase2.v4", "scoring": "phase2.v3", "comparison": "engine-comparison.v2"}
	plan := map[string]any{
		"plan_sha256": planSHA,
		"experiment": map[string]any{
			"experiment_id":       "exp-rs",
			"definition_versions": defVers,
			"comparison":          map[string]any{"mode": "engine", "factor": nil},
			"workloads": []map[string]any{
				{"workload_id": "block-01-a-zh-smoke", "repeats": 1, "protocol": map[string]any{"kind": "fixed"}, "bundle": map[string]any{"sha256": strings.Repeat("b", 64)}},
				{"workload_id": "block-02-b-zh-smoke", "repeats": 1, "protocol": map[string]any{"kind": "fixed"}, "bundle": map[string]any{"sha256": strings.Repeat("b", 64)}},
				{"workload_id": "block-03-a-zh-smoke", "repeats": 1, "protocol": map[string]any{"kind": "fixed"}, "bundle": map[string]any{"sha256": strings.Repeat("b", 64)}},
				{"workload_id": "block-04-b-zh-smoke", "repeats": 1, "protocol": map[string]any{"kind": "fixed"}, "bundle": map[string]any{"sha256": strings.Repeat("b", 64)}},
				{"workload_id": "block-05-a-zh-smoke", "repeats": 1, "protocol": map[string]any{"kind": "fixed"}, "bundle": map[string]any{"sha256": strings.Repeat("b", 64)}},
				{"workload_id": "block-06-b-zh-smoke", "repeats": 1, "protocol": map[string]any{"kind": "fixed"}, "bundle": map[string]any{"sha256": strings.Repeat("b", 64)}},
			},
		},
		"trials": []map[string]any{
			{"trial_id": "t-0", "workload_id": "block-01-a-zh-smoke", "repeat_index": 0, "requires_service_handoff": true},
			{"trial_id": "t-1", "workload_id": "block-02-b-zh-smoke", "repeat_index": 0, "requires_service_handoff": true},
			{"trial_id": "t-2", "workload_id": "block-03-a-zh-smoke", "repeat_index": 0, "requires_service_handoff": true},
			{"trial_id": "t-3", "workload_id": "block-04-b-zh-smoke", "repeat_index": 0, "requires_service_handoff": true},
			{"trial_id": "t-4", "workload_id": "block-05-a-zh-smoke", "repeat_index": 0, "requires_service_handoff": true},
			{"trial_id": "t-5", "workload_id": "block-06-b-zh-smoke", "repeat_index": 0, "requires_service_handoff": true},
		},
	}
	makeRun := func(rid, tid, family string, pid, ticks int64, prev any) map[string]any {
		td := makeLocalEngineTrial(0, family, "/tmp/m", "4bit", pid, 1_050_000_000, 10)
		td.Run["run_id"] = rid
		td.Run["trial_id"] = tid
		td.Run["relation"] = "initial"
		td.Run["plan_sha256"] = planSHA
		td.Run["experiment_id"] = "exp-rs"
		td.Run["definition_versions"] = defVers
		td.Config["endpoint"] = map[string]any{"url": "http://127.0.0.1:8080", "server_pid": pid, "process_start_ticks": ticks}
		m := td.RawMap()
		m["path"] = "/runs/" + rid
		m["service_binding"] = map[string]any{"effective_endpoint": td.Config["endpoint"], "previous_run_id": prev}
		return m
	}
	runs := []map[string]any{
		makeRun("r-01", "t-0", "mlx-lm", 100, 500, nil),
		makeRun("r-02", "t-0", "mlx-lm", 101, 501, "r-01"),   // duplicate attempt
		makeRun("r-03", "t-1", "omlx", 100, 500, "r-01"),     // service_not_replaced
		makeRun("r-04", "t-999", "omlx", 102, 502, "r-03"),   // unplanned trial
		makeRun("r-05", "t-2", "omlx", 103, 503, "bad-prev"), // broken handoff
	}
	slots, err := ComparisonSlots(plan)
	if err != nil {
		t.Fatalf("ComparisonSlots: %v", err)
	}
	got := BuildEngineComparisonRunSet(plan, slots, runs, nil, true)
	_, stdin := roundtripStrict(t, map[string]any{"plan": plan, "runs": runs})
	script := `
import json, sys
from inferyard.analysis.engine_comparison_runset import build_run_set
from inferyard.config.comparison_plan import comparison_slots
from inferyard.contracts.validation import json_bytes
p = json.loads(sys.stdin.read())
slots = comparison_slots(p["plan"])
sys.stdout.buffer.write(json_bytes(build_run_set(p["plan"], slots, p["runs"], [], plan_hash_ok=True)))
`
	assertParity(t, "build_run_set_rejections", got, runPython(t, script, stdin))
}

func TestRepetitionMetricsEdgeCasesParity(t *testing.T) {
	runPyRep := func(t *testing.T, plan map[string]any, pyRuns []map[string]any) []byte {
		t.Helper()
		_, stdin := roundtripStrict(t, map[string]any{"plan": plan, "trials": pyRuns})
		script := `
import json, sys
from inferyard.analysis.repetition_metrics import repetition_metrics
from inferyard.contracts.validation import json_bytes
p = json.loads(sys.stdin.read())
sys.stdout.buffer.write(json_bytes(repetition_metrics(p["plan"], p["trials"])))
`
		return runPython(t, script, stdin)
	}

	t.Run("missing_repeat", func(t *testing.T) {
		plan, trials, pyRuns := makeRepetitionFixture(t)
		got, err := ComputeRepetitionMetrics(plan, trials[:2])
		if err != nil {
			t.Fatalf("ComputeRepetitionMetrics missing: %v", err)
		}
		assertParity(t, "rep_missing", got, runPyRep(t, plan, pyRuns[:2]))
	})

	t.Run("incomplete_repeat", func(t *testing.T) {
		plan, trials, pyRuns := makeRepetitionFixture(t)
		trials[1].Summary["completeness"] = "incomplete"
		pyRuns[1]["summary"].(map[string]any)["completeness"] = "incomplete"
		got, err := ComputeRepetitionMetrics(plan, trials)
		if err != nil {
			t.Fatalf("ComputeRepetitionMetrics incomplete: %v", err)
		}
		assertParity(t, "rep_incomplete", got, runPyRep(t, plan, pyRuns))
	})

	t.Run("case_order_mismatch", func(t *testing.T) {
		plan, trials, pyRuns := makeRepetitionFixture(t)
		planTrials := plan["trials"].([]map[string]any)
		planTrials[1]["case_order"] = []string{"c-qa-2", "c-qa-1", "c-perf-1"}
		_, err := ComputeRepetitionMetrics(plan, trials)
		if err == nil || !strings.Contains(err.Error(), "repetition_case_order_mismatch") {
			t.Fatalf("expected repetition_case_order_mismatch error, got %v", err)
		}
		_, stdin := roundtripStrict(t, map[string]any{"plan": plan, "trials": pyRuns})
		script := `
import json, sys
from inferyard.analysis.repetition_metrics import repetition_metrics
p = json.loads(sys.stdin.read())
try:
    repetition_metrics(p["plan"], p["trials"])
    sys.stdout.write("NO_ERROR")
except Exception as exc:
    sys.stdout.write(str(exc))
`
		pyOut := string(runPython(t, script, stdin))
		if !strings.Contains(pyOut, "repetition_case_order_mismatch") {
			t.Fatalf("expected python repetition_case_order_mismatch, got %q", pyOut)
		}
	})
}
