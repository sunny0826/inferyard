package evidence

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func repoRootDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func runPythonHelper(t *testing.T, script string, extraArgs ...string) string {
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
		args := append([]string{"-B", "-c", script}, extraArgs...)
		cmd = exec.Command(pyBin, args...)
	} else {
		args := append([]string{"run", "--directory", cliDir, "--frozen", "python", "-B", "-c", script}, extraArgs...)
		cmd = exec.Command("uv", args...)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

const buildRealV2Script = `
import json, sys
from copy import deepcopy
from pathlib import Path
from inferyard import SCHEMA_VERSION
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.config.loader import load_config
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.engine_profiles import PRISM_BUILD
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.validation import json_bytes
from inferyard.evidence.journal import TrialJournal

out_root = Path(sys.argv[1])
run_id = sys.argv[2]
with_derived = sys.argv[3] == "1"
cfg_path = Path("cli/tests/fixtures/config/valid.toml")

loaded = load_config(cfg_path)
config = loaded.config.to_dict()
config["schema_version"] = SCHEMA_VERSION
config["model"]["display_name"] = "go-evidence-fixture"
config["generation"]["seed_support"] = "supported"
config["conditions"].update(cache_policy="disabled", model_loaded=True)
config["output"]["root"] = str(out_root)

bundle = loaded.bundle.to_dict()
bundle["schema_version"] = SCHEMA_VERSION
seed = deepcopy(bundle["cases"][0])
bundle["cases"] = [dict(deepcopy(seed), case_id="case-0"), dict(deepcopy(seed), case_id="case-1")]

plan = compile_single_plan(config, bundle)
raw_toml = cfg_path.read_bytes()
store = TrialJournal(
    out_root, plan, plan["trials"][0]["trial_id"], config, bundle,
    run_id=run_id, execution_mode="single", scoring_context=ScoringContext(),
    configuration_source={"media_type": "application/toml", "data": raw_toml, "missing_reason": None},
)
env_payload = {"platform": "Linux", "ac_online": True, "profile": "balanced"}
store.observe("environment", deepcopy(env_payload), stage="start")
store.observe("environment", deepcopy(env_payload), stage="end")
store.observe("service_properties", {"build_info": PRISM_BUILD, "total_slots": 1}, stage="post_idle")
store.observe("identity", {"verification": "verified", "source": "fixture"}, stage="post_probe")
store.observe("token_budgets", {
    "definition": "token-budgets.v2",
    "entries": [
        {"phase": "formal", "case_id": "case-0", "budget": {"input_tokens": 12, "output_budget": 16}},
        {"phase": "formal", "case_id": "case-1", "budget": {"input_tokens": 14, "output_budget": 16}},
    ],
}, stage="prepare")

cursor = 10**9
for idx, case in enumerate(bundle["cases"]):
    req_id = f"{run_id}:formal:{idx+1}"
    body = {
        "model": config["model"]["display_name"],
        "messages": [{"role": "user", "content": case["prompt"]}],
        "stream": True,
        "generation": config["generation"],
    }
    store.prepare_request(req_id, "formal", idx + 1, body)
    start, end = cursor, cursor + 10**9
    cursor = end + 10**9
    store.event("request_started", "formal", req_id, {"case_id": case["case_id"], "plan_index": idx, "attempt": 1, "body": body}, monotonic_ns=start - 1)
    store.event("arrival_capture", "formal", req_id, {"streaming": True, "source": "decoded_delta"}, monotonic_ns=start)
    store.event("http_response", "formal", req_id, {"status_code": 200}, monotonic_ns=start + 1)
    ans = case["reference_answer"]
    store.event("block_arrived", "formal", req_id, {"index": 1, "channel": "content"}, monotonic_ns=start + 2)
    store.event("content", "formal", req_id, {"text": ans}, monotonic_ns=start + 2)
    store.event("usage", "formal", req_id, {"completion_tokens": 3, "prompt_tokens": 12, "source": "endpoint.usage", "scope": "completion_tokens"}, monotonic_ns=end - 3)
    store.event("finish", "formal", req_id, {"raw_finish_reason": "stop"}, monotonic_ns=end - 2)
    timings = capture_timings({"cache_n": 0, "prompt_n": 12, "predicted_n": 3, "prompt_ms": 10.0, "predicted_ms": 20.0}, final=True)
    store.event("engine_timings", "formal", req_id, timings, monotonic_ns=end - 1)
    store.event("protocol_end", "formal", req_id, {}, monotonic_ns=end)
    store.event("request_finished", "formal", req_id, {
        "execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False,
        "error_category": None, "protocol_complete": True,
        "t_send_ns": start, "t_first_content_ns": start + 2, "t_first_answer_ns": start + 2, "t_terminal_ns": end,
        "content": ans, "reasoning": "", "completion_tokens": 3,
        "token_source": "endpoint.usage", "token_scope": "completion_tokens",
    }, monotonic_ns=end)
    store.event("score", "scoring", req_id, score_case(case, ans, bundle["answer_policy"]), monotonic_ns=end + 1)
    store.event("idle_observed", "formal", req_id, {"state": "idle", "source": "/slots:is_processing"}, monotonic_ns=end + 2)
    store.sample({
        "phase": "formal", "request_id": req_id, "metric_name": "system_mem_available", "value": 8 * 1024**3,
        "unit": "bytes", "source": "fixture", "read_started_ns": start + 10, "read_finished_ns": start + 11,
        "server_pid": None, "process_start_ticks": None, "missing_reason": None,
    })

store.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=cursor + 10**9)
if with_derived:
    (store.path / "summary.json").write_bytes(b'{"derived":true}\n')
store.seal()
store.close()
print(str(store.path))
`

func generateRealV2Run(t *testing.T, root, runID string, withDerived bool) string {
	t.Helper()
	flag := "0"
	if withDerived {
		flag = "1"
	}
	return runPythonHelper(t, buildRealV2Script, root, runID, flag)
}

func generateRealV1RunFromV2(t *testing.T, v2Dir, v1Dir string) string {
	t.Helper()
	ev, err := LoadTrialEvidence(v2Dir, LoadOptions{})
	if err != nil {
		t.Fatalf("LoadTrialEvidence(v2): %v", err)
	}
	if err := os.MkdirAll(v1Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCanonical := func(name string, v any) {
		raw, err := canonicaljson.MarshalCompact(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(v1Dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range InputKinds {
		doc, err := ev.Input(kind)
		if err != nil {
			t.Fatalf("v2 Input(%s): %v", kind, err)
		}
		writeCanonical(InputFiles[kind], doc)
	}
	for _, copyName := range []string{"events.jsonl", "memory.jsonl", "environment.jsonl", "schedule.jsonl"} {
		raw, err := os.ReadFile(filepath.Join(v2Dir, copyName))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v1Dir, copyName), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, spec := range []struct{ kind, stage, file string }{
		{"environment", "start", "environment.start.json"},
		{"environment", "end", "environment.end.json"},
		{"service_properties", "post_idle", "service.props.json"},
		{"identity", "post_probe", "identity.json"},
		{"token_budgets", "prepare", "token-budgets.v2.json"},
	} {
		obs, err := ev.Observation(spec.kind, spec.stage, "")
		if err != nil || obs == nil {
			t.Fatalf("v2 Observation(%s, %s): %v", spec.kind, spec.stage, err)
		}
		writeCanonical(spec.file, obs)
	}
	if src, err := ev.ConfigurationSource(); err == nil && src != nil && len(src.Data) > 0 {
		if err := os.WriteFile(filepath.Join(v1Dir, "config.input.toml"), src.Data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reqIDs, err := ev.PreparedRequestIDs()
	if err != nil {
		t.Fatal(err)
	}
	runDoc, _ := ev.Run()
	runID := runDoc["run_id"].(string)
	for i, reqID := range reqIDs {
		rec, err := ev.PreparedRequest(reqID)
		if err != nil {
			t.Fatal(err)
		}
		snapName, err := SnapshotFilename(runID, rec.Phase, i+1)
		if err != nil {
			t.Fatal(err)
		}
		writeCanonical(snapName, rec.Body)
	}
	entries, err := os.ReadDir(v1Dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]any{}
	for _, e := range entries {
		if e.IsDir() || e.Name() == "manifest.json" {
			continue
		}
		sha, sz, err := SHA256File(filepath.Join(v1Dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = map[string]any{"sha256": sha, "bytes": sz, "derived": false}
	}
	manifest := map[string]any{
		"schema_version": SchemaVersion,
		"run_id":         runID,
		"sealed":         true,
		"files":          files,
		"kind":           runDoc["kind"],
		"execution_mode": runDoc["execution_mode"],
		"origin":         runDoc["origin"],
		"experiment_id":  runDoc["experiment_id"],
		"trial_id":       runDoc["trial_id"],
	}
	writeCanonical("manifest.json", manifest)
	return v1Dir
}
