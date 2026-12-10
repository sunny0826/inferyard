package engines

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/embedded"
)

func TestEngineFitEnginesMaterializesAndRunsHelp(t *testing.T) {
	ctx := context.Background()
	stateDir := filepath.Join(t.TempDir(), "node-state")

	res, err := EngineFitEngines(ctx, stateDir)
	if err != nil {
		t.Fatalf("EngineFitEngines error: %v", err)
	}
	if res.ExitCode != 0 || res.Status != "listed" || res.Completeness != "complete" || len(res.Limitations) != 0 {
		t.Fatalf("unexpected execution metadata: %+v", res)
	}
	if res.Details["schema_version"] != 3 ||
		res.Details["definition"] != "engine_fit_capabilities.v1" ||
		res.Details["diagnostic"] != true ||
		res.Details["performance_comparison_qualified"] != false {
		t.Fatalf("unexpected top-level details: %v", res.Details)
	}

	enginesList, ok := res.Details["engines"].([]any)
	if !ok || len(enginesList) != 4 {
		t.Fatalf("expected 4 engine entries, got %T %v", res.Details["engines"], res.Details["engines"])
	}
	wantIDs := []string{"vllm", "llama-cpp", "mlx-lm", "ollama"}
	var serverScript string
	for i, wantID := range wantIDs {
		entry := enginesList[i].(map[string]any)
		if entry["id"] != wantID {
			t.Fatalf("engines[%d].id = %v, want %s", i, entry["id"], wantID)
		}
		if wantID == "mlx-lm" {
			serverScript, _ = entry["server_script"].(string)
		}
		if wantID == "ollama" {
			if entry["idle_source"] != nil || entry["execution"] != "blocked" {
				t.Fatalf("unexpected ollama entry: %v", entry)
			}
			plats, ok := entry["platforms"].([]string)
			if !ok || len(plats) != 0 {
				t.Fatalf("expected empty platforms slice for ollama, got %#v", entry["platforms"])
			}
		}
	}

	if serverScript == "" {
		t.Fatal("mlx-lm server_script is empty")
	}
	if !strings.HasSuffix(filepath.ToSlash(serverScript), "/engine_fit/mlx_server.py") {
		t.Fatalf("unexpected server_script path: %s", serverScript)
	}
	if !isRegularFile(serverScript) {
		t.Fatalf("server_script does not exist on disk: %s", serverScript)
	}

	// Verify BOTH engine_fit/mlx_server.py and sibling local_engine/mlx_server.py exist immediately.
	formalScript := filepath.Join(filepath.Dir(filepath.Dir(serverScript)), "local_engine", "mlx_server.py")
	if !isRegularFile(formalScript) {
		t.Fatalf("sibling formal mlx_server.py does not exist on disk: %s", formalScript)
	}

	diagWant, formalWant, err := embedded.MLXScriptBytes()
	if err != nil {
		t.Fatalf("embedded.MLXScriptBytes: %v", err)
	}
	diagGot, err := os.ReadFile(serverScript)
	if err != nil || string(diagGot) != string(diagWant) {
		t.Fatalf("diagnostic script mismatch: err=%v len=%d want=%d", err, len(diagGot), len(diagWant))
	}
	formalGot, err := os.ReadFile(formalScript)
	if err != nil || string(formalGot) != string(formalWant) {
		t.Fatalf("formal script mismatch: err=%v len=%d want=%d", err, len(formalGot), len(formalWant))
	}

	// Execute materialized script with python3 --help and verify exit 0.
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		pyBin, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("python3/python not found on PATH")
	}
	cmd := exec.CommandContext(ctx, pyBin, serverScript, "--help")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python3 %s --help failed: %v\noutput:\n%s", serverScript, err, string(out))
	}
	if !strings.Contains(string(out), "--model") {
		t.Fatalf("expected --model in --help output, got:\n%s", string(out))
	}
}

func TestEngineFitEnginesDefaultStateDirFromEnv(t *testing.T) {
	customDir := filepath.Join(t.TempDir(), "env-state")
	t.Setenv(stateDirEnvVar, customDir)

	res, err := EngineFitEngines(context.Background(), "")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("EngineFitEngines with env state dir failed: err=%v res=%+v", err, res)
	}
	mlx := res.Details["engines"].([]any)[2].(map[string]any)
	script := mlx["server_script"].(string)
	if !strings.HasPrefix(script, customDir) {
		t.Fatalf("expected script under %s, got %s", customDir, script)
	}
	if !isRegularFile(script) {
		t.Fatalf("materialized script missing: %s", script)
	}
}
