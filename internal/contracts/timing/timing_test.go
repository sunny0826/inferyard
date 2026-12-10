package timing

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func runPython(t *testing.T, script string, stdin []byte) []byte {
	t.Helper()
	root := repoRoot(t)
	cliDir := filepath.Join(root, "cli")
	var pyExe string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyExe = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyExe != "" {
		cmd = exec.Command(pyExe, "-B", "-c", script)
	} else {
		cmd = exec.Command("uv", "run", "--frozen", "--directory", cliDir, "python", "-B", "-c", script)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python helper failed: %v\nstderr:\n%s", err, stderr.String())
	}
	return stdout.Bytes()
}

func TestCaptureTimingsAndEngineRatesParity(t *testing.T) {
	captureCases := []map[string]any{
		{
			"name":       "valid_prism",
			"raw":        map[string]any{"cache_n": 20, "prompt_n": 80, "prompt_ms": 400, "predicted_n": 11, "predicted_ms": 500},
			"final":      true,
			"definition": Definition,
		},
		{
			"name":       "valid_server_float_dur",
			"raw":        map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 125.5, "predicted_n": 21, "predicted_ms": 1000.0},
			"final":      true,
			"definition": ServerDefinition,
		},
		{
			"name":       "speculative_flag",
			"raw":        map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50, "draft_n": 4},
			"final":      true,
			"definition": Definition,
		},
		{
			"name":       "strata_valid_with_rate",
			"raw":        map[string]any{"cache_n": 1, "prompt_n": 50, "prompt_ms": 200.0, "predicted_n": 30, "predicted_ms": 400.0, "predicted_per_second": 75.25, "draft_n_accepted": 5},
			"final":      true,
			"definition": StrataDefinition,
		},
		{
			"name":       "strata_negative_rate",
			"raw":        map[string]any{"cache_n": 1, "prompt_n": 50, "prompt_ms": 200.0, "predicted_n": 30, "predicted_ms": 400.0, "predicted_per_second": -1.5},
			"final":      true,
			"definition": StrataDefinition,
		},
		{
			"name":       "omlx_both_rates",
			"raw":        map[string]any{"cache_n": 5, "prompt_n": 100, "prompt_ms": 0.0, "predicted_n": 40, "predicted_ms": 0.0, "prompt_per_second": 512.5, "predicted_per_second": 88.0},
			"final":      true,
			"definition": OMLXDefinition,
		},
		{
			"name":       "omlx_bad_prompt_rate",
			"raw":        map[string]any{"cache_n": 5, "prompt_n": 100, "prompt_ms": 10.0, "predicted_n": 40, "predicted_ms": 10.0, "prompt_per_second": "bad"},
			"final":      true,
			"definition": OMLXDefinition,
		},
		{
			"name":       "negative_count",
			"raw":        map[string]any{"cache_n": -1, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50},
			"final":      true,
			"definition": Definition,
		},
		{
			"name":       "negative_duration",
			"raw":        map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": -0.1, "predicted_n": 5, "predicted_ms": 50},
			"final":      true,
			"definition": Definition,
		},
		{
			"name":       "bool_as_int_rejected",
			"raw":        map[string]any{"cache_n": true, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50},
			"final":      true,
			"definition": Definition,
		},
		{
			"name":       "float_as_count_rejected",
			"raw":        map[string]any{"cache_n": 0.0, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50},
			"final":      true,
			"definition": Definition,
		},
		{
			"name":       "non_dict_raw",
			"raw":        "not-a-dict",
			"final":      false,
			"definition": OMLXDefinition,
		},
		{
			"name":       "zero_durations",
			"raw":        map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 0, "predicted_n": 5, "predicted_ms": 0.0},
			"final":      true,
			"definition": ServerDefinition,
		},
		{
			"name":       "overflow_duration",
			"raw":        map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 1e16, "predicted_n": 5, "predicted_ms": 10},
			"final":      true,
			"definition": ServerDefinition,
		},
	}

	rawValid := map[string]any{"cache_n": 20, "prompt_n": 80, "prompt_ms": 400, "predicted_n": 11, "predicted_ms": 500}
	rateRows := []map[string]any{
		{"name": "prism_verified", "execution_state": "completed", "engine_build_verified": true, "engine_timings": []any{CaptureTimings(rawValid, true)}},
		{"name": "prism_unverified", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(rawValid, true)}},
		{"name": "server_unverified_ok", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(rawValid, true, ServerDefinition)}},
		{"name": "failed_state", "execution_state": "failed", "engine_build_verified": true, "engine_timings": []any{CaptureTimings(rawValid, true)}},
		{"name": "missing_records", "execution_state": "completed", "engine_build_verified": true},
		{"name": "nonfinal_only", "execution_state": "completed", "engine_build_verified": true, "engine_timings": []any{CaptureTimings(rawValid, false)}},
		{"name": "ambiguous_finals", "execution_state": "completed", "engine_build_verified": true, "engine_timings": []any{CaptureTimings(rawValid, true), CaptureTimings(rawValid, true)}},
		{"name": "unknown_definition", "execution_state": "completed", "engine_build_verified": true, "engine_timings": []any{CaptureTimings(rawValid, true, "unknown.v1")}},
		{"name": "invalid_payload", "execution_state": "completed", "engine_build_verified": true, "engine_timings": []any{CaptureTimings(map[string]any{"cache_n": -1}, true, ServerDefinition)}},
		{"name": "speculative_prism_rejected", "execution_state": "completed", "engine_build_verified": true, "engine_timings": []any{CaptureTimings(map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50, "draft_n": 2}, true)}},
		{"name": "speculative_strata_allowed", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50, "draft_n": 2, "predicted_per_second": 42.5}, true, StrataDefinition)}},
		{"name": "strata_missing_decode_rate", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(rawValid, true, StrataDefinition)}},
		{"name": "strata_zero_decode_rate", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50, "predicted_per_second": 0}, true, StrataDefinition)}},
		{"name": "omlx_native_rates", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(map[string]any{"cache_n": 2, "prompt_n": 40, "prompt_ms": 0, "predicted_n": 20, "predicted_ms": 0, "prompt_per_second": 200.0, "predicted_per_second": 55.5}, true, OMLXDefinition)}},
		{"name": "omlx_fallback_to_duration", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(map[string]any{"cache_n": 2, "prompt_n": 40, "prompt_ms": 200, "predicted_n": 20, "predicted_ms": 500}, true, OMLXDefinition)}},
		{"name": "omlx_zero_rates_and_counts", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(map[string]any{"cache_n": 2, "prompt_n": 0, "prompt_ms": 200, "predicted_n": 0, "predicted_ms": 500, "prompt_per_second": 0, "predicted_per_second": 0}, true, OMLXDefinition)}},
		{"name": "omlx_zero_prompt_rate", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 200, "predicted_n": 0, "predicted_ms": 500, "prompt_per_second": 0.0}, true, OMLXDefinition)}},
		{"name": "standard_zero_prompt_and_single_pred", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(map[string]any{"cache_n": 10, "prompt_n": 0, "prompt_ms": 100, "predicted_n": 1, "predicted_ms": 100}, true, ServerDefinition)}},
		{"name": "standard_zero_duration", "execution_state": "completed", "engine_build_verified": false, "engine_timings": []any{CaptureTimings(map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 0, "predicted_n": 10, "predicted_ms": 0.0}, true, ServerDefinition)}},
	}

	payload := map[string]any{
		"capture_cases": captureCases,
		"rate_rows":     rateRows,
	}
	payloadBytes, err := canonicaljson.Marshal(payload, canonicaljson.Options{})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	// Re-parse via ParseStrict to exercise json.Number integer paths too.
	parsedPayload, err := canonicaljson.ParseStrict(payloadBytes)
	if err != nil {
		t.Fatalf("parse payload: %v", err)
	}
	pm := parsedPayload.(map[string]any)
	goCapture := map[string]any{}
	for _, rawTC := range pm["capture_cases"].([]any) {
		tc := rawTC.(map[string]any)
		goCapture[tc["name"].(string)] = CaptureTimings(tc["raw"], tc["final"].(bool), tc["definition"].(string))
	}
	goRates := map[string]any{}
	for _, rawRow := range pm["rate_rows"].([]any) {
		row := rawRow.(map[string]any)
		goRates[row["name"].(string)] = EngineRates(row)
	}
	goOut, err := canonicaljson.Marshal(map[string]any{"capture": goCapture, "rates": goRates}, canonicaljson.Options{TrailingNewline: true})
	if err != nil {
		t.Fatalf("marshal go out: %v", err)
	}

	pyScript := `
import json, sys
from inferyard.contracts.engine_timing import capture_timings, engine_rates
from inferyard.contracts.validation import json_bytes

data = json.loads(sys.stdin.read())
cap = {tc["name"]: capture_timings(tc["raw"], final=tc["final"], definition=tc["definition"]) for tc in data["capture_cases"]}
rates = {row["name"]: engine_rates(row) for row in data["rate_rows"]}
sys.stdout.buffer.write(json_bytes({"capture": cap, "rates": rates}))
`
	pyOut := runPython(t, pyScript, payloadBytes)
	if !bytes.Equal(goOut, pyOut) {
		var goPretty, pyPretty bytes.Buffer
		_ = json.Indent(&goPretty, goOut, "", "  ")
		_ = json.Indent(&pyPretty, pyOut, "", "  ")
		t.Fatalf("Go vs Python engine_timing mismatch!\n--- GO ---\n%s\n--- PYTHON ---\n%s", goPretty.String(), pyPretty.String())
	}
}
