package evidence

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/contracts/timing"
)

func buildCompleteRunInGo(t *testing.T, runID string, redactor JournalRedactor, secret string) (*TrialJournal, map[string]any) {
	t.Helper()
	tmp := t.TempDir()
	runMeta, plan, selection, cfg, bundle, rawTOML := buildRealV2FixtureInputs(t, tmp, runID)
	if secret != "" {
		rawTOML = append(rawTOML, []byte("\n# diagnostic comment containing "+secret+"\n")...)
	}

	var liveKinds []string
	emitter := NewLiveEventEmitter(func(eventType string, _ map[string]any) {
		liveKinds = append(liveKinds, eventType)
	})
	j, err := OpenTrialJournal(TrialJournalOptions{
		OutputRoot:            tmp,
		RunID:                 runID,
		RunMeta:               runMeta,
		Plan:                  plan,
		Selection:             selection,
		Config:                cfg,
		Bundle:                bundle,
		ConfigSourceBytes:     rawTOML,
		ConfigSourceMediaType: "application/toml",
		Redactor:              redactor,
		LiveEvents:            emitter,
	})
	if err != nil {
		t.Fatalf("OpenTrialJournal: %v", err)
	}

	envSnap := map[string]any{"platform": "Linux", "ac_online": true, "profile": "balanced"}
	if err := j.Observe("environment", "start", "", envSnap); err != nil {
		t.Fatalf("Observe env start: %v", err)
	}
	if err := j.Observe("environment", "end", "", envSnap); err != nil {
		t.Fatalf("Observe env end: %v", err)
	}
	if err := j.AppendObservation("service_properties", map[string]any{"build_info": PrismBuild, "total_slots": 1}); err != nil {
		t.Fatalf("service_properties: %v", err)
	}
	idPayload := map[string]any{"verification": "verified", "source": "go-journal-contract"}
	if secret != "" {
		idPayload["note"] = "token=" + secret
	}
	if err := j.Observe("identity", "post_probe", "", idPayload); err != nil {
		t.Fatalf("identity: %v", err)
	}
	if err := j.AppendObservation("token_budgets", map[string]any{
		"definition": "token-budgets.v2",
		"entries": []any{
			map[string]any{"phase": "formal", "case_id": "case-0", "budget": map[string]any{"input_tokens": 12, "output_budget": 16}},
			map[string]any{"phase": "formal", "case_id": "case-1", "budget": map[string]any{"input_tokens": 14, "output_budget": 16}},
		},
	}); err != nil {
		t.Fatalf("token_budgets: %v", err)
	}

	timings := timing.CaptureTimings(map[string]any{"cache_n": 0, "prompt_n": 12, "predicted_n": 3, "prompt_ms": 10.0, "predicted_ms": 20.0}, true)
	cursor := int64(1_000_000_000)
	for idx, rawCase := range bundle["cases"].([]any) {
		c := rawCase.(map[string]any)
		reqID := fmt.Sprintf("%s:formal:%d", runID, idx+1)
		body := map[string]any{
			"model":      cfg["model"].(map[string]any)["display_name"],
			"messages":   []any{map[string]any{"role": "user", "content": c["prompt"]}},
			"stream":     true,
			"generation": cfg["generation"],
		}
		if err := j.PrepareRequest(map[string]any{
			"request_id": reqID, "phase": "formal", "ordinal": idx + 1, "body": body,
		}); err != nil {
			t.Fatalf("PrepareRequest(%d): %v", idx, err)
		}
		start, end := cursor, cursor+1_000_000_000
		cursor = end + 1_000_000_000
		ans := c["reference_answer"].(string)
		scoreDoc := map[string]any{
			"schema_version": SchemaVersion, "category": "instruction", "quality_state": "pass",
			"passed": true, "scorer_version": "phase2.v3", "scorer_sha256": strings.Repeat("d", 64),
			"case_id": c["case_id"],
		}
		events := []map[string]any{
			{"event_type": "request_started", "phase": "formal", "request_id": reqID, "monotonic_ns": start - 1,
				"data": map[string]any{"case_id": c["case_id"], "plan_index": idx, "attempt": 1, "body": body}},
			{"event_type": "arrival_capture", "phase": "formal", "request_id": reqID, "monotonic_ns": start,
				"data": map[string]any{"streaming": true, "source": "decoded_delta"}},
			{"event_type": "http_response", "phase": "formal", "request_id": reqID, "monotonic_ns": start + 1,
				"data": map[string]any{"status_code": 200}},
			{"event_type": "block_arrived", "phase": "formal", "request_id": reqID, "monotonic_ns": start + 2,
				"data": map[string]any{"index": 1, "channel": "content"}},
			{"event_type": "content", "phase": "formal", "request_id": reqID, "monotonic_ns": start + 2,
				"data": map[string]any{"text": ans}},
			{"event_type": "usage", "phase": "formal", "request_id": reqID, "monotonic_ns": end - 3,
				"data": map[string]any{"completion_tokens": 3, "prompt_tokens": 12, "source": "endpoint.usage", "scope": "completion_tokens"}},
			{"event_type": "finish", "phase": "formal", "request_id": reqID, "monotonic_ns": end - 2,
				"data": map[string]any{"raw_finish_reason": "stop"}},
			{"event_type": "engine_timings", "phase": "formal", "request_id": reqID, "monotonic_ns": end - 1, "data": timings},
			{"event_type": "protocol_end", "phase": "formal", "request_id": reqID, "monotonic_ns": end, "data": map[string]any{}},
			{"event_type": "request_finished", "phase": "formal", "request_id": reqID, "monotonic_ns": end,
				"data": map[string]any{
					"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": false,
					"error_category": nil, "protocol_complete": true,
					"t_send_ns": start, "t_first_content_ns": start + 2, "t_first_answer_ns": start + 2, "t_terminal_ns": end,
					"content": ans, "reasoning": "", "completion_tokens": 3,
					"token_source": "endpoint.usage", "token_scope": "completion_tokens",
				}},
			{"event_type": "score", "phase": "scoring", "request_id": reqID, "monotonic_ns": end + 1, "data": scoreDoc},
			{"event_type": "idle_observed", "phase": "formal", "request_id": reqID, "monotonic_ns": end + 2,
				"data": map[string]any{"state": "idle", "source": "/slots:is_processing"}},
		}
		for _, ev := range events {
			if err := j.AppendEvent(ev); err != nil {
				t.Fatalf("AppendEvent(%s): %v", ev["event_type"], err)
			}
		}
		if err := j.AppendMemory(map[string]any{
			"phase": "formal", "request_id": reqID, "metric_name": "system_mem_available",
			"value": int64(8 * 1024 * 1024 * 1024), "unit": "bytes", "source": "go-contract",
			"read_started_ns": start + 10, "read_finished_ns": start + 11,
			"server_pid": nil, "process_start_ticks": nil, "missing_reason": nil,
		}); err != nil {
			t.Fatalf("AppendMemory(%d): %v", idx, err)
		}
		if err := j.AppendEnvironment(map[string]any{
			"monotonic_ns": start + 50, "phase": "formal", "snapshot": envSnap,
		}); err != nil {
			t.Fatalf("AppendEnvironment(%d): %v", idx, err)
		}
		if err := j.AppendSchedule(map[string]any{
			"phase": "formal", "request_id": reqID, "capture": "request_end",
			"read_started_ns": end + 5, "read_finished_ns": end + 10, "kind": "resource_boundary",
		}); err != nil {
			t.Fatalf("AppendSchedule(%d): %v", idx, err)
		}
	}
	safetyRow := map[string]any{
		"definition": "safety_check_trace.v1", "run_id": j.RunID(), "clock_id": j.ClockID(),
		"sequence": 1, "utc": "2026-12-10T21:46:55.000000+00:00",
		"check_started_ns": cursor, "check_finished_ns": cursor + 5,
		"trigger": "boundary", "configured_interval_ns": 1_000_000_000,
		"periodic_start_gap_ns": nil, "outcome": "passed", "error": nil, "observation": nil,
	}
	if secret != "" {
		safetyRow["observation"] = map[string]any{"note": secret}
	}
	if err := j.AppendSafetyCheck(safetyRow); err != nil {
		t.Fatalf("AppendSafetyCheck: %v", err)
	}
	if err := j.AppendEvent(map[string]any{
		"event_type": "run_stopped", "phase": "finalizing", "request_id": nil,
		"monotonic_ns": cursor + 1_000_000_000, "data": map[string]any{"reason": "plan_finished"},
	}); err != nil {
		t.Fatalf("run_stopped: %v", err)
	}
	manifest, err := j.Seal(TrialSealOptions{})
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if len(liveKinds) == 0 || liveKinds[0] != "run_created" {
		t.Fatalf("expected run_created first live event, got %v", liveKinds)
	}
	return j, manifest
}

func TestTrialJournalLayoutV2SealAndVerify(t *testing.T) {
	j, manifest := buildCompleteRunInGo(t, "go-journal-contract-1", nil, "")

	// Layout v2 purity: must contain safety-checks.jsonl and NO v1 files.
	files := manifest["files"].(map[string]any)
	if _, ok := files["safety-checks.jsonl"]; !ok {
		t.Fatalf("expected lazy safety-checks.jsonl in manifest files: %v", files)
	}
	for _, forbidden := range []string{"run.json", "summary.json", "records.jsonl"} {
		if _, exists := files[forbidden]; exists {
			t.Fatalf("forbidden file %s found in Layout v2 manifest", forbidden)
		}
	}

	if lims, err := VerifyManifest(j.Dir()); err != nil || len(lims) != 0 {
		t.Fatalf("VerifyManifest = %v, %v", lims, err)
	}
	ev, err := LoadTrialEvidence(j.Dir(), LoadOptions{})
	if err != nil {
		t.Fatalf("LoadTrialEvidence: %v", err)
	}
	if ev.LayoutVersion() != LayoutVersionV2 || !ev.Sealed() || ev.RunID() != "go-journal-contract-1" {
		t.Fatalf("unexpected TrialEvidence: layout=%d sealed=%v runID=%q", ev.LayoutVersion(), ev.Sealed(), ev.RunID())
	}
	if err := VerifyMessageSnapshots(ev); err != nil {
		t.Fatalf("VerifyMessageSnapshots: %v", err)
	}
	ledger, err := ReduceTrialEvents(ev, false)
	if err != nil || ledger.StopReason != "plan_finished" || len(ledger.Requests) != 2 {
		t.Fatalf("ReduceTrialEvents = %+v, %v", ledger, err)
	}
	if caps, err := ev.BoundCapabilities(); err != nil || !caps.Verified() {
		t.Fatalf("BoundCapabilities = %+v, %v", caps, err)
	}
}

func TestTrialJournalRedactedRunVerify(t *testing.T) {
	const secret = "hf_ContractSecretToken987654"
	redactor := newTestRedactor(secret)
	j, _ := buildCompleteRunInGo(t, "go-journal-contract-redacted", redactor, secret)

	if !j.Redacted() {
		t.Fatal("expected j.Redacted() == true")
	}
	entries, err := os.ReadDir(j.Dir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		raw, rErr := os.ReadFile(filepath.Join(j.Dir(), e.Name()))
		if rErr != nil {
			t.Fatal(rErr)
		}
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("secret leaked into %s", e.Name())
		}
	}

	if lims, err := VerifyManifest(j.Dir()); err != nil || len(lims) != 0 {
		t.Fatalf("VerifyManifest(redacted) = %v, %v", lims, err)
	}
	ev, err := LoadTrialEvidence(j.Dir(), LoadOptions{})
	if err != nil || !ev.Sealed() {
		t.Fatalf("LoadTrialEvidence(redacted) = %v, %v", ev != nil, err)
	}
}
