package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func TestW2bEngineCheckCLIParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	// 1. Mutually exclusive / missing flags -> exit 2 + engine_check.schema.json valid.
	for _, bad := range [][]string{
		{"engine", "check"},
		{"engine", "check", "--engine", "/a", "--installation", "/b"},
		{"engine", "check", "--engine", "/a", "--runtime-receipt", "/b", "--installation", "/c"},
		{"engine", "check", "--unknown-flag"},
	} {
		gCode, gOut, _ := runCLI(t, root, env, goBin, bad...)
		pCode, _, _ := runW2bPythonCLI(t, root, env, bad...)
		if gCode != 2 || pCode != 2 {
			t.Errorf("%v codes: go=%d py=%d want 2", bad, gCode, pCode)
		}
		assertW2bEngineCheckSchema(t, strings.Join(bad, " "), gOut)
	}

	// 2. --installation valid, missing, and invalid (secret env ContractError).
	exeName := "llama-server"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	exePath := filepath.Join(tmp, "inst-bin", exeName)
	_ = os.MkdirAll(filepath.Dir(exePath), 0o755)
	_ = os.WriteFile(exePath, []byte("#!/bin/sh\nexit 0\n"), 0o755)

	validInst := filepath.Join(tmp, "valid-inst.json")
	if c, _, e := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath, "--out", validInst,
	); c != 0 {
		t.Fatalf("prepare valid inst failed: exit=%d %s", c, e)
	}
	secretInst := filepath.Join(tmp, "secret-inst.json")
	secretRaw, _ := json.Marshal(map[string]any{
		"schema_version": 3, "definition": "local-engine-installation.v1", "family": "llama-cpp",
		"executable": exePath, "working_directory": filepath.Dir(exePath),
		"runtime_roots": []string{filepath.Dir(exePath)},
		"environment":   map[string]any{"OPENAI_API_KEY": "sk-secret99999999"},
	})
	_ = os.WriteFile(secretInst, secretRaw, 0o600)

	instCases := []struct {
		name     string
		path     string
		wantCode int
	}{
		{"valid_installation", validInst, 0},
		{"missing_installation", filepath.Join(tmp, "absent.json"), 0},
		{"secret_env_installation", secretInst, 2},
	}
	for _, tc := range instCases {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"engine", "check", "--installation", tc.path}
			gCode, gOut, gErr := runCLI(t, root, env, goBin, args...)
			pCode, pOut, pErr := runW2bPythonCLI(t, root, env, args...)
			if gCode != tc.wantCode || pCode != tc.wantCode {
				t.Fatalf("codes: go=%d (%s) py=%d (%s) want=%d", gCode, gErr, pCode, pErr, tc.wantCode)
			}
			assertW2bEngineCheckSchema(t, tc.name, gOut)
			if canonicalizeJSON(t, "go "+tc.name, gOut) != canonicalizeJSON(t, "py "+tc.name, pOut) {
				t.Errorf("%s mismatch:\nGO: %s\nPY: %s", tc.name, gOut, pOut)
			}
		})
	}

	// 3. Darwin arm64 --engine valid / ineligible / missing / failing subprocess.
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return
	}
	validDir := filepath.Join(tmp, "darwin-ok")
	_ = os.MkdirAll(validDir, 0o755)
	validEng := filepath.Join(validDir, "llama-server")
	_ = os.WriteFile(validEng, []byte("#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n"), 0o755)
	_ = os.WriteFile(filepath.Join(validDir, "libggml-metal.dylib"), []byte("dylib"), 0o644)

	noLibDir := filepath.Join(tmp, "darwin-nolib")
	_ = os.MkdirAll(noLibDir, 0o755)
	noLibEng := filepath.Join(noLibDir, "llama-server")
	_ = os.WriteFile(noLibEng, []byte("#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n"), 0o755)

	failDir := filepath.Join(tmp, "darwin-fail")
	_ = os.MkdirAll(failDir, 0o755)
	failEng := filepath.Join(failDir, "llama-server")
	_ = os.WriteFile(failEng, []byte("#!/bin/sh\necho 'err --token=sk-secret12345678' >&2\nexit 42\n"), 0o755)
	_ = os.WriteFile(filepath.Join(failDir, "libllama.dylib"), []byte("dylib"), 0o644)

	darwinCases := []struct {
		name       string
		path       string
		wantCode   int
		wantStderr string
	}{
		{"darwin_valid_engine", validEng, 0, ""},
		{"darwin_ineligible_engine", noLibEng, 0, "engine ineligible: invalid_library_manifest"},
		{"darwin_missing_engine", filepath.Join(tmp, "missing-llama"), 2, "engine check failed: invalid_input"},
		{"darwin_failing_engine", failEng, 4, "engine check failed: engine_version_query_failed"},
	}
	for _, tc := range darwinCases {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"engine", "check", "--engine", tc.path}
			gCode, gOut, gErr := runCLI(t, root, env, goBin, args...)
			pCode, pOut, pErr := runW2bPythonCLI(t, root, env, args...)
			if gCode != tc.wantCode || pCode != tc.wantCode {
				t.Fatalf("codes: go=%d (%s) py=%d (%s) want=%d", gCode, gErr, pCode, pErr, tc.wantCode)
			}
			assertW2bEngineCheckSchema(t, tc.name, gOut)
			if canonicalizeJSON(t, "go "+tc.name, gOut) != canonicalizeJSON(t, "py "+tc.name, pOut) {
				t.Errorf("%s mismatch:\nGO: %s\nPY: %s", tc.name, gOut, pOut)
			}
			if tc.wantStderr != "" && !strings.Contains(string(gErr), tc.wantStderr) {
				t.Errorf("%s stderr=%q want substring %q", tc.name, gErr, tc.wantStderr)
			}
		})
	}
}

func TestW2bEngineFitEnginesCLIParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	stateDir := filepath.Join(canonicalTempDir(t), "node-state")
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":      "1",
		"INFERYARD_NODE_STATE_DIR": stateDir,
	})

	goCode, goOut, goErr := runCLI(t, root, env, goBin, "engine-fit", "engines")
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, "engine-fit", "engines")
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("engine-fit engines codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
	}

	goVal, err := canonicaljson.ParseStrict(goOut)
	if err != nil {
		t.Fatalf("go parse: %v\n%s", err, goOut)
	}
	pyVal, err := canonicaljson.ParseStrict(pyOut)
	if err != nil {
		t.Fatalf("py parse: %v\n%s", err, pyOut)
	}
	goDoc := goVal.(map[string]any)
	pyDoc := pyVal.(map[string]any)
	goMLX := goDoc["details"].(map[string]any)["engines"].([]any)[2].(map[string]any)
	pyMLX := pyDoc["details"].(map[string]any)["engines"].([]any)[2].(map[string]any)
	goScript := goMLX["server_script"].(string)
	pyScript := pyMLX["server_script"].(string)

	if !strings.HasPrefix(goScript, stateDir) {
		t.Errorf("go server_script %q not materialized under %q", goScript, stateDir)
	}
	goScriptRaw, err := os.ReadFile(goScript)
	if err != nil {
		t.Fatalf("read go materialized server_script %q: %v", goScript, err)
	}
	pyScriptRaw, err := os.ReadFile(pyScript)
	if err != nil {
		t.Fatalf("read py server_script %q: %v", pyScript, err)
	}
	if !bytes.Equal(goScriptRaw, pyScriptRaw) {
		t.Errorf("materialized mlx_server.py bytes differ from Python asset")
	}
	// Verify sibling local_engine/mlx_server.py was materialized alongside diagnostic script.
	formalScript := filepath.Join(filepath.Dir(filepath.Dir(goScript)), "local_engine", "mlx_server.py")
	if st, err := os.Stat(formalScript); err != nil || st.IsDir() {
		t.Errorf("expected formal MLX script materialized at %q: err=%v", formalScript, err)
	}

	// Verify server_script runs --help with exit 0.
	pyExe, ok := w2bPythonExe(t, root)
	if !ok {
		pyExe = "python3"
	}
	helpCode, helpOut, helpErr := runCLI(t, root, env, pyExe, goScript, "--help")
	if helpCode != 0 || strings.TrimSpace(string(helpOut)) == "" {
		t.Errorf("server_script --help failed: code=%d stdout=%q stderr=%q", helpCode, helpOut, helpErr)
	}

	// Normalized payload parity.
	goMLX["server_script"] = "<SCRIPT>"
	pyMLX["server_script"] = "<SCRIPT>"
	goNorm, _ := canonicaljson.MarshalCompact(goDoc)
	pyNorm, _ := canonicaljson.MarshalCompact(pyDoc)
	if !bytes.Equal(goNorm, pyNorm) {
		t.Errorf("engine-fit engines canonical mismatch:\nGO: %s\nPY: %s", goNorm, pyNorm)
	}
}
