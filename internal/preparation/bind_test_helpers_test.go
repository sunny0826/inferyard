package preparation

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

type bindTestFixture struct {
	root          string
	candidatePath string
	runtimePath   string
	modelPath     string
	templatePath  string
	bundlePath    string
	exePath       string
	workDir       string
	psConfigPath  string
	psConfigSHA   string
}

func bindTestFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func bindTestWriteFile(t *testing.T, p string, data []byte, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
	}
	if err := os.WriteFile(p, data, mode); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func bindTestWriteCanonicalJSON(t *testing.T, p string, doc any) (string, string) {
	t.Helper()
	raw, err := canonicaljson.MarshalCompact(doc)
	if err != nil {
		t.Fatalf("marshal canonical %s: %v", p, err)
	}
	bindTestWriteFile(t, p, raw, 0o644)
	return p, evidence.SHA256Bytes(raw)
}

func bindTestWriteBundle(t *testing.T, dir string) string {
	t.Helper()
	bundle := map[string]any{
		"schema_version": 3,
		"bundle_id":      "bind-fixture",
		"version":        "fixture-v1",
		"language":       "zh-CN",
		"license_note":   "Synthetic bind test cases.",
		"review_records": []any{},
		"task_protocol":  "quality",
		"answer_policy": map[string]any{
			"instruction_newlines":  "crlf_to_lf",
			"strip_line_edges":      true,
			"ignore_empty_lines":    true,
			"unicode_normalization": "none",
			"reasoning":             "separate_channel_excluded_content_unchanged",
		},
		"cases": []any{
			map[string]any{
				"case_id":          "case-01",
				"category":         "instruction",
				"prompt":           "Respond with OK.",
				"reference_answer": "OK",
				"rules": map[string]any{
					"literal_contains":    []any{"OK"},
					"literal_forbidden":   []any{},
					"nonempty_line_count": 1,
				},
			},
		},
	}
	p, _ := bindTestWriteCanonicalJSON(t, filepath.Join(dir, "bundle.json"), bundle)
	return p
}

func bindTestQuoteTOML(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func bindTestTOMLStringArray(items []string) string {
	parts := make([]string, len(items))
	for i, s := range items {
		parts[i] = bindTestQuoteTOML(s)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func bindTestBuildRuntime(t *testing.T, dir, family, exePath, workDir string) (string, string) {
	t.Helper()
	exeResolved, err := evidence.ResolvePathStrict(exePath)
	if err != nil {
		t.Fatalf("resolve exe %s: %v", exePath, err)
	}
	exeID, err := config.HashFile(context.Background(), exeResolved, "")
	if err != nil {
		t.Fatalf("hash exe %s: %v", exeResolved, err)
	}
	runtimeDoc := map[string]any{
		"schema_version": int64(3),
		"definition":     config.LocalRuntimeDefinition,
		"installation": map[string]any{
			"schema_version":    int64(3),
			"definition":        config.LocalInstallationDefinition,
			"family":            family,
			"executable":        exePath,
			"working_directory": workDir,
			"runtime_roots":     []any{workDir},
			"environment":       map[string]any{},
		},
		"python": nil,
		"roots": []any{
			map[string]any{
				"path": exeResolved,
				"entries": []any{
					map[string]any{
						"path":    filepath.Base(exeResolved),
						"sha256":  exeID.SHA256,
						"size":    exeID.Size,
						"symlink": nil,
					},
				},
			},
		},
		"unresolved_libraries": []any{},
	}
	return bindTestWriteCanonicalJSON(t, filepath.Join(dir, "runtime.json"), runtimeDoc)
}

func bindTestBuildLlamaLocalFixture(t *testing.T, root, exePath string, port int, startupArgs []string) bindTestFixture {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	resRoot, err := evidence.ResolvePathStrict(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	workDir := filepath.Join(resRoot, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workDir: %v", err)
	}
	modelPath := bindTestWriteFile(t, filepath.Join(resRoot, "model.gguf"), []byte("GGUF-fake"), 0o644)
	tplBytes := []byte("{{ messages[0].content }}")
	tplPath := bindTestWriteFile(t, filepath.Join(resRoot, "chat.jinja"), tplBytes, 0o644)
	tplSHA := evidence.SHA256Bytes(tplBytes)
	bundlePath := bindTestWriteBundle(t, resRoot)
	rtPath, rtSHA := bindTestBuildRuntime(t, resRoot, "llama-cpp", exePath, workDir)

	resolvedArgs := make([]string, len(startupArgs))
	for i, arg := range startupArgs {
		arg = strings.ReplaceAll(arg, "$MODEL", modelPath)
		arg = strings.ReplaceAll(arg, "$PORT", strconv.Itoa(port))
		resolvedArgs[i] = arg
	}
	candTOML := fmt.Sprintf(`schema_version = 3
definition = "local-engine-config.v1"

[device]
id = "DEV-BIND-1"
client_position = "same_host_native"

[model]
display_name = "Bind Fixture GGUF"
repo = "fixture/gguf"
revision = "v1"
kind = "gguf"
local_path = %s
packing = "Q4_K_M"
template_path = %s
template_sha256 = %s

[engine]
adapter = "local_openai_v1"
family = "llama-cpp"
backend = "cpu"
installation_path = %s
installation_sha256 = %s
startup_args = %s
working_directory = %s
served_model = "fixture-llama"
[engine.environment]
[engine.tuning]
gpu_layers = "99"
prompt_cache = "disabled"

[endpoint]
url = "http://127.0.0.1:%d"
server_pid = 1
process_start_ticks = 1

[bundle]
path = %s
version = "fixture-v1"

[generation]
temperature = 0
max_tokens = 256
reasoning_mode = "off"

[conditions]
context_size = 4096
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
		bindTestQuoteTOML(modelPath), bindTestQuoteTOML(tplPath), bindTestQuoteTOML(tplSHA),
		bindTestQuoteTOML(rtPath), bindTestQuoteTOML(rtSHA), bindTestTOMLStringArray(resolvedArgs),
		bindTestQuoteTOML(workDir), port, bindTestQuoteTOML(bundlePath),
	)
	candPath := bindTestWriteFile(t, filepath.Join(resRoot, "candidate.toml"), []byte(candTOML), 0o644)
	return bindTestFixture{
		root: resRoot, candidatePath: candPath, runtimePath: rtPath,
		modelPath: modelPath, templatePath: tplPath, bundlePath: bundlePath,
		exePath: exePath, workDir: workDir,
	}
}

func bindTestBuildCommunityFixture(t *testing.T, root string, startupArgs []string, initialPort int) bindTestFixture {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	resRoot, err := evidence.ResolvePathStrict(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	modelPath := bindTestWriteFile(t, filepath.Join(resRoot, "model.gguf"), []byte("GGUF-fake"), 0o644)
	tplBytes := []byte("{{ messages[0].content }}")
	tplPath := bindTestWriteFile(t, filepath.Join(resRoot, "chat.jinja"), tplBytes, 0o644)
	tplSHA := evidence.SHA256Bytes(tplBytes)
	exePath := bindTestWriteFile(t, filepath.Join(resRoot, "llama-server"), []byte("#!/bin/sh\n"), 0o755)
	exeSHA := evidence.SHA256Bytes([]byte("#!/bin/sh\n"))
	libPath := bindTestWriteFile(t, filepath.Join(resRoot, "libs.json"), []byte("{}\n"), 0o644)
	bundlePath := bindTestWriteBundle(t, resRoot)

	candTOML := fmt.Sprintf(`schema_version = 3

[device]
id = "LAB-BIND-001"
client_position = "same_host_native"

[model]
display_name = "Community Bind Model"
repo = "fixture/community"
revision = "v1"
local_path = %s
packing = "Q4_K_M"
template_path = %s
template_sha256 = %s

[engine]
adapter = "prism_llama_server_v1"
release = "fixture"
binary_path = %s
binary_sha256 = %s
runtime_library_manifest = %s
startup_args = %s
backend = "cpu"

[endpoint]
url = "http://127.0.0.1:%d"
server_pid = 1
process_start_ticks = 1
api_key_env = "LAB_BIND_TOKEN"

[bundle]
path = %s
version = "fixture-v1"

[generation]
temperature = 0.7
top_p = 0.8
top_k = 20
min_p = 0.0
presence_penalty = 1.5
repeat_penalty = 1.0
seed = 42
seed_support = "unknown"
max_tokens = 256
reasoning_mode = "off"
stop = []

[conditions]
context_size = 4096
threads = 4
threads_batch = 4
slots = 1
cache_policy = "unknown"
ac_online = true
profile = "balanced"
governor = "unknown"
epp = "unknown"
model_loaded = false
background_load = "idle"

[output]
root = "results"
`,
		bindTestQuoteTOML(modelPath), bindTestQuoteTOML(tplPath), bindTestQuoteTOML(tplSHA),
		bindTestQuoteTOML(exePath), bindTestQuoteTOML(exeSHA), bindTestQuoteTOML(libPath),
		bindTestTOMLStringArray(startupArgs), initialPort, bindTestQuoteTOML(bundlePath),
	)
	candPath := bindTestWriteFile(t, filepath.Join(resRoot, "candidate.toml"), []byte(candTOML), 0o644)
	return bindTestFixture{
		root: resRoot, candidatePath: candPath, modelPath: modelPath,
		templatePath: tplPath, bundlePath: bundlePath, exePath: exePath, workDir: resRoot,
	}
}

func bindTestStartHelper(t *testing.T, mode, dir string, args ...string) (*exec.Cmd, io.WriteCloser, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GO_BIND_HELPER_MODE="+mode)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start bind helper (%s): %v", mode, err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("helper (%s) ready: %v", mode, err)
	}
	return cmd, in, strings.TrimSpace(line)
}

func bindTestFindArgValue(args []string, flag string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], flag+"=") {
			return strings.TrimPrefix(args[i], flag+"=")
		}
	}
	return ""
}
