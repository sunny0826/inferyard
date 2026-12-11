package reporting

import (
	"fmt"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

type overheadTrialOpts struct {
	t0            int64
	durNS         int64
	collectorID   string
	withSamples   bool
	withObserver  bool
	withBoundary  bool
	withPeriodic  bool
	richCollector bool
	firstOff      int64
	predMS        float64
	blockStepNS   int64
	answerSuffix  string
}

func buildOverheadTrial(
	t *testing.T,
	parent, runID string,
	cfg, bundle, plan map[string]any,
	rawTOML []byte,
	opts overheadTrialOpts,
) (string, int64) {
	t.Helper()
	if opts.firstOff == 0 {
		opts.firstOff = 2_000_000
	}
	if opts.predMS == 0 {
		opts.predMS = 40.0
	}
	if opts.blockStepNS == 0 {
		opts.blockStepNS = 1_000_000
	}
	exp := asMap(plan["experiment"])
	tid := asString(asMapSlice(plan["trials"])[0]["trial_id"])
	cases := bundle["cases"].([]any)
	caseIDs := make([]any, len(cases))
	for i, rc := range cases {
		caseIDs[i] = asMap(rc)["case_id"]
	}
	runMeta := map[string]any{
		"kind": "run", "execution_mode": "single", "origin": "measured",
		"schema_version": int64(evidence.SchemaVersion), "run_id": runID,
		"experiment_id": exp["experiment_id"], "trial_id": tid, "plan_sha256": plan["plan_sha256"],
		"parent_run_id": nil, "relation": "initial", "tool_version": "0.1.0-test",
		"tool_source_sha256":  extToolSHA,
		"definition_versions": exp["definition_versions"],
		"resumed_case_ids":    []any{}, "diagnostic": false,
	}
	selection := map[string]any{
		"schema_version": int64(evidence.SchemaVersion), "run_id": runID, "trial_id": tid,
		"case_ids": caseIDs, "scorer_sha256": scoring.ScorerHash(scoring.ScorerVersion),
		"parent_events_sha256": nil,
	}
	j, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
		OutputRoot: parent, RunID: runID, ClockID: extClockID,
		RunMeta: runMeta, Plan: plan, Selection: selection, Config: cfg, Bundle: bundle,
		ConfigSourceBytes: rawTOML, ConfigSourceMediaType: "application/toml",
	})
	if err != nil {
		t.Fatalf("OpenTrialJournal(%s): %v", runID, err)
	}
	defer func() { _ = j.Close() }()

	ep := asMap(cfg["endpoint"])
	intervalMS, _ := strictInt(asMap(cfg["telemetry"])["interval_ms"])
	_ = j.Observe("environment", "start", "", extEnvSnap())
	_ = j.Observe("environment", "end", "", extEnvSnap())
	_ = j.Observe("service_properties", "post_idle", "", map[string]any{"build_info": evidence.PrismBuild, "total_slots": int64(1)})
	_ = j.Observe("identity", "post_probe", "", map[string]any{"verification": "verified", "runtime_library_hashes": map[string]any{"lib": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}})
	collPayload := map[string]any{
		"schema_version": int64(evidence.SchemaVersion), "collector": opts.collectorID,
		"sensors": map[string]any{"sources": []any{}}, "interval_ms": intervalMS,
	}
	if opts.richCollector && opts.collectorID == "linux-resource.v2" {
		collPayload["boot_id"] = extBootID
		collPayload["clock_ticks_per_second"] = int64(100)
		collPayload["page_size_bytes"] = int64(4096)
		collPayload["cpu_scope"] = "bound_pid_all_threads_excludes_child_processes"
		collPayload["swap_scope"] = "host_including_swap_and_zram_not_model_attribution"
	}
	_ = j.Observe("collector", "prepare", "", collPayload)
	if opts.withObserver {
		obsC, err := ObserverContract(intervalMS, "")
		if err != nil {
			t.Fatalf("ObserverContract: %v", err)
		}
		_ = j.Observe("observer", "prepare", "", obsC)
	}
	if opts.withBoundary {
		bndC, err := BoundaryContract("")
		if err != nil {
			t.Fatalf("BoundaryContract: %v", err)
		}
		_ = j.Observe("boundary_observer", "prepare", "", bndC)
	}

	cur := opts.t0
	var hostBusy, hostIdle, svcTicks int64 = 100, 10000, 10
	if opts.withPeriodic {
		_ = j.AppendExternalCPU(overheadCPURow(ep, cur-10_000_000, cur-9_000_000, "formal", nil, hostBusy, hostIdle, svcTicks))
		_ = j.AppendEnvironment(map[string]any{"monotonic_ns": cur - 8_000_000, "phase": "formal", "snapshot": extEnvSnap()})
		_ = j.AppendSchedule(map[string]any{"scheduled_ns": cur - 10_000_000, "actual_ns": cur - 9_900_000, "late_ns": int64(100_000), "collector_work_ns": int64(50_000)})
	}

	policy := asMap(bundle["answer_policy"])
	baseEmitted := false
	for idx, rc := range cases {
		cm := asMap(rc)
		cid := asString(cm["case_id"])
		reqID := fmt.Sprintf("%s:formal:%d", runID, idx+1)
		ans := asString(cm["reference_answer"]) + opts.answerSuffix
		body := map[string]any{
			"model":      asMap(cfg["model"])["display_name"],
			"messages":   []any{map[string]any{"role": "user", "content": cm["prompt"]}},
			"stream":     true,
			"generation": cfg["generation"],
		}
		_ = j.PrepareRequest(map[string]any{"request_id": reqID, "phase": "formal", "ordinal": idx + 1, "body": body})
		if opts.withBoundary {
			bStart, bEnd := cur, cur+100_000
			_ = j.AppendRequestEnvironment(map[string]any{
				"phase": "formal", "request_id": reqID, "boundary": "before_send",
				"read_started_ns": bStart, "read_finished_ns": bEnd,
				"environment": extEnvSnap(),
				"cpu":         overheadCPURow(ep, bStart+10_000, bEnd-10_000, "formal", reqID, hostBusy, hostIdle, svcTicks),
			})
			cur = bEnd + 100_000
		}
		start, end := cur, cur+opts.durNS
		if opts.withPeriodic {
			hostBusy += 10
			hostIdle += 990
			svcTicks += 5
			_ = j.AppendExternalCPU(overheadCPURow(ep, start-50_000, start-10_000, "formal", reqID, hostBusy, hostIdle, svcTicks))
			_ = j.AppendEnvironment(map[string]any{"monotonic_ns": start + opts.durNS/2, "phase": "formal", "snapshot": extEnvSnap()})
		}
		_ = j.AppendEvent(map[string]any{"event_type": "request_started", "phase": "formal", "request_id": reqID, "monotonic_ns": start - 1, "data": map[string]any{"case_id": cid, "plan_index": int64(idx), "attempt": int64(1), "body": body}})
		_ = j.AppendEvent(map[string]any{"event_type": "arrival_capture", "phase": "formal", "request_id": reqID, "monotonic_ns": start, "data": map[string]any{"streaming": true, "source": "decoded_delta"}})
		_ = j.AppendEvent(map[string]any{"event_type": "http_response", "phase": "formal", "request_id": reqID, "monotonic_ns": start + 100_000, "data": map[string]any{"status_code": int64(200)}})
		for bi := int64(1); bi <= 21; bi++ {
			bts := start + opts.firstOff + (bi-1)*opts.blockStepNS
			_ = j.AppendEvent(map[string]any{"event_type": "block_arrived", "phase": "formal", "request_id": reqID, "monotonic_ns": bts, "data": map[string]any{"index": bi, "channel": "content"}})
			if bi == 1 {
				_ = j.AppendEvent(map[string]any{"event_type": "content", "phase": "formal", "request_id": reqID, "monotonic_ns": bts, "data": map[string]any{"text": ans}})
			}
		}
		_ = j.AppendEvent(map[string]any{"event_type": "usage", "phase": "formal", "request_id": reqID, "monotonic_ns": end - 200_000, "data": map[string]any{"completion_tokens": int64(20), "prompt_tokens": int64(30), "source": "endpoint.usage", "scope": "completion_tokens"}})
		_ = j.AppendEvent(map[string]any{"event_type": "finish", "phase": "formal", "request_id": reqID, "monotonic_ns": end - 150_000, "data": map[string]any{"raw_finish_reason": "stop"}})
		timings := timing.CaptureTimings(map[string]any{"cache_n": int64(0), "prompt_n": int64(30), "predicted_n": int64(20), "prompt_ms": 15.0, "predicted_ms": opts.predMS}, true)
		_ = j.AppendEvent(map[string]any{"event_type": "engine_timings", "phase": "formal", "request_id": reqID, "monotonic_ns": end - 100_000, "data": timings})
		_ = j.AppendEvent(map[string]any{"event_type": "protocol_end", "phase": "formal", "request_id": reqID, "monotonic_ns": end, "data": map[string]any{}})
		_ = j.AppendEvent(map[string]any{"event_type": "request_finished", "phase": "formal", "request_id": reqID, "monotonic_ns": end, "data": map[string]any{
			"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": false,
			"error_category": nil, "protocol_complete": true,
			"t_send_ns": start, "t_first_content_ns": start + opts.firstOff, "t_first_answer_ns": start + opts.firstOff,
			"t_terminal_ns": end, "content": ans, "reasoning": "",
			"completion_tokens": int64(20), "token_source": "endpoint.usage", "token_scope": "completion_tokens",
		}})
		caseRaw, _ := canonicaljson.MarshalCompact(cm)
		scRes, err := scoring.ScoreCaseBytes(caseRaw, ans, policy, scoring.ScorerVersion, "stop")
		if err != nil {
			t.Fatalf("ScoreCaseBytes(%s): %v", cid, err)
		}
		_ = j.AppendEvent(map[string]any{"event_type": "score", "phase": "scoring", "request_id": reqID, "monotonic_ns": end + 100_000, "data": scRes})
		_ = j.AppendEvent(map[string]any{"event_type": "idle_observed", "phase": "formal", "request_id": reqID, "monotonic_ns": end + 200_000, "data": map[string]any{"state": "idle", "source": "/slots:is_processing"}})
		if opts.withSamples {
			emitOverheadMemorySamples(j, ep, reqID, start, opts.richCollector, &baseEmitted)
		}
		hostBusy += 10
		hostIdle += 990
		svcTicks += 5
		if opts.withPeriodic {
			_ = j.AppendExternalCPU(overheadCPURow(ep, end+10_000, end+50_000, "formal", reqID, hostBusy, hostIdle, svcTicks))
		}
		if opts.withBoundary {
			aStart, aEnd := end+100_000, end+200_000
			_ = j.AppendRequestEnvironment(map[string]any{
				"phase": "formal", "request_id": reqID, "boundary": "after_terminal",
				"read_started_ns": aStart, "read_finished_ns": aEnd,
				"environment": extEnvSnap(),
				"cpu":         overheadCPURow(ep, aStart+10_000, aEnd-10_000, "formal", reqID, hostBusy, hostIdle, svcTicks),
			})
			cur = aEnd + 10_000_000
		} else {
			cur = end + 10_000_000
		}
	}
	_ = j.AppendEvent(map[string]any{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": cur, "data": map[string]any{"reason": "plan_finished"}})
	if _, err := j.Seal(evidence.TrialSealOptions{}); err != nil {
		t.Fatalf("Seal(%s): %v", runID, err)
	}
	return j.Dir(), cur + 10_000_000
}

func emitOverheadMemorySamples(j *evidence.TrialJournal, ep map[string]any, reqID string, start int64, rich bool, baseEmitted *bool) {
	rssVal := int64(512) << 20
	if !rich {
		_ = j.AppendMemory(map[string]any{
			"phase": "formal", "request_id": reqID, "metric_name": "service_rss",
			"value": rssVal, "unit": "bytes", "source": "parity_fixture",
			"read_started_ns": start + 500_000, "read_finished_ns": start + 600_000,
			"server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"], "missing_reason": nil,
		})
		return
	}
	if !*baseEmitted {
		*baseEmitted = true
		for _, off := range []int64{50_000_000, 20_000_000} {
			_ = j.AppendMemory(map[string]any{
				"phase": "baseline", "request_id": nil, "metric_name": "service_rss",
				"value": rssVal, "unit": "bytes", "source": "/proc/<pid>/status:VmRSS",
				"read_started_ns": start - off, "read_finished_ns": start - off + 100_000,
				"server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"], "missing_reason": nil,
			})
		}
	}
	for _, off := range []int64{1_000_000, 45_000_000} {
		_ = j.AppendMemory(map[string]any{
			"phase": "formal", "request_id": reqID, "metric_name": "service_rss",
			"value": rssVal, "unit": "bytes", "source": "/proc/<pid>/status:VmRSS",
			"read_started_ns": start + off, "read_finished_ns": start + off + 100_000,
			"server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"], "missing_reason": nil,
		})
	}
}
