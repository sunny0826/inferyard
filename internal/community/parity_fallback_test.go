package community

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestParitySubmitDryRunInputsAndEventsFallback(t *testing.T) {
	uvPath := requireUV(t)
	root := repoRootForTest(t)
	cliDir := filepath.Join(root, "cli")
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "empty-cache")
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", cacheDir)
	env := []string{"INFERYARD_CATALOG_CACHE_DIR=" + cacheDir}

	// Use Python TrialJournal to create two genuine sealed layout-2 runs with NO report/studio.json
	// and NO summary.json: one with L07 decode_tps timings, and one falling back to N04 output_tps.
	script := `
import json, sys
from copy import deepcopy
from pathlib import Path
from inferyard import SCHEMA_VERSION
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.config.loader import load_config
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.engine_timing import SERVER_DEFINITION, capture_timings
from inferyard.evidence.journal import TrialJournal

out_root = Path(sys.argv[1])
cfg_toml = Path(sys.argv[2])

def build_run(run_id: str, include_l07: bool) -> None:
    loaded = load_config(cfg_toml)
    config = loaded.config.to_dict()
    config["schema_version"] = SCHEMA_VERSION
    config["model"]["display_name"] = "SmolLM2 135M Instruct"
    config["model"]["local_path"] = "/Users/alice/models/SmolLM2-135M-Instruct-Q4_K_M.gguf"
    config["generation"]["seed_support"] = "supported"
    config["conditions"].update(cache_policy="disabled", model_loaded=True)
    config["output"]["root"] = str(out_root)

    bundle = loaded.bundle.to_dict()
    bundle["schema_version"] = SCHEMA_VERSION
    bundle["bundle_id"] = "zh-core-v3"
    bundle["version"] = "3.1.0"
    seed = deepcopy(bundle["cases"][0])
    bundle["cases"] = [dict(deepcopy(seed), case_id=f"case-{i}") for i in range(13)]
    config["bundle"]["version"] = bundle["version"]

    plan = compile_single_plan(config, bundle)
    store = TrialJournal(
        out_root, plan, plan["trials"][0]["trial_id"], config, bundle,
        run_id=run_id, execution_mode="single", scoring_context=ScoringContext(),
    )
    env_doc = {
        "platform": "Linux", "architecture": "x86_64", "kernel": "fixture-kernel",
        "os_release": {"ID": "fixture", "VERSION_ID": "1"}, "cpu_flags": ["avx2"],
        "scaling_driver": "fixture", "cpu_model": "Apple M4 Max", "logical_cpus": 16,
        "memory_total_bytes": 64 * 1024**3, "ac_online": True, "profile": "balanced",
        "governor": "powersave", "epp": "balance_performance",
        "swap_pages": {"pswpin": 0, "pswpout": 0},
    }
    store.observe("environment", deepcopy(env_doc), stage="start")
    store.observe("environment", deepcopy(env_doc), stage="end")
    gen_keys = ("seed","temperature","top_k","top_p","min_p","presence_penalty","repeat_penalty","max_tokens")
    params = {k: {"requested": config["generation"][k], "effective": config["generation"][k], "verification": "verified", "source": "fixture"} for k in gen_keys}
    store.observe("identity", {"verification": "verified", "source": "fixture", "runtime_library_hashes": {"a.so": "a"*64}, "effective_parameters": {"parameters": params}}, stage="post_probe")

    cursor = 10**9
    for idx, case in enumerate(bundle["cases"]):
        key = f"req-{idx}"
        start, end = cursor, cursor + 10**9
        cursor = end + 10**9
        body = {"model": config["model"]["display_name"], "messages": [{"role": "user", "content": case["prompt"]}], "stream": True, "generation": config["generation"]}
        store.prepare_request(key, "formal", idx + 1, body)
        store.event("request_started", "formal", key, {"case_id": case["case_id"], "plan_index": idx, "attempt": 1, "body": body}, monotonic_ns=start - 1)
        if include_l07:
            store.event("arrival_capture", "formal", key, {"streaming": True, "source": "decoded_delta"}, monotonic_ns=start)
        answer = case["reference_answer"] if idx < 7 else "wrong-answer"
        if include_l07:
            store.event("block_arrived", "formal", key, {"index": 1, "channel": "content"}, monotonic_ns=start + 1)
        store.event("content", "formal", key, {"text": answer}, monotonic_ns=start + 1)
        store.event("usage", "formal", key, {"completion_tokens": 20, "prompt_tokens": 10, "source": "endpoint.usage", "scope": "completion_tokens"}, monotonic_ns=start + 2)
        store.event("finish", "formal", key, {"raw_finish_reason": "stop"}, monotonic_ns=end - 2)
        if include_l07:
            timings = capture_timings({"cache_n": 0, "prompt_n": 10, "predicted_n": 21, "prompt_ms": 50.0, "predicted_ms": 250.0 + idx * 10.0}, final=True, definition=SERVER_DEFINITION)
            store.event("engine_timings", "formal", key, timings, monotonic_ns=end - 1)
        store.event("protocol_end", "formal", key, {}, monotonic_ns=end)
        store.event("request_finished", "formal", key, {
            "execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False,
            "error_category": None, "protocol_complete": True,
            "t_send_ns": start, "t_first_content_ns": start + 1, "t_first_answer_ns": start + 1, "t_terminal_ns": end,
            "content": answer, "reasoning": "", "completion_tokens": 20,
            "token_source": "endpoint.usage", "token_scope": "completion_tokens",
        }, monotonic_ns=end)
        store.event("score", "scoring", key, score_case(case, answer, bundle["answer_policy"]), monotonic_ns=end + 1)
        ep = config["endpoint"]
        store.sample({
            "phase": "formal", "request_id": key, "metric_name": "service_rss", "value": (5 + (idx % 3)) * 1024**3,
            "unit": "bytes", "source": "fixture", "read_started_ns": start + 10, "read_finished_ns": start + 11,
            "server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"], "missing_reason": None,
        })
    store.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=cursor + 10**9)
    store.seal()
    store.close()

build_run("run-l07", True)
build_run("run-n04", False)
`
	cfgToml := filepath.Join(root, "cli", "tests", "fixtures", "config", "valid.toml")
	genCmd := exec.Command(uvPath, "run", "--directory", cliDir, "--frozen", "python", "-c", script, tmp, cfgToml)
	genCmd.Dir = root
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("generate layout-2 parity runs failed: %v\n%s", err, out)
	}

	for _, name := range []string{"run-l07", "run-n04"} {
		runDir := filepath.Join(tmp, name)
		goRes, err := SubmitRunDir(context.Background(), runDir, ProjectOptions{}, true, nil)
		if err != nil {
			t.Fatalf("Go SubmitRunDir(%s): %v", name, err)
		}
		pyOut, pyErr, err := runPythonCLI(t, env, "submit", "--run", runDir, "--dry-run")
		if err != nil {
			t.Fatalf("python submit(%s) failed: %v stderr=%s", name, err, pyErr)
		}
		assertParityBytes(t, "submit --dry-run (inputs.json+events.jsonl "+name+")", marshalGoCanonical(t, goRes), extractPythonCLIDetails(t, pyOut))
	}
}
