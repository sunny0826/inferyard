package reporting

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

func buildRepeatBatchFixtures(t *testing.T, base string, bundle map[string]any, cur int64) (repBatch, unsealedRepBatch string) {
	t.Helper()
	repBatch = filepath.Join(base, "repeat_batch")
	fpDir := filepath.Join(repBatch, "frozen-plan")
	for _, sub := range []string{"configs", "bundles", "runtime-configs"} {
		if err := os.MkdirAll(filepath.Join(fpDir, sub), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", sub, err)
		}
	}
	bndFile := filepath.Join(fpDir, "bundles", "w1.json")
	bndBytes := writeCanonicalFile(t, bndFile, bundle)

	repCfg, _ := loadValidReportingConfig(t, bndFile, asString(bundle["version"]))
	tomlText, err := config.RenderTOML(repCfg)
	if err != nil {
		t.Fatalf("RenderTOML: %v", err)
	}
	cfgSrcBytes := []byte(tomlText)
	if err := os.WriteFile(filepath.Join(fpDir, "configs", "w1.toml"), cfgSrcBytes, 0o600); err != nil {
		t.Fatalf("write w1.toml: %v", err)
	}

	cases := bundle["cases"].([]any)
	caseIDs := make([]any, len(cases))
	for i, rc := range cases {
		caseIDs[i] = asMap(rc)["case_id"]
	}
	repWorkload := map[string]any{
		"workload_id":             "w-rep",
		"purpose":                 "quality",
		"config":                  map[string]any{"path": "configs/w1.toml", "sha256": evidence.SHA256Bytes(cfgSrcBytes)},
		"bundle":                  map[string]any{"path": "bundles/w1.json", "sha256": evidence.SHA256Bytes(bndBytes)},
		"protocol":                map[string]any{"kind": "fixed", "case_ids": caseIDs},
		"repeats":                 int64(2),
		"input_target_tokens":     nil,
		"output_budget_tokens":    int64(512),
		"timeout_seconds":         int64(180),
		"overhead_budget_seconds": 10.0,
	}
	binding, snapBytes, err := config.RuntimeSnapshot(repWorkload, cfgSrcBytes, filepath.Join(fpDir, "configs"))
	if err != nil {
		t.Fatalf("RuntimeSnapshot: %v", err)
	}
	snapPath := filepath.Join(fpDir, filepath.FromSlash(asString(asMap(binding["config"])["path"])))
	if err := os.WriteFile(snapPath, snapBytes, 0o600); err != nil {
		t.Fatalf("write runtime snapshot: %v", err)
	}
	snapAny, err := canonicaljson.ParseStrict(snapBytes)
	if err != nil {
		t.Fatalf("parse runtime snapshot: %v", err)
	}
	snapCfg := asMap(snapAny)
	outCfg := asMap(snapCfg["output"])
	repExp := map[string]any{
		"schema_version":      int64(evidence.SchemaVersion),
		"experiment_id":       "exp-repeat-01",
		"name":                "Repeat fixture",
		"definition_versions": config.DefaultDefinitionVersions(),
		"execution":           config.FixedSerialExecution(),
		"comparison":          map[string]any{"mode": "side-by-side", "factor": nil},
		"budget": map[string]any{
			"max_requests":               int64(100),
			"max_wall_seconds":           int64(3600),
			"min_disk_bytes":             outCfg["min_disk_bytes"],
			"min_available_memory_bytes": outCfg["min_available_memory_bytes"],
		},
		"workloads": []any{repWorkload},
	}
	repPlan, err := config.CompilePlan(repExp)
	if err != nil {
		t.Fatalf("CompilePlan(repeat): %v", err)
	}
	repPlan["runtime_bindings"] = []any{binding}
	repPlanSHA, err := config.PlanHash(repPlan)
	if err != nil {
		t.Fatalf("PlanHash(repeat): %v", err)
	}
	repPlan["plan_sha256"] = repPlanSHA
	writeCanonicalFile(t, filepath.Join(fpDir, "plan.json"), repPlan)
	writeCanonicalFile(t, filepath.Join(repBatch, "batch.json"), map[string]any{
		"schema_version":     int64(evidence.SchemaVersion),
		"plan_sha256":        repPlanSHA,
		"diagnostic":         false,
		"tool_source_sha256": extToolSHA,
	})

	repRunsDir := filepath.Join(repBatch, "runs")
	if err := os.MkdirAll(repRunsDir, 0o755); err != nil {
		t.Fatalf("mkdir runs: %v", err)
	}
	var prevRepID any
	policy := asMap(bundle["answer_policy"])
	for rIdx, trial := range asMapSlice(repPlan["trials"]) {
		repRunID := fmt.Sprintf("rep-run-%02d", rIdx+1)
		tid := asString(trial["trial_id"])
		runMeta := map[string]any{
			"kind": "run", "execution_mode": "experiment", "origin": "measured",
			"schema_version": int64(evidence.SchemaVersion), "run_id": repRunID,
			"experiment_id": "exp-repeat-01", "trial_id": tid, "plan_sha256": repPlanSHA,
			"parent_run_id": nil, "relation": "initial", "tool_version": "0.1.0-test",
			"tool_source_sha256":  extToolSHA,
			"definition_versions": repExp["definition_versions"],
			"resumed_case_ids":    []any{}, "diagnostic": false,
		}
		selection := map[string]any{
			"schema_version": int64(evidence.SchemaVersion), "run_id": repRunID, "trial_id": tid,
			"case_ids": caseIDs, "scorer_sha256": scoring.ScorerHash(scoring.ScorerVersion),
			"parent_events_sha256": nil,
		}
		j, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
			OutputRoot: repRunsDir, RunID: repRunID, ClockID: extClockID,
			RunMeta: runMeta, Plan: repPlan, Selection: selection, Config: snapCfg, Bundle: bundle,
			ConfigSourceBytes: cfgSrcBytes, ConfigSourceMediaType: "application/toml",
		})
		if err != nil {
			t.Fatalf("OpenTrialJournal(%s): %v", repRunID, err)
		}
		_ = j.Observe("service_binding", "prepare", "", map[string]any{"effective_endpoint": snapCfg["endpoint"], "previous_run_id": prevRepID})
		_ = j.Observe("environment", "start", "", extEnvSnap())
		_ = j.Observe("environment", "end", "", extEnvSnap())
		_ = j.Observe("service_properties", "post_idle", "", map[string]any{"build_info": evidence.PrismBuild, "total_slots": int64(1)})
		_ = j.Observe("identity", "post_probe", "", map[string]any{"verification": "verified", "runtime_library_hashes": map[string]any{"lib": strings.Repeat("a", 64)}})
		_ = j.Observe("collector", "prepare", "", map[string]any{
			"schema_version": int64(evidence.SchemaVersion), "collector": "linux-resource.v2",
			"sensors": map[string]any{"sources": []any{}}, "interval_ms": asMap(snapCfg["telemetry"])["interval_ms"],
		})
		tCur := cur + int64(rIdx+1)*500_000_000
		for ci, rc := range cases {
			cm := asMap(rc)
			cid := asString(cm["case_id"])
			reqID := fmt.Sprintf("rep-run-%02d:formal:%d", rIdx+1, ci+1)
			ans := asString(cm["reference_answer"])
			body := map[string]any{
				"model":      asMap(snapCfg["model"])["display_name"],
				"messages":   []any{map[string]any{"role": "user", "content": cm["prompt"]}},
				"stream":     true,
				"generation": snapCfg["generation"],
			}
			_ = j.PrepareRequest(map[string]any{"request_id": reqID, "phase": "formal", "ordinal": ci + 1, "body": body})
			sNS := tCur
			eNS := sNS + int64(50+rIdx*12+ci*5)*1_000_000
			_ = j.AppendEvent(map[string]any{"event_type": "request_started", "phase": "formal", "request_id": reqID, "monotonic_ns": sNS - 1, "data": map[string]any{"case_id": cid, "plan_index": int64(ci), "attempt": int64(1), "body": body}})
			_ = j.AppendEvent(map[string]any{"event_type": "content", "phase": "formal", "request_id": reqID, "monotonic_ns": sNS + 2_000_000, "data": map[string]any{"text": ans}})
			_ = j.AppendEvent(map[string]any{"event_type": "usage", "phase": "formal", "request_id": reqID, "monotonic_ns": eNS - 200_000, "data": map[string]any{"completion_tokens": int64(20), "prompt_tokens": int64(30), "source": "endpoint.usage", "scope": "completion_tokens"}})
			_ = j.AppendEvent(map[string]any{"event_type": "finish", "phase": "formal", "request_id": reqID, "monotonic_ns": eNS - 100_000, "data": map[string]any{"raw_finish_reason": "stop"}})
			_ = j.AppendEvent(map[string]any{"event_type": "protocol_end", "phase": "formal", "request_id": reqID, "monotonic_ns": eNS, "data": map[string]any{}})
			_ = j.AppendEvent(map[string]any{"event_type": "request_finished", "phase": "formal", "request_id": reqID, "monotonic_ns": eNS, "data": map[string]any{
				"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": false,
				"error_category": nil, "protocol_complete": true,
				"t_send_ns": sNS, "t_first_content_ns": sNS + 2_000_000, "t_first_answer_ns": sNS + 2_000_000,
				"t_terminal_ns": eNS, "content": ans, "reasoning": "",
				"completion_tokens": int64(20), "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			}})
			caseRaw, _ := canonicaljson.MarshalCompact(cm)
			scRes, err := scoring.ScoreCaseBytes(caseRaw, ans, policy, scoring.ScorerVersion, "stop")
			if err != nil {
				t.Fatalf("ScoreCaseBytes(%s): %v", cid, err)
			}
			_ = j.AppendEvent(map[string]any{"event_type": "score", "phase": "scoring", "request_id": reqID, "monotonic_ns": eNS + 100_000, "data": scRes})
			tCur = eNS + 5_000_000
		}
		_ = j.AppendEvent(map[string]any{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": tCur, "data": map[string]any{"reason": "plan_finished"}})
		if _, err := j.Seal(evidence.TrialSealOptions{}); err != nil {
			t.Fatalf("Seal(%s): %v", repRunID, err)
		}
		_ = j.Close()
		prevRepID = repRunID
	}

	unsealedRepBatch = filepath.Join(base, "repeat_batch_unsealed")
	copyDirTree(t, repBatch, unsealedRepBatch)
	if err := os.Remove(filepath.Join(unsealedRepBatch, "runs", "rep-run-02", "manifest.json")); err != nil {
		t.Fatalf("remove unsealed repeat manifest: %v", err)
	}
	return repBatch, unsealedRepBatch
}
