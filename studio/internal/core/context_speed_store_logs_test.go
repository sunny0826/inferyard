package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

func writeSyntheticSpeedObservations(t *testing.T, runDir, runID, trialID, clockID string, cfg jsonObj) {
	t.Helper()
	ep, model, eng, gen := cfg["endpoint"], cfg["model"].(jsonObj), cfg["engine"].(jsonObj), cfg["generation"].(jsonObj)
	env := mustParseObj(t, `{"platform":"Linux","architecture":"x86_64","kernel":"6.8.0","cpu_model":"synth","logical_cpus":8,"memory_total_bytes":17179869184,"gpu":{"backend":"not_used","reason":"cpu_only_scope"}}`)
	params := jsonObj{}
	for _, k := range []string{"seed", "temperature", "top_k", "top_p", "min_p", "presence_penalty", "repeat_penalty", "max_tokens"} {
		params[k] = jsonObj{"verification": "verified", "requested": gen[k], "effective": gen[k]}
	}
	tokBudget := mustParseObj(t, `{"definition":"token-budgets.v2","entries":[{"phase":"formal","case_id":"context-speed-64k","budget":{"verification":"verified","source":"apply-template+tokenize:add_special,parse_special","input_tokens":100,"output_budget":256}}]}`)
	tokBudget["entries"].([]any)[0].(jsonObj)["budget"].(jsonObj)["template_prompt_sha256"] = synthHex("3")
	obs := []struct {
		kind, stage string
		payload     jsonObj
	}{
		{"service_binding", "prepare", jsonObj{"schema_version": int64(3), "source": "frozen_configuration", "previous_endpoint": ep, "effective_endpoint": ep}},
		{"environment", "start", env}, {"environment", "end", env},
		{"service_properties", "post_idle", jsonObj{"build_info": evidence.PrismBuild, "total_slots": int64(1), "default_generation_settings": jsonObj{"n_ctx": int64(65536)}, "model_path": model["local_path"], "chat_template": synthSpeedTemplate}},
		{"identity", "post_probe", jsonObj{"verification": "verified", "environment": env, "files": []any{
			jsonObj{"path": model["template_path"], "sha256": model["template_sha256"]},
			jsonObj{"path": eng["binary_path"], "sha256": eng["binary_sha256"]},
		}}},
		{"effective_parameters", "stream", jsonObj{"parameters": params}},
		{"token_budgets", "prepare", tokBudget},
	}
	rows := make([]jsonObj, len(obs))
	for i, o := range obs {
		rows[i] = jsonObj{
			"schema_version": int64(3), "evidence_layout_version": int64(2), "run_id": runID, "trial_id": trialID,
			"seq": int64(i + 1), "kind": o.kind, "stage": o.stage, "key": nil, "clock_id": clockID,
			"monotonic_ns": int64(1000 + i), "utc": synthSpeedUTC, "payload": o.payload, "payload_sha256": mustDigest(t, o.payload),
		}
	}
	writeJSONLFile(t, filepath.Join(runDir, "observations.jsonl"), rows)
}

func synthSpeedEvents(t *testing.T, runID, expID, trialID, clockID, reqID string, evBody, timings, scoreRes jsonObj) []jsonObj {
	t.Helper()
	t0, t1 := int64(1_000_000_000), int64(2_000_000_000)
	fin := mustParseObj(t, `{"execution_state":"completed","raw_finish_reason":"length","budget_exhausted":true,"error_category":null,"protocol_complete":true,"t_send_ns":1000000000,"t_first_content_ns":1000000002,"t_first_answer_ns":1000000002,"t_terminal_ns":2000000000,"content":"ok","reasoning":"","completion_tokens":256,"token_source":"endpoint.usage","token_scope":"completion_tokens"}`)
	raw := []struct {
		et, ph string
		req    any
		ns     int64
		data   jsonObj
	}{
		{"request_started", "formal", reqID, t0 - 1, jsonObj{"case_id": synthSpeedCaseID, "plan_index": int64(0), "attempt": int64(1), "body": evBody}},
		{"arrival_capture", "formal", reqID, t0, mustParseObj(t, `{"streaming":true,"source":"decoded_delta"}`)},
		{"http_response", "formal", reqID, t0 + 1, jsonObj{"status_code": int64(200)}},
		{"block_arrived", "formal", reqID, t0 + 2, jsonObj{"index": int64(1), "channel": "content"}},
		{"content", "formal", reqID, t0 + 2, jsonObj{"text": "ok"}},
		{"usage", "formal", reqID, t1 - 3, mustParseObj(t, `{"completion_tokens":256,"prompt_tokens":100,"source":"endpoint.usage","scope":"completion_tokens"}`)},
		{"finish", "formal", reqID, t1 - 2, jsonObj{"raw_finish_reason": "length"}},
		{"engine_timings", "formal", reqID, t1 - 1, timings},
		{"protocol_end", "formal", reqID, t1, jsonObj{}},
		{"request_finished", "formal", reqID, t1, fin},
		{"score", "scoring", reqID, t1 + 1, scoreRes},
		{"idle_observed", "formal", reqID, t1 + 2, jsonObj{"state": "idle", "source": "/slots:is_processing"}},
		{"run_stopped", "finalizing", nil, t1 + 1_000_000_000, jsonObj{"reason": "plan_finished"}},
	}
	out := make([]jsonObj, len(raw))
	for i, sp := range raw {
		out[i] = jsonObj{
			"schema_version": int64(3), "run_id": runID, "experiment_id": expID, "trial_id": trialID,
			"seq": int64(i + 1), "phase": sp.ph, "request_id": sp.req, "monotonic_ns": sp.ns,
			"clock_id": clockID, "utc": synthSpeedUTC, "event_type": sp.et, "data": sp.data,
		}
	}
	return out
}

func writeSyntheticSpeedLogs(t *testing.T, runDir, runID, expID, trialID string, cfg, bundle jsonObj, pms, dms float64) {
	t.Helper()
	clockID, reqID := "clock-synth-"+runID, runID+":formal:1"
	writeSyntheticSpeedObservations(t, runDir, runID, trialID, clockID, cfg)
	var caseDoc jsonObj
	for _, raw := range bundle["cases"].([]any) {
		if c := raw.(jsonObj); c["case_id"] == synthSpeedCaseID {
			caseDoc = c
			break
		}
	}
	wb, err := evidence.RequestBodyForAdapter(cfg, caseDoc["prompt"].(string), true)
	must(t, err)
	wb["ignore_eos"] = true
	msgSHA, err := evidence.MessagesSHA256(wb["messages"])
	must(t, err)
	writeJSONLFile(t, filepath.Join(runDir, "request-bodies.jsonl"), []jsonObj{{
		"schema_version": int64(3), "evidence_layout_version": int64(2), "run_id": runID, "trial_id": trialID,
		"request_id": reqID, "phase": "formal", "ordinal": int64(1), "body": wb, "body_sha256": mustDigest(t, wb),
	}})
	scoreRes, err := scoring.ScoreCaseBytes(mustMarshal(t, caseDoc), "ok", bundle["answer_policy"].(jsonObj), scoring.ScorerVersion, "length")
	must(t, err)
	timings := timing.CaptureTimings(jsonObj{"cache_n": int64(0), "prompt_n": int64(100), "predicted_n": int64(256), "prompt_ms": pms, "predicted_ms": dms}, true)
	evBody := jsonObj{"model": cfg["model"].(jsonObj)["display_name"], "messages_sha256": msgSHA, "stream": true, "generation": cfg["generation"]}
	writeJSONLFile(t, filepath.Join(runDir, "events.jsonl"), synthSpeedEvents(t, runID, expID, trialID, clockID, reqID, evBody, timings, scoreRes))
	sample := mustParseObj(t, `{"schema_version":3,"seq":1,"phase":"formal","metric_name":"system_mem_available","value":8589934592,"unit":"bytes","source":"fixture","read_started_ns":1000000010,"read_finished_ns":1000000011,"server_pid":null,"process_start_ticks":null,"missing_reason":null}`)
	sample["run_id"], sample["experiment_id"], sample["trial_id"], sample["clock_id"], sample["utc"], sample["request_id"] = runID, expID, trialID, clockID, synthSpeedUTC, reqID
	writeJSONLFile(t, filepath.Join(runDir, "memory.jsonl"), []jsonObj{sample})
	mustWriteFile(t, filepath.Join(runDir, "environment.jsonl"), nil, 0o600)
	mustWriteFile(t, filepath.Join(runDir, "schedule.jsonl"), nil, 0o600)
}

func sealSyntheticRunDir(t *testing.T, runDir, runID, expID, trialID string) {
	t.Helper()
	entries, err := os.ReadDir(runDir)
	must(t, err)
	files := jsonObj{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == "manifest.json" || strings.HasPrefix(name, ".") {
			continue
		}
		sha, size, hErr := evidence.SHA256File(filepath.Join(runDir, name))
		must(t, hErr)
		files[name] = jsonObj{"sha256": sha, "bytes": size, "derived": false}
	}
	writeCanonicalFixtureJSON(t, filepath.Join(runDir, "manifest.json"), jsonObj{
		"schema_version": int64(3), "evidence_layout_version": int64(2), "run_id": runID, "sealed": true,
		"experiment_id": expID, "trial_id": trialID, "kind": "run", "execution_mode": "experiment", "origin": "measured", "files": files,
	})
}

func writeJSONLFile(t *testing.T, path string, rows []jsonObj) {
	t.Helper()
	var buf []byte
	for _, row := range rows {
		buf = append(buf, mustMarshal(t, row)...)
	}
	mustWriteFile(t, path, buf, 0o600)
}

func findDiscoveredSpeedTaskID(t *testing.T, s *Service, batchDir string) string {
	t.Helper()
	rows, apiErr := s.ContextSpeedHistory()
	mustAPI(t, apiErr)
	for _, r := range rows {
		if r.ContextSpeed != nil && r.ContextSpeed.Batch != nil && r.ContextSpeed.Batch.Path == batchDir {
			return r.TaskId
		}
	}
	t.Fatalf("batch %s not found in ContextSpeedHistory (%d rows)", batchDir, len(rows))
	return ""
}
