package reporting

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/adapters"
	"inferyard/internal/analysis"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/scoring"
)

func emitEngineV2Trials(
	t *testing.T, tmp string, plan map[string]any, planDir, runsDir string,
	firstCase map[string]any, cid, modelDir string, tmplID config.FileIdentity,
	sideMeta map[string]engineV2SideMeta, eligible bool,
) {
	t.Helper()
	frozen, err := config.ReadFrozenPlan(filepath.Join(planDir, "plan.json"))
	if err != nil {
		t.Fatalf("ReadFrozenPlan: %v", err)
	}
	if _, err := os.Stat(modelDir); err != nil {
		t.Fatal(err)
	}
	var devID, inoID int64
	if dev, ino, ok := platforms.FileDeviceInode(modelDir); ok {
		devID, inoID = int64(dev), int64(ino)
	}

	allTrials := asMapSlice(plan["trials"])
	trialsToWrite := allTrials
	if !eligible && len(allTrials) > 4 {
		trialsToWrite = allTrials[:4]
	}
	var prevRunID any
	expMap := asMap(plan["experiment"])
	for idx, trial := range trialsToWrite {
		wid := asString(trial["workload_id"])
		tid := asString(trial["trial_id"])
		rid := fmt.Sprintf("run-%02d", idx+1)
		lc := frozen.Workloads[wid]
		cfg := cloneAnyTest(lc.Config).(map[string]any)
		bnd := cloneAnyTest(lc.Bundle).(map[string]any)
		eng := asMap(cfg["engine"])
		family := asString(eng["family"])
		served := asString(eng["served_model"])
		meta := sideMeta[family]
		pid, ticks := int64(5000+idx), int64(9000+idx)

		rawArgvParts := []string{meta.exePath}
		if sArgs, ok := toStringSlice(eng["startup_args"]); ok {
			rawArgvParts = append(rawArgvParts, sArgs...)
		}
		argvHash := sha256.Sum256([]byte(strings.Join(rawArgvParts, "\x00") + "\x00"))
		cwdHash := sha256.Sum256([]byte(tmp))
		epMap := asMap(cfg["endpoint"])
		svc := map[string]any{
			"pid": pid, "start_ticks": ticks, "origin": epMap["url"], "address": "127.0.0.1", "port": int64(8080),
			"executable_sha256": meta.exeID.SHA256, "argv_sha256": hex.EncodeToString(argvHash[:]),
			"cwd_sha256": hex.EncodeToString(cwdHash[:]),
			"listener_inode": nil, "listener_identity": fmt.Sprintf("127.0.0.1:8080:%d", pid),
			"listener_source": "lsof:TCP:LISTEN:pid", "workers": []any{},
			"model_binding": map[string]any{
				"engine": family, "path": modelDir, "device": devID, "inode": inoID,
				"source": "verified_startup_directory_identity",
			},
		}
		binding := map[string]any{
			"schema_version": evidence.SchemaVersion, "definition": "local-engine-binding.v1",
			"installation_sha256": meta.rtID.SHA256, "service": svc,
		}
		bp := filepath.Join(tmp, fmt.Sprintf("binding-%d.json", idx))
		writeCanonicalFile(t, bp, binding)
		bpID, err := config.HashFile(context.Background(), bp, "")
		if err != nil {
			t.Fatal(err)
		}
		epMap["server_pid"] = pid
		epMap["process_start_ticks"] = ticks
		epMap["binding_path"] = bp
		epMap["binding_sha256"] = bpID.SHA256

		cfgBytes, _ := canonicaljson.MarshalCompact(cfg)
		runMeta := map[string]any{
			"kind": "run", "execution_mode": "experiment", "origin": "measured",
			"schema_version": evidence.SchemaVersion, "run_id": rid,
			"experiment_id": expMap["experiment_id"], "trial_id": tid, "plan_sha256": plan["plan_sha256"],
			"parent_run_id": nil, "relation": "initial", "tool_version": "0.1.0",
			"tool_source_sha256":  strings.Repeat("c", 64),
			"definition_versions": expMap["definition_versions"],
			"resumed_case_ids":    []any{}, "diagnostic": false,
		}
		selection := map[string]any{
			"schema_version": evidence.SchemaVersion, "run_id": rid, "trial_id": tid,
			"case_ids": []any{cid}, "scorer_sha256": scoring.ScorerHash(scoring.ScorerVersion),
			"parent_events_sha256": nil,
		}
		j, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
			OutputRoot: runsDir, RunID: rid, RunMeta: runMeta, Plan: plan,
			Selection: selection, Config: cfg, Bundle: bnd,
			ConfigSourceBytes: cfgBytes, ConfigSourceMediaType: "application/json",
		})
		if err != nil {
			t.Fatalf("OpenTrialJournal(%s): %v", rid, err)
		}
		emitEngineV2SingleRun(t, j, cfg, bnd, firstCase, cid, rid, idx, family, served, pid, modelDir, meta, tmplID, bpID, binding, svc, prevRunID, eligible)
		_ = j.Close()
		prevRunID = rid
	}
}

func emitEngineV2SingleRun(
	t *testing.T, j *evidence.TrialJournal,
	cfg, bnd, firstCase map[string]any, cid, rid string, idx int,
	family, served string, pid int64, modelDir string,
	meta engineV2SideMeta, tmplID, bpID config.FileIdentity,
	binding, svc map[string]any, prevRunID any, eligible bool,
) {
	t.Helper()
	prevVal := prevRunID
	if !eligible && idx == 2 {
		prevVal = "wrong-prev"
	}
	_ = j.Observe("service_binding", "prepare", "", map[string]any{
		"effective_endpoint": cfg["endpoint"], "previous_run_id": prevVal,
	})
	var verDoc, eps, parsedSvc map[string]any
	modelsJSON, _ := json.Marshal(map[string]any{"data": []any{map[string]any{"id": served}}})
	if family == "mlx-lm" {
		verDoc = map[string]any{"version": "0.22.0", "local_engine_protocol": "mlx-lm-formal.v1", "synthetic": false, "max_model_len": asMap(cfg["conditions"])["context_size"]}
		vb, _ := json.Marshal(verDoc)
		eps = map[string]any{
			"/v1/models": map[string]any{"available": true, "status_code": 200, "missing_reason": nil, "body": string(modelsJSON)},
			"/version":   map[string]any{"available": true, "status_code": 200, "missing_reason": nil, "body": string(vb)},
		}
		var err error
		parsedSvc, err = adapters.ValidateLocalService(family, verDoc, cfg, nil, nil)
		if err != nil {
			t.Fatalf("ValidateLocalService(mlx-lm): %v", err)
		}
	} else {
		verDoc = map[string]any{"status": "ok", "version": "0.2.15", "active_requests": int64(0), "waiting_requests": int64(0), "models_loading": int64(0)}
		hDoc := map[string]any{"status": "healthy", "pid": pid}
		vb, _ := json.Marshal(verDoc)
		hb, _ := json.Marshal(hDoc)
		msJSON, _ := json.Marshal(map[string]any{"models": []any{map[string]any{"id": served, "model_path": modelDir}}})
		eps = map[string]any{
			"/v1/models":        map[string]any{"available": true, "status_code": 200, "missing_reason": nil, "body": string(modelsJSON)},
			"/health":           map[string]any{"available": true, "status_code": 200, "missing_reason": nil, "body": string(hb)},
			"/api/status":       map[string]any{"available": true, "status_code": 200, "missing_reason": nil, "body": string(vb)},
			"/v1/models/status": map[string]any{"available": true, "status_code": 200, "missing_reason": nil, "body": string(msJSON)},
		}
		var err error
		parsedSvc, err = adapters.ValidateLocalService(family, verDoc, cfg, hDoc, &pid)
		if err != nil {
			t.Fatalf("ValidateLocalService(omlx): %v", err)
		}
	}
	engineObs := map[string]any{
		"definition": "local-engine-observation.v1", "family": family, "mode": "native",
		"engine": "local_openai_v1", "generation": "/v1/chat/completions", "endpoints": eps,
		"request_id_scope": "client_only",
		"native_cancel":    map[string]any{"value": nil, "missing_reason": "native_cancel_unavailable"},
		"process_evidence": "local_binding",
	}
	_ = j.Observe("engine_capabilities", "pre_idle", "", engineObs)
	_ = j.Observe("service_properties", "pre_idle", "", map[string]any{"service": parsedSvc, "observation": engineObs})
	envSnap := map[string]any{
		"platform": "Darwin", "architecture": "arm64", "cpu_model": "M3", "kernel": "23.0",
		"ac_online": true, "profile": "normal", "logical_cpus": int64(8), "memory_total_bytes": int64(16_000_000_000),
		"macos_power_policy": map[string]any{"source": analysis.PowerPolicySource, "ac_online": true, "low_power_mode": int64(0), "power_mode": int64(0), "power_mode_supported": true},
		"swap_pages":         map[string]any{"pswpin": int64(0), "pswpout": int64(0)},
	}
	_ = j.Observe("environment", "start", "", envSnap)
	_ = j.Observe("environment", "end", "", envSnap)
	_ = j.Observe("identity", "finalizing", "", map[string]any{
		"verification": "verified",
		"local_engine": map[string]any{"runtime": meta.runtime, "binding": binding},
		"files": []any{
			map[string]any{"path": meta.exeID.Path, "sha256": meta.exeID.SHA256, "size": meta.exeID.Size},
			map[string]any{"path": meta.rtID.Path, "sha256": meta.rtID.SHA256, "size": meta.rtID.Size},
			map[string]any{"path": tmplID.Path, "sha256": tmplID.SHA256, "size": tmplID.Size},
			map[string]any{"path": bpID.Path, "sha256": bpID.SHA256, "size": bpID.Size},
		},
	})

	reqID := rid + ":formal:1"
	body, err := adapters.RequestBody(cfg, asString(firstCase["prompt"]), false)
	if err != nil {
		t.Fatal(err)
	}
	_ = j.PrepareRequest(map[string]any{"request_id": reqID, "phase": "formal", "ordinal": 1, "body": body})
	msgDigest, _ := canonicaljson.Digest(body["messages"], true)
	reqStartedBody := map[string]any{"model": body["model"], "stream": body["stream"], "generation": cfg["generation"], "messages_sha256": msgDigest}

	t0 := int64(1_000_000_000) + int64(idx)*1_000_000_000
	tFirst := t0 + 40_000_000
	tEnd := t0 + int64(50+(idx%2)*15)*1_000_000
	var qSignals map[string]any
	if family == "mlx-lm" {
		rawM := "engine_fit:num_requests_running 0\nengine_fit:num_requests_waiting 0\nengine_fit:poisoned 0\n"
		qObs, err := adapters.ValidateLocalQueue(family, served, &rawM, nil)
		if err != nil {
			t.Fatalf("ValidateLocalQueue(mlx-lm): %v", err)
		}
		qSignals = map[string]any{
			"/metrics": map[string]any{"available": true, "status_code": 200, "missing_reason": nil, "body": rawM},
			"queue_snapshot": map[string]any{
				"definition": "local-engine-queue.v1", "family": family, "served_model": served,
				"binding": svc, "source": "/metrics", "raw_metrics": rawM,
				"observation": qObs, "client_uncertain": false, "missing_reason": nil,
			},
		}
	} else {
		qObs, err := adapters.ValidateLocalQueue(family, served, nil, verDoc)
		if err != nil {
			t.Fatalf("ValidateLocalQueue(omlx): %v", err)
		}
		vb, _ := json.Marshal(verDoc)
		qSignals = map[string]any{
			"/api/status": map[string]any{"available": true, "status_code": 200, "missing_reason": nil, "body": string(vb)},
			"queue_snapshot": map[string]any{
				"definition": "local-engine-queue.v1", "family": family, "served_model": served,
				"binding": svc, "source": "/api/status", "raw_metrics": nil,
				"observation": qObs, "client_uncertain": false, "missing_reason": nil,
			},
		}
	}
	nativeIdle := map[string]any{"scope": "native_endpoints", "missing_reason": "native_lifecycle_unavailable", "signals": qSignals, "cancellation": nil}
	wireResp, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"index": 0, "message": map[string]any{"content": "ok"}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 4, "total_tokens": 9, "prompt_tokens_details": map[string]any{"cached_tokens": 0}, "completion_tokens_details": map[string]any{"reasoning_tokens": 0}},
	})
	clientID := fmt.Sprintf("%032x", idx+1)
	caseRaw, _ := canonicaljson.MarshalCompact(firstCase)
	scRes, err := scoring.ScoreCaseBytes(caseRaw, "ok", asMap(bnd["answer_policy"]), scoring.ScorerVersion, "stop")
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []map[string]any{
		{"event_type": "native_observed", "phase": "formal", "request_id": nil, "monotonic_ns": t0 - 10_000_000, "data": nativeIdle},
		{"event_type": "request_started", "phase": "formal", "request_id": reqID, "monotonic_ns": t0, "data": map[string]any{"case_id": cid, "plan_index": 0, "attempt": 1, "body": reqStartedBody}},
		{"event_type": "native_wire", "phase": "formal", "request_id": reqID, "monotonic_ns": tFirst, "data": map[string]any{"client_request_id": clientID, "text": string(wireResp)}},
		{"event_type": "lab_usage", "phase": "formal", "request_id": reqID, "monotonic_ns": tFirst, "data": map[string]any{"prompt_tokens": 5, "completion_tokens": 4, "cached_tokens": 0, "reasoning_tokens": 0, "usage_missing_reasons": map[string]any{"prompt_tokens": nil, "completion_tokens": nil, "cached_tokens": nil, "reasoning_tokens": nil}}},
		{"event_type": "content", "phase": "formal", "request_id": reqID, "monotonic_ns": tFirst, "data": map[string]any{"text": "ok"}},
		{"event_type": "usage", "phase": "formal", "request_id": reqID, "monotonic_ns": tFirst + 1_000_000, "data": map[string]any{"completion_tokens": 4, "prompt_tokens": 5, "source": "endpoint.usage", "scope": "completion_tokens"}},
		{"event_type": "finish", "phase": "formal", "request_id": reqID, "monotonic_ns": tFirst + 2_000_000, "data": map[string]any{"raw_finish_reason": "stop"}},
		{"event_type": "protocol_end", "phase": "formal", "request_id": reqID, "monotonic_ns": tFirst + 3_000_000, "data": map[string]any{}},
		{"event_type": "request_finished", "phase": "formal", "request_id": reqID, "monotonic_ns": tEnd, "data": map[string]any{
			"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": false,
			"error_category": nil, "protocol_complete": true,
			"t_send_ns": t0, "t_first_content_ns": tFirst, "t_first_answer_ns": tFirst, "t_terminal_ns": tEnd,
			"content": "ok", "reasoning": "", "completion_tokens": 4,
			"token_source": "endpoint.usage", "token_scope": "completion_tokens",
		}},
	} {
		if err := j.AppendEvent(ev); err != nil {
			t.Fatalf("AppendEvent(%v): %v", ev["event_type"], err)
		}
	}
	_ = j.Observe("native_clean_receipt", "client_complete", reqID, map[string]any{
		"run_id": rid, "request_id": reqID, "client_request_id": clientID,
		"dirty_token": clientID, "completion_scope": "client_http",
		"basis": "validated_http_response_and_closed_context",
		"finish_reason": "stop", "missing_reason": "native_lifecycle_unavailable",
	})
	_ = j.AppendEvent(map[string]any{"event_type": "native_observed", "phase": "formal", "request_id": reqID, "monotonic_ns": tEnd + 2_000_000, "data": nativeIdle})
	_ = j.AppendEvent(map[string]any{"event_type": "score", "phase": "scoring", "request_id": reqID, "monotonic_ns": tEnd + 5_000_000, "data": scRes})
	_ = j.AppendEvent(map[string]any{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": tEnd + 10_000_000, "data": map[string]any{"reason": "plan_finished"}})
	if _, err := j.Seal(evidence.TrialSealOptions{EngineObservation: engineObs}); err != nil {
		t.Fatalf("Seal(%s): %v", rid, err)
	}
}
