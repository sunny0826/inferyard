package evidence

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

const exportRealInputsScript = `
import base64, json, sys
from copy import deepcopy
from pathlib import Path
from inferyard import SCHEMA_VERSION, __version__
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.config.loader import load_config
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.validation import json_bytes
from inferyard.provenance import tool_source_hash
from inferyard._io import sha256_bytes

out_root = Path(sys.argv[1])
run_id = sys.argv[2]
cfg_path = Path("cli/tests/fixtures/config/valid.toml")

loaded = load_config(cfg_path)
config = loaded.config.to_dict()
config["schema_version"] = SCHEMA_VERSION
config["model"]["display_name"] = "go-journal-parity"
config["generation"]["seed_support"] = "supported"
config["conditions"].update(cache_policy="disabled", model_loaded=True)
config["output"]["root"] = str(out_root)

bundle = loaded.bundle.to_dict()
bundle["schema_version"] = SCHEMA_VERSION
seed = deepcopy(bundle["cases"][0])
bundle["cases"] = [dict(deepcopy(seed), case_id="case-0"), dict(deepcopy(seed), case_id="case-1")]

plan = compile_single_plan(config, bundle)
trial = plan["trials"][0]
ctx = ScoringContext()
run_meta = {
    "kind": "run", "execution_mode": "single", "origin": "measured", "schema_version": SCHEMA_VERSION,
    "run_id": run_id, "experiment_id": plan["experiment"]["experiment_id"], "trial_id": trial["trial_id"],
    "plan_sha256": plan["plan_sha256"], "parent_run_id": None, "relation": "initial",
    "tool_version": __version__, "tool_source_sha256": tool_source_hash(),
    "definition_versions": plan["experiment"]["definition_versions"],
    "resumed_case_ids": [], "diagnostic": False,
}
selection = {
    "schema_version": SCHEMA_VERSION, "run_id": run_id, "trial_id": trial["trial_id"],
    "case_ids": list(trial["case_order"]), "scorer_sha256": ctx.identity(),
    "config_sha256": sha256_bytes(json_bytes(config)),
    "bundle_sha256": sha256_bytes(json_bytes(bundle)),
    "parent_events_sha256": None,
}
scores = [score_case(c, c["reference_answer"], bundle["answer_policy"]) for c in bundle["cases"]]
timings = capture_timings({"cache_n": 0, "prompt_n": 12, "predicted_n": 3, "prompt_ms": 10.0, "predicted_ms": 20.0}, final=True)
print(json.dumps({
    "run": run_meta, "plan": plan, "selection": selection, "config": config, "bundle": bundle,
    "scores": scores, "timings": timings,
    "config_source_b64": base64.b64encode(cfg_path.read_bytes()).decode("ascii"),
}))
`

func runPythonVerifyCLI(t *testing.T, runDir string) map[string]any {
	t.Helper()
	root := repoRootDir(t)
	cliDir := filepath.Join(root, "cli")
	var pyBin string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyBin = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyBin != "" {
		cmd = exec.Command(pyBin, "-B", "-m", "inferyard", "verify", "--path", runDir)
	} else {
		cmd = exec.Command("uv", "run", "--frozen", "--project", cliDir, "python", "-B", "-m", "inferyard", "verify", "--path", runDir)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("inferyard verify --path %s failed: %v\nstdout:\n%s\nstderr:\n%s", runDir, err, stdout.String(), stderr.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("parse verify stdout JSON failed: %v\nraw:\n%s", err, stdout.String())
	}
	return payload
}

func buildParityRunInGo(t *testing.T, runID string, redactor JournalRedactor, secret string) (*TrialJournal, map[string]any) {
	t.Helper()
	tmp := t.TempDir()
	rawFixture := runPythonHelper(t, exportRealInputsScript, tmp, runID)
	parsed, err := canonicaljson.ParseStrict([]byte(rawFixture))
	if err != nil {
		t.Fatalf("parse fixture JSON: %v", err)
	}
	fx := parsed.(map[string]any)
	rawTOML, err := base64.StdEncoding.DecodeString(fx["config_source_b64"].(string))
	if err != nil {
		t.Fatalf("decode toml: %v", err)
	}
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
		RunMeta:               fx["run"].(map[string]any),
		Plan:                  fx["plan"].(map[string]any),
		Selection:             fx["selection"].(map[string]any),
		Config:                fx["config"].(map[string]any),
		Bundle:                fx["bundle"].(map[string]any),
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
	idPayload := map[string]any{"verification": "verified", "source": "go-journal-parity"}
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

	cfg := fx["config"].(map[string]any)
	bundle := fx["bundle"].(map[string]any)
	cases := bundle["cases"].([]any)
	scores := fx["scores"].([]any)
	timings := fx["timings"].(map[string]any)

	cursor := int64(1_000_000_000)
	for idx, rawCase := range cases {
		c := rawCase.(map[string]any)
		reqID := runID + ":formal:" + string(rune('1'+idx))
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
		start := cursor
		end := cursor + 1_000_000_000
		cursor = end + 1_000_000_000
		ans := c["reference_answer"].(string)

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
			{"event_type": "score", "phase": "scoring", "request_id": reqID, "monotonic_ns": end + 1, "data": scores[idx].(map[string]any)},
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
			"value": int64(8 * 1024 * 1024 * 1024), "unit": "bytes", "source": "go-parity",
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

func TestTrialJournalParityGoAndPythonVerify(t *testing.T) {
	j, manifest := buildParityRunInGo(t, "go-journal-parity-1", nil, "")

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

	// 1. Go verification.
	if lims, err := VerifyManifest(j.Dir()); err != nil || len(lims) != 0 {
		t.Fatalf("Go VerifyManifest = %v, %v", lims, err)
	}
	ev, err := LoadTrialEvidence(j.Dir(), LoadOptions{})
	if err != nil {
		t.Fatalf("Go LoadTrialEvidence: %v", err)
	}
	if ev.LayoutVersion() != LayoutVersionV2 || !ev.Sealed() || ev.RunID() != "go-journal-parity-1" {
		t.Fatalf("unexpected Go TrialEvidence: layout=%d sealed=%v runID=%q", ev.LayoutVersion(), ev.Sealed(), ev.RunID())
	}
	if err := VerifyMessageSnapshots(ev); err != nil {
		t.Fatalf("Go VerifyMessageSnapshots: %v", err)
	}
	ledger, err := ReduceTrialEvents(ev, false)
	if err != nil || ledger.StopReason != "plan_finished" || len(ledger.Requests) != 2 {
		t.Fatalf("Go ReduceTrialEvents = %+v, %v", ledger, err)
	}
	if caps, err := ev.BoundCapabilities(); err != nil || !caps.Verified() {
		t.Fatalf("Go BoundCapabilities = %+v, %v", caps, err)
	}

	// 2. Python CLI verification: inferyard verify --path <runDir>.
	pyVerify := runPythonVerifyCLI(t, j.Dir())
	if pyVerify["status"] != "verified" {
		t.Fatalf("Python verify status = %v, want verified; full=%+v", pyVerify["status"], pyVerify)
	}
	details, _ := pyVerify["details"].(map[string]any)
	if details["verified"] != true || details["sealed"] != true || details["execution_completeness"] != "complete" {
		t.Fatalf("Python verify details unexpected: %+v", details)
	}
}

func TestTrialJournalParityRedactedRunVerify(t *testing.T) {
	const secret = "hf_ParitySecretToken987654"
	redactor := newTestRedactor(secret)
	j, _ := buildParityRunInGo(t, "go-journal-parity-redacted", redactor, secret)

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
		t.Fatalf("Go VerifyManifest(redacted) = %v, %v", lims, err)
	}
	pyVerify := runPythonVerifyCLI(t, j.Dir())
	if pyVerify["status"] != "verified" {
		t.Fatalf("Python verify(redacted) status = %v, want verified; full=%+v", pyVerify["status"], pyVerify)
	}
}
