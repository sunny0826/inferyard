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

func TestW2bEngineCheckCLI(t *testing.T) {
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
		if gCode != 2 {
			t.Errorf("%v exit=%d want 2", bad, gCode)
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
		name         string
		path         string
		wantCode     int
		wantEligible bool
		checkElig    bool
	}{
		{"valid_installation", validInst, 0, true, true},
		{"missing_installation", filepath.Join(tmp, "absent.json"), 0, false, true},
		{"secret_env_installation", secretInst, 2, false, false},
	}
	for _, tc := range instCases {
		t.Run(tc.name, func(t *testing.T) {
			gCode, gOut, gErr := runCLI(t, root, env, goBin, "engine", "check", "--installation", tc.path)
			if gCode != tc.wantCode {
				t.Fatalf("exit=%d want %d (stderr=%s out=%s)", gCode, tc.wantCode, gErr, gOut)
			}
			assertW2bEngineCheckSchema(t, tc.name, gOut)
			if strings.Contains(string(gOut)+string(gErr), "sk-secret99999999") {
				t.Errorf("%s leaked secret in output", tc.name)
			}
			doc := decodeJSONMap(t, tc.name, gOut)
			if tc.checkElig {
				det, _ := doc["details"].(map[string]any)
				if det["eligible"] != tc.wantEligible {
					t.Errorf("%s eligible=%v want %v (out=%s)", tc.name, det["eligible"], tc.wantEligible, gOut)
				}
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
			gCode, gOut, gErr := runCLI(t, root, env, goBin, "engine", "check", "--engine", tc.path)
			if gCode != tc.wantCode {
				t.Fatalf("exit=%d want %d (stderr=%s out=%s)", gCode, tc.wantCode, gErr, gOut)
			}
			assertW2bEngineCheckSchema(t, tc.name, gOut)
			if strings.Contains(string(gOut)+string(gErr), "sk-secret12345678") {
				t.Errorf("%s leaked secret token", tc.name)
			}
			if tc.wantStderr != "" && !strings.Contains(string(gErr), tc.wantStderr) {
				t.Errorf("%s stderr=%q want substring %q", tc.name, gErr, tc.wantStderr)
			}
		})
	}
}

func TestW2bEngineFitEnginesCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	stateDir := filepath.Join(canonicalTempDir(t), "node-state")
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":      "1",
		"INFERYARD_NODE_STATE_DIR": stateDir,
	})

	goCode, goOut, goErr := runCLI(t, root, env, goBin, "engine-fit", "engines")
	if goCode != 0 {
		t.Fatalf("engine-fit engines exit=%d (%s)", goCode, goErr)
	}

	goVal, err := canonicaljson.ParseStrict(goOut)
	if err != nil {
		t.Fatalf("go parse: %v\n%s", err, goOut)
	}
	goDoc := goVal.(map[string]any)
	if goDoc["command"] != "engine-fit engines" || goDoc["status"] != "listed" {
		t.Fatalf("unexpected envelope: %s", goOut)
	}
	enginesList := goDoc["details"].(map[string]any)["engines"].([]any)
	if len(enginesList) < 3 {
		t.Fatalf("expected >=3 engines, got %d: %s", len(enginesList), goOut)
	}
	goMLX := enginesList[2].(map[string]any)
	if goMLX["id"] != "mlx-lm" {
		t.Fatalf("expected engines[2].id=mlx-lm, got %+v", goMLX)
	}
	goScript := goMLX["server_script"].(string)
	if !strings.HasPrefix(goScript, stateDir) {
		t.Errorf("go server_script %q not materialized under %q", goScript, stateDir)
	}
	goScriptRaw, err := os.ReadFile(goScript)
	if err != nil {
		t.Fatalf("read materialized server_script %q: %v", goScript, err)
	}
	srcDiagRaw, err := os.ReadFile(filepath.Join(root, "internal", "embedded", "data", "engine_fit", "mlx_server.py"))
	if err != nil {
		t.Fatalf("read embedded engine_fit/mlx_server.py: %v", err)
	}
	if !bytes.Equal(goScriptRaw, srcDiagRaw) {
		t.Errorf("materialized engine_fit/mlx_server.py bytes differ from embedded source")
	}
	// Verify sibling local_engine/mlx_server.py was materialized alongside diagnostic script.
	formalScript := filepath.Join(filepath.Dir(filepath.Dir(goScript)), "local_engine", "mlx_server.py")
	formalRaw, err := os.ReadFile(formalScript)
	if err != nil {
		t.Fatalf("expected formal MLX script materialized at %q: err=%v", formalScript, err)
	}
	srcFormalRaw, err := os.ReadFile(filepath.Join(root, "internal", "embedded", "data", "local_engine", "mlx_server.py"))
	if err != nil {
		t.Fatalf("read embedded local_engine/mlx_server.py: %v", err)
	}
	if !bytes.Equal(formalRaw, srcFormalRaw) {
		t.Errorf("materialized local_engine/mlx_server.py bytes differ from embedded source")
	}
}
