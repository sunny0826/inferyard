package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func pythonConfigCLIArgs(t *testing.T, root string, args ...string) (string, []string) {
	t.Helper()
	cliDir := filepath.Join(root, "cli")
	venvPy := filepath.Join(cliDir, ".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		venvPy = filepath.Join(cliDir, ".venv", "Scripts", "python.exe")
	}
	if st, err := os.Stat(venvPy); err == nil && !st.IsDir() {
		return venvPy, append([]string{"-m", "inferyard"}, args...)
	}
	uvPath, err := exec.LookPath("uv")
	if err != nil {
		t.Skip("neither cli/.venv nor uv available for Python parity check")
	}
	return uvPath, append([]string{"run", "--project", cliDir, "--frozen", "inferyard"}, args...)
}

func runPythonConfigCLI(t *testing.T, root string, env []string, args ...string) (int, []byte, []byte) {
	t.Helper()
	exe, fullArgs := pythonConfigCLIArgs(t, root, args...)
	return runCLI(t, root, env, exe, fullArgs...)
}

func canonicalTempDir(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		return resolved
	}
	return tmp
}

func writeConfigParityBundle(t *testing.T, root, dstDir string) string {
	t.Helper()
	src := filepath.Join(root, "cli", "tests", "fixtures", "contracts", "bundle.valid.json")
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dstDir, "bundle.json")
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dst
}

func writeLegacyCandidateFixture(t *testing.T, root, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeConfigParityBundle(t, root, dir)
	src := filepath.Join(root, "cli", "tests", "fixtures", "config", "valid.toml")
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(raw), `path = "../contracts/bundle.valid.json"`, `path = "bundle.json"`, 1)
	dst := filepath.Join(dir, "legacy.toml")
	if err := os.WriteFile(dst, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return dst
}

func minimalGGUFBytes() []byte {
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(1))
	key, val := "general.architecture", "llama"
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(key)))
	buf.WriteString(key)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(val)))
	buf.WriteString(val)
	return buf.Bytes()
}

func quoteConfigTOML(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func writeLocalLlamaCppCandidateFixture(t *testing.T, root, dir string) (string, string) {
	t.Helper()
	workDir := filepath.Join(dir, "engine")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bundlePath := writeConfigParityBundle(t, root, dir)
	exeName := "llama-server"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	exePath := filepath.Join(workDir, exeName)
	exeContent := []byte("#!/bin/sh\nexit 0\n")
	if err := os.WriteFile(exePath, exeContent, 0o755); err != nil {
		t.Fatal(err)
	}
	modelPath := filepath.Join(dir, "model.gguf")
	if err := os.WriteFile(modelPath, minimalGGUFBytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(dir, "chat.jinja")
	tplBytes := []byte("{{ messages[0].content }}")
	if err := os.WriteFile(tplPath, tplBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	runtimeDoc := map[string]any{
		"schema_version": int64(3),
		"definition":     config.LocalRuntimeDefinition,
		"installation": map[string]any{
			"schema_version":    int64(3),
			"definition":        config.LocalInstallationDefinition,
			"family":            "llama-cpp",
			"executable":        exePath,
			"working_directory": workDir,
			"runtime_roots":     []any{workDir},
			"environment":       map[string]any{},
		},
		"python": nil,
		"roots": []any{map[string]any{
			"path": exePath,
			"entries": []any{map[string]any{
				"path": filepath.Base(exePath), "sha256": evidence.SHA256Bytes(exeContent),
				"size": int64(len(exeContent)), "symlink": nil,
			}},
		}},
		"unresolved_libraries": []any{},
	}
	rtRaw, err := canonicaljson.MarshalCompact(runtimeDoc)
	if err != nil {
		t.Fatal(err)
	}
	rtPath := filepath.Join(dir, "runtime.json")
	if err := os.WriteFile(rtPath, rtRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	startupArgs := []string{"-m", modelPath, "-c", "4096", "-ngl", "99", "--host", "127.0.0.1", "--port", "48857"}
	quotedArgs := make([]string, len(startupArgs))
	for i, a := range startupArgs {
		quotedArgs[i] = quoteConfigTOML(a)
	}
	tomlText := fmt.Sprintf(`schema_version = 3
definition = "local-engine-config.v1"
[device]
id = "DEV-CLI-PARITY-1"
client_position = "same_host_native"
[model]
display_name = "CLI Parity Local GGUF"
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
startup_args = [%s]
working_directory = %s
served_model = "fixture-llama"
[engine.environment]
[engine.tuning]
gpu_layers = "99"
prompt_cache = "disabled"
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
		quoteConfigTOML(modelPath), quoteConfigTOML(tplPath), quoteConfigTOML(evidence.SHA256Bytes(tplBytes)),
		quoteConfigTOML(rtPath), quoteConfigTOML(evidence.SHA256Bytes(rtRaw)),
		strings.Join(quotedArgs, ", "), quoteConfigTOML(workDir), quoteConfigTOML(bundlePath),
	)
	candPath := filepath.Join(dir, "candidate.toml")
	if err := os.WriteFile(candPath, []byte(tomlText), 0o600); err != nil {
		t.Fatal(err)
	}
	return candPath, tplPath
}

func assertConfigCLIEnvelopeParity(t *testing.T, root string, env []string, goBin string, wantCode int, args ...string) {
	t.Helper()
	goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
	pyCode, pyOut, pyErr := runPythonConfigCLI(t, root, env, args...)
	if goCode != wantCode || pyCode != wantCode {
		t.Fatalf("%v exit codes: go=%d (stderr=%s) py=%d (stderr=%s) want=%d",
			args, goCode, goErr, pyCode, pyErr, wantCode)
	}
	if goCanon, pyCanon := canonicalizeJSON(t, "go", goOut), canonicalizeJSON(t, "py", pyOut); goCanon != pyCanon {
		t.Errorf("%v canonical JSON mismatch:\nGO: %s\nPY: %s", args, goCanon, pyCanon)
	}
}

func TestW1b2aConfigCLICrossLanguageParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := os.Environ()
	tmp := canonicalTempDir(t)

	// 1. Subcommand dispatch, unknown subcommand, missing required flag, and --help / -h.
	t.Run("dispatch_and_help", func(t *testing.T) {
		for _, badArgs := range [][]string{
			{"config"},
			{"config", "unknown"},
			{"config", "describe"},
			{"config", "describe", "--", "--help"},
		} {
			goCode, goOut, goErr := runCLI(t, root, env, goBin, badArgs...)
			pyCode, _, pyErr := runPythonConfigCLI(t, root, env, badArgs...)
			if goCode != 2 || pyCode != 2 {
				t.Fatalf("%v codes: go=%d (%s) py=%d (%s), want 2", badArgs, goCode, goErr, pyCode, pyErr)
			}
			var doc struct {
				Status      string   `json:"status"`
				Limitations []string `json:"limitations"`
			}
			if err := json.Unmarshal(goOut, &doc); err != nil {
				t.Fatalf("%v invalid go JSON: %v\n%s", badArgs, err, goOut)
			}
			if doc.Status != "blocked" || len(doc.Limitations) != 1 || doc.Limitations[0] != "invalid_input" {
				t.Errorf("%v unexpected go envelope: %s", badArgs, goOut)
			}
		}
		for _, helpArgs := range [][]string{
			{"config", "--help"},
			{"config", "-h"},
			{"config", "describe", "--help"},
			{"config", "describe", "-h"},
			{"config", "describe", "--candidate", "x", "--help"},
			{"config", "describe", "--candidate", "x", "-h"},
		} {
			goCode, goOut, goErr := runCLI(t, root, env, goBin, helpArgs...)
			pyCode, _, pyErr := runPythonConfigCLI(t, root, env, helpArgs...)
			if goCode != 0 || pyCode != 0 {
				t.Errorf("%v help codes: go=%d (%s) py=%d (%s), want 0", helpArgs, goCode, goErr, pyCode, pyErr)
			}
			if strings.TrimSpace(string(goOut)) == "" {
				t.Errorf("%v expected usage text on stdout", helpArgs)
			}
		}
	})

	// 2. Valid legacy TOML (+ symlink preserving link path before loader resolve).
	t.Run("describe_valid_legacy_toml", func(t *testing.T) {
		legacyPath := writeLegacyCandidateFixture(t, root, filepath.Join(tmp, "legacy"))
		assertConfigCLIEnvelopeParity(t, root, env, goBin, 0, "config", "describe", "--candidate", legacyPath)
		linkPath := filepath.Join(tmp, "legacy-link.toml")
		if err := os.Symlink(legacyPath, linkPath); err == nil {
			assertConfigCLIEnvelopeParity(t, root, env, goBin, 0, "config", "describe", "--candidate", linkPath)
		}
	})

	// 3. Valid local llama-cpp TOML + tampered template PreflightError parity.
	t.Run("describe_valid_local_llama_cpp_and_preflight_error", func(t *testing.T) {
		candPath, tplPath := writeLocalLlamaCppCandidateFixture(t, root, filepath.Join(tmp, "local-llama"))
		assertConfigCLIEnvelopeParity(t, root, env, goBin, 0, "config", "describe", "--candidate", candPath)
		if err := os.WriteFile(tplPath, []byte("tampered template"), 0o600); err != nil {
			t.Fatal(err)
		}
		assertConfigCLIEnvelopeParity(t, root, env, goBin, 2, "config", "describe", "--candidate", candPath)
	})

	// 4. Nonexistent path & directory path -> exit 4 io_error parity.
	t.Run("describe_nonexistent_and_directory", func(t *testing.T) {
		assertConfigCLIEnvelopeParity(t, root, env, goBin, 4, "config", "describe", "--candidate", filepath.Join(tmp, "does-not-exist.toml"))
		assertConfigCLIEnvelopeParity(t, root, env, goBin, 4, "config", "describe", "--candidate", tmp)
	})

	// 5. Invalid endpoint (ContractError) & unsupported schema_version (UnsupportedFormatError) parity.
	t.Run("describe_invalid_endpoint_and_unsupported_format", func(t *testing.T) {
		baseDir := filepath.Join(tmp, "mutated")
		validPath := writeLegacyCandidateFixture(t, root, baseDir)
		raw, err := os.ReadFile(validPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			file, oldStr, newStr string
		}{
			{"bad-endpoint.toml", "http://127.0.0.1:8080", "https://example.com:8080"},
			{"bad-version.toml", "schema_version = 3", "schema_version = 2"},
		} {
			p := filepath.Join(baseDir, tc.file)
			if err := os.WriteFile(p, []byte(strings.Replace(string(raw), tc.oldStr, tc.newStr, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			assertConfigCLIEnvelopeParity(t, root, env, goBin, 2, "config", "describe", "--candidate", p)
		}
	})
}

func captureStdoutStderr(t *testing.T, fn func() int) (int, []byte, []byte) {
	t.Helper()
	origOut, origErr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = outW, errW
	code := fn()
	_ = outW.Close()
	_ = errW.Close()
	os.Stdout, os.Stderr = origOut, origErr
	stdoutBytes, _ := io.ReadAll(outR)
	stderrBytes, _ := io.ReadAll(errR)
	_ = outR.Close()
	_ = errR.Close()
	return code, stdoutBytes, stderrBytes
}

func TestW1b2aHandleConfigErrorMappings(t *testing.T) {
	cases := []struct {
		name           string
		err            error
		wantCode       int
		wantStatus     string
		wantLimitation string
		wantNilDetails bool
	}{
		{"prep_default", &config.PreparationError{Reason: "local_engine_installation_required"}, 2, "blocked", "local_engine_installation_required", true},
		{"prep_code_4", &config.PreparationError{Code: 4, Reason: "serialization_mismatch"}, 4, "error", "serialization_mismatch", true},
		{"prep_code_130", &config.PreparationError{Code: 130, Reason: "cancelled"}, 130, "interrupted", "cancelled", true},
		{"preflight_unsafe", &evidence.PreflightError{Code: "bad code with spaces"}, 2, "blocked", "preflight_blocked", true},
		{"evidence_err", evidence.NewEvidenceError("invalid_json_evidence"), 4, "error", "invalid_json_evidence", true},
		{"unsupported_labels", &evidence.UnsupportedFormatError{Artifact: "config.origin", SavedVersion: "migrated", SupportedLabels: []string{"measured"}}, 2, "blocked", "unsupported_format", false},
		{"ctx_canceled", context.Canceled, 130, "interrupted", "cancelled", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, _ := captureStdoutStderr(t, func() int { return handleConfigError("config describe", tc.err) })
			if code != tc.wantCode {
				t.Fatalf("code=%d, want %d (out=%s)", code, tc.wantCode, out)
			}
			var doc struct {
				Command      string   `json:"command"`
				Status       string   `json:"status"`
				Completeness string   `json:"completeness"`
				Limitations  []string `json:"limitations"`
				Details      any      `json:"details"`
			}
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatalf("invalid json: %v\n%s", err, out)
			}
			if doc.Command != "config describe" || doc.Status != tc.wantStatus || doc.Completeness != "incomplete" ||
				len(doc.Limitations) != 1 || doc.Limitations[0] != tc.wantLimitation || (doc.Details == nil) != tc.wantNilDetails {
				t.Errorf("unexpected envelope: %s", out)
			}
		})
	}
}
