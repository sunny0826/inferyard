package engines

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/embedded"
	"inferyard/internal/evidence"
)

const w5LegacyMLXFormalPath = "/retired/uv/tools/inferyard/lib/python3.15/site-packages/inferyard/data/local_engine/mlx_server.py"

type w5LegacyMLXFixture struct {
	candPath    string
	exePath     string
	workDir     string
	modelDir    string
	startupArgs []string
}

func writeW5CanonicalJSON(t *testing.T, dst string, val any) (string, string) {
	t.Helper()
	raw, err := canonicaljson.MarshalCompact(val)
	if err != nil {
		t.Fatalf("marshal %s: %v", dst, err)
	}
	if err := os.WriteFile(dst, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
	return dst, evidence.SHA256Bytes(raw)
}

func w5QuoteTOML(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func w5TOMLArray(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = w5QuoteTOML(s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func buildW5LegacyMLXCandidate(t *testing.T, root string) w5LegacyMLXFixture {
	t.Helper()
	resRoot, err := evidence.ResolvePath(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	workDir := filepath.Join(resRoot, "venv")
	exePath := writeTestFile(t, filepath.Join(workDir, "bin", "python3"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	exeID, err := config.HashFile(context.Background(), exePath, "")
	if err != nil {
		t.Fatalf("hash exe: %v", err)
	}
	modelDir := filepath.Join(resRoot, "mlx-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tplBytes := []byte("{{ messages[0].content }}")
	tplPath := writeTestFile(t, filepath.Join(resRoot, "chat.jinja"), tplBytes, 0o644)
	tplSHA := evidence.SHA256Bytes(tplBytes)

	bundlePath, _ := writeW5CanonicalJSON(t, filepath.Join(resRoot, "bundle.json"), map[string]any{
		"schema_version": 3,
		"bundle_id":      "w5-mlx-acceptance",
		"version":        "fixture-v1",
		"language":       "zh-CN",
		"license_note":   "Synthetic Wave 5 MLX acceptance fixture.",
		"review_records": []any{},
		"task_protocol":  "quality",
		"answer_policy": map[string]any{
			"instruction_newlines":  "crlf_to_lf",
			"strip_line_edges":      true,
			"ignore_empty_lines":    true,
			"unicode_normalization": "none",
			"reasoning":             "separate_channel_excluded_content_unchanged",
		},
		"cases": []any{map[string]any{
			"case_id": "case-01", "category": "instruction",
			"prompt": "Respond with OK.", "reference_answer": "OK",
			"rules": map[string]any{"literal_contains": []any{"OK"}, "literal_forbidden": []any{}, "nonempty_line_count": 1},
		}},
	})

	runtimeDoc := map[string]any{
		"schema_version": int64(3),
		"definition":     config.LocalRuntimeDefinition,
		"installation": map[string]any{
			"schema_version":    int64(3),
			"definition":        config.LocalInstallationDefinition,
			"family":            "mlx-lm",
			"executable":        exePath,
			"working_directory": workDir,
			"runtime_roots":     []any{workDir},
			"environment":       map[string]any{},
		},
		"python": nil,
		"roots": []any{map[string]any{
			"path": exePath,
			"entries": []any{map[string]any{
				"path": filepath.Base(exePath), "sha256": exeID.SHA256, "size": exeID.Size, "symlink": nil,
			}},
		}},
		"unresolved_libraries": []any{},
	}
	rtPath, rtSHA := writeW5CanonicalJSON(t, filepath.Join(resRoot, "runtime.json"), runtimeDoc)

	startupArgs := []string{
		w5LegacyMLXFormalPath, "--model", modelDir, "--max-model-len", "8192", "--host", "127.0.0.1", "--port", "48857",
	}
	candTOML := fmt.Sprintf(`schema_version = 3
definition = "local-engine-config.v1"

[device]
id = "DEV-W5-MLX"
client_position = "same_host_native"

[model]
display_name = "W5 Legacy MLX"
repo = "fixture/mlx"
revision = "v1"
kind = "directory"
local_path = %s
packing = "4bit"
template_path = %s
template_sha256 = %s

[engine]
adapter = "local_openai_v1"
family = "mlx-lm"
backend = "metal"
installation_path = %s
installation_sha256 = %s
startup_args = %s
working_directory = %s
served_model = "w5-mlx"
[engine.environment]

[endpoint]
url = "http://127.0.0.1:48857"
server_pid = 12345
process_start_ticks = 67890

[bundle]
path = %s
version = "fixture-v1"

[generation]
temperature = 0
max_tokens = 256
reasoning_mode = "off"

[conditions]
context_size = 8192
cache_policy = "unknown"
ac_online = true
profile = "balanced"
governor = "unknown"
epp = "unknown"
model_loaded = true
background_load = "idle"

[safety]
interval_seconds = 1.0
check_environment = false

[output]
root = "results"
`,
		w5QuoteTOML(modelDir), w5QuoteTOML(tplPath), w5QuoteTOML(tplSHA),
		w5QuoteTOML(rtPath), w5QuoteTOML(rtSHA), w5TOMLArray(startupArgs), w5QuoteTOML(workDir),
		w5QuoteTOML(bundlePath),
	)
	candPath := filepath.Join(resRoot, "candidate.toml")
	if err := os.WriteFile(candPath, []byte(candTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	return w5LegacyMLXFixture{
		candPath: candPath, exePath: exePath, workDir: workDir, modelDir: modelDir, startupArgs: startupArgs,
	}
}

func TestW5LegacyMLXCandidateAfterPythonRemoval(t *testing.T) {
	if _, err := os.Stat(w5LegacyMLXFormalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("precondition failed: legacy path %s must not exist (err=%v)", w5LegacyMLXFormalPath, err)
	}

	fix := buildW5LegacyMLXCandidate(t, t.TempDir())
	stateDir := filepath.Join(t.TempDir(), "clean-state")

	t.Run("describe_remaps_to_materialized_and_preserves_toml", func(t *testing.T) {
		if _, _, platErr := config.CheckFamilyPlatform("mlx-lm"); platErr != nil {
			t.Skipf("DescribeCandidate for mlx-lm requires darwin/arm64: %v", platErr)
		}
		beforeTOML, err := os.ReadFile(fix.candPath)
		if err != nil {
			t.Fatal(err)
		}
		desc, err := config.DescribeCandidate(context.Background(), fix.candPath, config.DescribeOptions{StateDir: stateDir})
		if err != nil {
			t.Fatalf("DescribeCandidate(legacy mlx): %v", err)
		}
		launch := desc["launch"].(map[string]any)
		argv := launch["argv"].([]any)
		if len(argv) < 2 {
			t.Fatalf("expected argv with script path, got %v", argv)
		}
		remapped, ok := argv[1].(string)
		if !ok || !strings.HasPrefix(remapped, stateDir) || !strings.HasSuffix(filepath.ToSlash(remapped), "/local_engine/mlx_server.py") {
			t.Fatalf("DescribeCandidate did not remap legacy MLX script into stateDir: got %#v (stateDir=%s)", argv[1], stateDir)
		}
		if !isRegularFile(remapped) {
			t.Fatalf("materialized formal mlx_server.py missing on disk: %s", remapped)
		}
		siblingDiag := filepath.Join(filepath.Dir(filepath.Dir(remapped)), "engine_fit", "mlx_server.py")
		if !isRegularFile(siblingDiag) {
			t.Fatalf("sibling diagnostic ../engine_fit/mlx_server.py missing on disk: %s", siblingDiag)
		}
		afterTOML, err := os.ReadFile(fix.candPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(beforeTOML, afterTOML) {
			t.Fatal("legacy candidate.toml bytes were modified by DescribeCandidate")
		}
	})

	t.Run("startup_validation_accepts_materialized_and_rejects_custom", func(t *testing.T) {
		mat, err := embedded.MaterializeMLX(stateDir)
		if err != nil {
			t.Fatalf("MaterializeMLX: %v", err)
		}
		tail := fix.startupArgs[1:]
		base := StartupValidationInput{
			Family:             "mlx-lm",
			ExpectedExecutable: fix.exePath,
			ExpectedCWD:        fix.workDir,
			DeclarationCWD:     fix.workDir,
			StartupArgs:        fix.startupArgs,
			ModelPath:          fix.modelDir,
			ContextSize:        8192,
			Executable:         fix.exePath,
			Argv:               append([]string{fix.exePath, mat.FormalPath}, tail...),
			CWD:                fix.workDir,
			MaterializedMLX:    &mat,
		}
		if err := ValidateLocalStartup(base); err != nil {
			t.Fatalf("ValidateLocalStartup rejected materialized Go mlx_server.py against legacy candidate: %v", err)
		}
		// Also works with nil MaterializedMLX via canonical managed-script remapping.
		withNilMat := base
		withNilMat.MaterializedMLX = nil
		if err := ValidateLocalStartup(withNilMat); err != nil {
			t.Fatalf("ValidateLocalStartup(nil MaterializedMLX) rejected materialized Go mlx_server.py: %v", err)
		}
		// Unrelated custom script path must still be rejected.
		unrelated := base
		unrelated.Argv = append([]string{fix.exePath, "/opt/custom/unrelated_mlx_server.py"}, tail...)
		assertPreflightCode(t, ValidateLocalStartup(unrelated), "local_engine_startup_mismatch")
	})
}

func TestW5FreshEngineFitEnginesMaterializesAndRunsBothHelp(t *testing.T) {
	ctx := context.Background()
	cleanStateDir := filepath.Join(t.TempDir(), "fresh-node-state")
	if _, err := os.Stat(cleanStateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected clean state dir to not exist beforehand, err=%v", err)
	}
	t.Setenv(stateDirEnvVar, cleanStateDir)

	res, err := EngineFitEngines(ctx, "")
	if err != nil {
		t.Fatalf("EngineFitEngines: %v", err)
	}
	if res.ExitCode != 0 || res.Status != "listed" || res.Completeness != "complete" {
		t.Fatalf("unexpected EngineFitEngines result: %+v", res)
	}

	var serverScript string
	for _, raw := range res.Details["engines"].([]any) {
		entry := raw.(map[string]any)
		if entry["id"] == "mlx-lm" {
			serverScript, _ = entry["server_script"].(string)
		}
	}
	if serverScript == "" || !strings.HasPrefix(serverScript, cleanStateDir) || !strings.HasSuffix(filepath.ToSlash(serverScript), "/engine_fit/mlx_server.py") {
		t.Fatalf("unexpected mlx-lm server_script %q (cleanStateDir=%q)", serverScript, cleanStateDir)
	}
	formalScript := filepath.Join(filepath.Dir(filepath.Dir(serverScript)), "local_engine", "mlx_server.py")

	diagWant, formalWant, err := embedded.MLXScriptBytes()
	if err != nil {
		t.Fatalf("embedded.MLXScriptBytes: %v", err)
	}
	if got, err := os.ReadFile(serverScript); err != nil || !bytes.Equal(got, diagWant) {
		t.Fatalf("engine_fit/mlx_server.py unreadable or mismatch: err=%v len=%d want=%d", err, len(got), len(diagWant))
	}
	if got, err := os.ReadFile(formalScript); err != nil || !bytes.Equal(got, formalWant) {
		t.Fatalf("sibling local_engine/mlx_server.py unreadable or mismatch: err=%v len=%d want=%d", err, len(got), len(formalWant))
	}

	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found on PATH")
	}
	for _, script := range []string{serverScript, formalScript} {
		out, runErr := exec.CommandContext(ctx, pyBin, script, "--help").CombinedOutput()
		if runErr != nil {
			t.Fatalf("%s %s --help failed: %v\n%s", pyBin, script, runErr, string(out))
		}
		if !strings.Contains(string(out), "--model") {
			t.Fatalf("%s --help output missing --model:\n%s", script, string(out))
		}
	}
}
