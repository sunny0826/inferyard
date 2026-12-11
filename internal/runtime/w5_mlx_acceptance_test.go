package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/embedded"
	"inferyard/internal/engines"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

const w5RetiredMLXScript = "/retired/uv/tools/inferyard/lib/python3.15/site-packages/inferyard/data/local_engine/mlx_server.py"

func w5WriteCanonicalJSON(t *testing.T, dst string, val any) (string, string) {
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

func w5TOMLStrings(items []string) string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = w5QuoteTOML(s)
	}
	return "[" + strings.Join(out, ", ") + "]"
}

func TestW5StaticPreflightLegacyMLXCandidateWithMaterializedScript(t *testing.T) {
	if _, _, err := config.CheckFamilyPlatform("mlx-lm"); err != nil {
		t.Skipf("mlx-lm StaticPreflight requires darwin/arm64: %v", err)
	}
	if _, err := os.Stat(w5RetiredMLXScript); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("precondition failed: retired script %s must not exist (err=%v)", w5RetiredMLXScript, err)
	}

	ctx := context.Background()
	root, err := evidence.ResolvePath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(root, "venv")
	exePath, exeSHA := writeTempRegularFile(t, workDir, filepath.Join("bin", "python3"), "#!/bin/sh\nexit 0\n")
	modelDir := filepath.Join(root, "mlx-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tplPath, tplSHA := writeTempRegularFile(t, root, "chat.jinja", "{{ messages[0].content }}")

	bundlePath, _ := w5WriteCanonicalJSON(t, filepath.Join(root, "bundle.json"), map[string]any{
		"schema_version": 3,
		"bundle_id":      "w5-mlx-preflight",
		"version":        "fixture-v1",
		"language":       "zh-CN",
		"license_note":   "Synthetic Wave 5 MLX StaticPreflight fixture.",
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

	runtimeDoc, _, err := config.FreezeInstallation(ctx, map[string]any{
		"schema_version":    int64(3),
		"definition":        config.LocalInstallationDefinition,
		"family":            "mlx-lm",
		"executable":        exePath,
		"working_directory": workDir,
		"environment":       map[string]any{},
	})
	if err != nil {
		t.Fatalf("FreezeInstallation(mlx-lm): %v", err)
	}
	instPath, instSHA := w5WriteCanonicalJSON(t, filepath.Join(root, "installation.json"), runtimeDoc)

	const (
		pid        = 6161
		startTicks = int64(990001)
		port       = 48857
	)
	legacyArgs := []string{
		w5RetiredMLXScript, "--model", modelDir, "--max-model-len", "8192", "--host", "127.0.0.1", "--port", "48857",
	}
	dev, ino, _ := platforms.FileDeviceInode(modelDir)
	listenerSrc, listenerID := formatLocalListenerIdentity("Darwin", "mlx-lm", "127.0.0.1", port, pid, "tcp://127.0.0.1:48857/pid:6161")
	bindingDoc := map[string]any{
		"schema_version":      int64(3),
		"definition":          "local-engine-binding.v1",
		"installation_sha256": instSHA,
		"service": map[string]any{
			"pid": int64(pid), "start_ticks": startTicks,
			"origin": "http://127.0.0.1:48857", "address": "127.0.0.1", "port": int64(port),
			"executable_sha256": exeSHA,
			"argv_sha256":       engines.CanonicalArgvSHA256(append([]string{exePath}, legacyArgs...)),
			"cwd_sha256":        engines.CanonicalPathSHA256(workDir),
			"listener_inode":    nil, "listener_identity": listenerID, "listener_source": listenerSrc,
			"model_binding": map[string]any{
				"engine": "mlx-lm", "path": modelDir,
				"device": int64(dev), "inode": int64(ino), "source": "verified_startup_directory_identity",
			},
			"workers": []any{},
		},
	}
	bindPath, bindSHA := w5WriteCanonicalJSON(t, filepath.Join(root, "binding.json"), bindingDoc)

	outDir := filepath.Join(root, "results")
	candTOML := fmt.Sprintf(`schema_version = 3
definition = "local-engine-config.v1"

[device]
id = "DEV-W5-PREFLIGHT"
client_position = "same_host_native"

[model]
display_name = "W5 Legacy MLX Preflight"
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
served_model = "w5-mlx-preflight"
[engine.environment]

[endpoint]
url = "http://127.0.0.1:48857"
server_pid = %d
process_start_ticks = %d
binding_path = %s
binding_sha256 = %s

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
allow_unknown_environment = true

[safety]
interval_seconds = 1.0
check_environment = false

[output]
root = %s
`,
		w5QuoteTOML(modelDir), w5QuoteTOML(tplPath), w5QuoteTOML(tplSHA),
		w5QuoteTOML(instPath), w5QuoteTOML(instSHA), w5TOMLStrings(legacyArgs), w5QuoteTOML(workDir),
		pid, startTicks, w5QuoteTOML(bindPath), w5QuoteTOML(bindSHA),
		w5QuoteTOML(bundlePath), w5QuoteTOML(outDir),
	)
	candPath := filepath.Join(root, "candidate.toml")
	if err := os.WriteFile(candPath, []byte(candTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeTOML, err := os.ReadFile(candPath)
	if err != nil {
		t.Fatal(err)
	}

	// Materialize embedded Go MLX scripts and confirm DescribeCandidate resolves FormalPath.
	stateDir := filepath.Join(t.TempDir(), "node-state")
	mat, err := embedded.MaterializeMLX(stateDir)
	if err != nil {
		t.Fatalf("MaterializeMLX: %v", err)
	}
	desc, err := config.DescribeCandidate(ctx, candPath, config.DescribeOptions{StateDir: stateDir})
	if err != nil {
		t.Fatalf("DescribeCandidate: %v", err)
	}
	descArgv := desc["launch"].(map[string]any)["argv"].([]any)
	if descArgv[1] != mat.FormalPath {
		t.Fatalf("DescribeCandidate argv[1] = %v, want materialized %s", descArgv[1], mat.FormalPath)
	}

	loaded, err := config.LoadConfigWithBundle(candPath)
	if err != nil {
		t.Fatalf("LoadConfigWithBundle: %v", err)
	}
	liveArgv := append([]string{exePath, mat.FormalPath}, legacyArgs[1:]...)
	var observedScript string
	opts := PreflightOptions{
		Bundle:          loaded.Bundle,
		MaterializedMLX: &mat,
		PlatformSystem:  "Darwin",
		InspectLiveProcess: func(gotPID int) (platforms.LiveProcessSnapshot, error) {
			observedScript = liveArgv[1]
			return platforms.LiveProcessSnapshot{
				PID: gotPID, StartTicks: startTicks, Executable: exePath,
				Argv: liveArgv, CWD: workDir, SameUser: true,
			}, nil
		},
		VerifyListener: func(host string, p, rootPID int, _ bool) (int, string, error) {
			return rootPID, fmt.Sprintf("tcp://%s:%d/pid:%d", host, p, rootPID), nil
		},
		ObserveWorkers: func(int) ([]map[string]any, error) { return []map[string]any{}, nil },
		EnvironmentFn: func(context.Context, map[string]any) (map[string]any, error) {
			return map[string]any{
				"platform": "Darwin", "ac_online": true, "profile": "balanced",
				"governor": "unknown", "epp": "unknown",
				"mem_available_bytes": int64(32 << 30),
			}, nil
		},
		BackendGPUFn: func(context.Context, string, string) (map[string]any, error) {
			return map[string]any{"metal_device": "Apple Silicon"}, nil
		},
		DiskFreeFn: func(string) (int64, error) { return 32 << 30, nil },
	}

	res, err := StaticPreflight(ctx, loaded.Config, opts)
	if err != nil {
		t.Fatalf("StaticPreflight(legacy MLX candidate + materialized script) failed: %v", err)
	}
	if res.Identity["verification"] != "verified" {
		t.Fatalf("StaticPreflight verification = %v, want verified", res.Identity["verification"])
	}
	if observedScript != mat.FormalPath {
		t.Fatalf("observed live script = %q, want %q", observedScript, mat.FormalPath)
	}
	if res.LocalEngine == nil || res.Process["argv_sha256"] != engines.CanonicalArgvSHA256(append([]string{exePath}, legacyArgs...)) {
		t.Fatalf("unexpected LocalEngine/Process preflight output: local=%v proc=%v", res.LocalEngine != nil, res.Process)
	}
	mb := res.Process["model_binding"].(map[string]any)
	if mb["source"] != "verified_startup_directory_identity" || mb["path"] != modelDir {
		t.Fatalf("unexpected model_binding: %+v", mb)
	}

	// Unrelated custom script in live argv must still be rejected.
	badOpts := opts
	badOpts.InspectLiveProcess = func(gotPID int) (platforms.LiveProcessSnapshot, error) {
		return platforms.LiveProcessSnapshot{
			PID: gotPID, StartTicks: startTicks, Executable: exePath,
			Argv: append([]string{exePath, "/opt/custom/unrelated_mlx_server.py"}, legacyArgs[1:]...),
			CWD:  workDir, SameUser: true,
		}, nil
	}
	_, badErr := StaticPreflight(ctx, loaded.Config, badOpts)
	assertPreflightCode(t, badErr, "local_engine_startup_mismatch")

	// Legacy candidate.toml on disk must remain byte-for-byte unmodified.
	afterTOML, err := os.ReadFile(candPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeTOML, afterTOML) {
		t.Fatal("legacy candidate.toml on disk was modified by StaticPreflight")
	}
}
