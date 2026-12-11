package engines

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/embedded"
)

func TestEngineDetectAllFamiliesContract(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	cwd := filepath.Join(tmp, "cwd")
	_ = os.MkdirAll(home, 0o755)
	_ = os.MkdirAll(cwd, 0o755)

	llama := writeTestFile(t, filepath.Join(tmp, "bin", "llama-server"), []byte("bin"), 0o755)
	mlxVenv := filepath.Join(tmp, "mlx-env")
	makeTestVenv(t, mlxVenv, "mlx-lm")
	vllmVenv := filepath.Join(home, ".venvs", "vllm-env")
	makeTestVenv(t, vllmVenv, "vllm")
	omlxVenv := filepath.Join(tmp, "omlx-env")
	makeTestVenv(t, omlxVenv, "omlx")
	_ = writeTestFile(t, filepath.Join(home, ".omlx", "bin", "omlx"), []byte("#!/bin/sh\n"), 0o755)
	polyRoot := filepath.Join(tmp, "polystrata-main")
	makeTestPolystrataLayout(t, polyRoot)
	strataRoot := filepath.Join(tmp, "strata-v0.2.26")
	makeTestStrataLayout(t, strataRoot)

	extras := []string{llama, mlxVenv, omlxVenv, polyRoot, strataRoot}
	sys, _ := currentPlatform()
	goRes, err := detectLocalEngines(context.Background(), extras, detectEnv{
		home:     home,
		cwd:      cwd,
		system:   sys,
		getenv:   func(string) string { return "" },
		lookPath: func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("detectLocalEngines: %v", err)
	}
	raw, err := canonicaljson.MarshalCompact(goRes)
	if err != nil {
		t.Fatalf("marshal detect result: %v", err)
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("parse detect result: %v", err)
	}
	doc := parsed.(map[string]any)
	found := map[string]bool{}
	for _, item := range doc["candidates"].([]any) {
		m := item.(map[string]any)
		found[m["family"].(string)] = true
	}
	for _, fam := range []string{"llama-cpp", "vllm", "polystrata", "strata"} {
		if !found[fam] {
			t.Errorf("expected family %q in detected candidates: %v", fam, found)
		}
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		for _, fam := range []string{"mlx-lm", "omlx"} {
			if !found[fam] {
				t.Errorf("expected Apple Silicon family %q in detected candidates: %v", fam, found)
			}
		}
	}
}

func TestEngineInitInstallationAndCheckInstallationContract(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	llamaExe := writeTestFile(t, filepath.Join(tmp, "llama", "llama-server"), []byte("llama-bin"), 0o755)
	mlxVenv := filepath.Join(tmp, "mlx-venv")
	mlxPy := makeTestVenv(t, mlxVenv, "mlx-lm")
	strataRoot := filepath.Join(tmp, "strata-v0.2.26")
	strataPy, _ := makeTestStrataLayout(t, strataRoot)

	for _, tc := range []struct {
		name     string
		family   string
		exe      string
		dataDir  string
		wantExit int
	}{
		{"llama-cpp", "llama-cpp", llamaExe, "", 0},
		{"mlx-lm", "mlx-lm", mlxPy, "", 0},
		{"strata", "strata", strataPy, filepath.Join(strataRoot, "Strata-data"), 0},
		{"bad-family", "lmstudio", llamaExe, "", 2},
		{"non-strata-data-dir", "llama-cpp", llamaExe, tmp, 2},
	} {
		t.Run("init_"+tc.name, func(t *testing.T) {
			if tc.family == "mlx-lm" && (runtime.GOOS != "darwin" || runtime.GOARCH != "arm64") {
				return
			}
			goOut := filepath.Join(tmp, "go-"+tc.name+".json")
			goRes, err := InitInstallation(ctx, InitInstallationOptions{
				Family: tc.family, Executable: tc.exe, OutPath: goOut, DataDir: tc.dataDir,
			})
			if err != nil {
				t.Fatalf("InitInstallation err: %v", err)
			}
			if goRes.ExitCode != tc.wantExit {
				t.Fatalf("InitInstallation(%s) exit=%d want=%d res=%+v", tc.name, goRes.ExitCode, tc.wantExit, goRes)
			}
			if goRes.ExitCode == 0 {
				goChk, err := Check(ctx, CheckOptions{InstallationPath: goOut})
				if err != nil {
					t.Fatalf("Check err: %v", err)
				}
				validateEngineCheckSchema(t, goChk)
				if goChk.ExitCode != 0 || goChk.Status != "checked" || goChk.Details["eligible"] != true {
					t.Fatalf("Check(%s) unexpected: %+v", tc.name, goChk)
				}
			}
		})
	}

	// Negative Check --installation: missing file and secret env redaction.
	secretInst := writeTestFile(t, filepath.Join(tmp, "secret-inst.json"), mustMarshal(t, map[string]any{
		"schema_version": 3, "definition": installationDef, "family": "llama-cpp",
		"executable": llamaExe, "working_directory": filepath.Dir(llamaExe),
		"runtime_roots": []string{filepath.Dir(llamaExe)},
		"environment":   map[string]any{"OPENAI_API_KEY": "sk-secret99999999"},
	}), 0o600)
	for _, neg := range []struct {
		name, path   string
		wantExit     int
		wantEligible any
	}{
		{"missing_file", filepath.Join(tmp, "absent.json"), 0, false},
		{"secret_env", secretInst, 2, nil},
	} {
		t.Run("check_"+neg.name, func(t *testing.T) {
			goChk, err := Check(ctx, CheckOptions{InstallationPath: neg.path})
			if err != nil {
				t.Fatalf("Check err: %v", err)
			}
			validateEngineCheckSchema(t, goChk)
			if goChk.ExitCode != neg.wantExit {
				t.Fatalf("Check(%s) exit=%d want=%d res=%+v", neg.name, goChk.ExitCode, neg.wantExit, goChk)
			}
			if neg.wantEligible != nil && goChk.Details["eligible"] != neg.wantEligible {
				t.Fatalf("Check(%s) eligible=%v want=%v res=%+v", neg.name, goChk.Details["eligible"], neg.wantEligible, goChk)
			}
			raw, _ := canonicaljson.MarshalCompact(goChk.Details)
			if strings.Contains(string(raw), "sk-secret99999999") {
				t.Fatalf("secret leaked in Check details: %s", raw)
			}
		})
	}
}

func TestEngineCheckLegacyDarwinAndEngineFit(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Engine-Fit Engines materializes embedded mlx_server.py byte-for-byte.
	stateDir := filepath.Join(tmp, "state")
	goFit, err := EngineFitEngines(ctx, stateDir)
	if err != nil || goFit.ExitCode != 0 {
		t.Fatalf("EngineFitEngines failed: err=%v res=%+v", err, goFit)
	}
	goScriptPath := goFit.Details["engines"].([]any)[2].(map[string]any)["server_script"].(string)
	goScriptRaw, err := os.ReadFile(goScriptPath)
	if err != nil {
		t.Fatalf("read materialized mlx_server.py: %v", err)
	}
	diagWant, _, err := embedded.MLXScriptBytes()
	if err != nil {
		t.Fatalf("embedded.MLXScriptBytes: %v", err)
	}
	if !bytes.Equal(goScriptRaw, diagWant) {
		t.Fatalf("materialized mlx_server.py differs from embedded asset")
	}

	// 2. Darwin arm64 legacy `engine check --engine` cases.
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return
	}
	engDir := filepath.Join(tmp, "darwin-llama")
	eng := writeTestFile(t, filepath.Join(engDir, "llama-server"), []byte("#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n"), 0o755)
	writeTestFile(t, filepath.Join(engDir, "libggml-metal.dylib"), []byte("dylib"), 0o644)

	noLibDir := filepath.Join(tmp, "darwin-nolib")
	engNoLib := writeTestFile(t, filepath.Join(noLibDir, "llama-server"), []byte("#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n"), 0o755)

	failDir := filepath.Join(tmp, "darwin-fail")
	engFail := writeTestFile(t, filepath.Join(failDir, "llama-server"), []byte("#!/bin/sh\necho 'err --token=sk-secret12345678' >&2\nexit 42\n"), 0o755)
	writeTestFile(t, filepath.Join(failDir, "libllama.dylib"), []byte("dylib"), 0o644)

	for _, tc := range []struct {
		name, path   string
		wantExit     int
		wantEligible any
	}{
		{"darwin_metal_eligible", eng, 0, true},
		{"darwin_missing_dylib", engNoLib, 0, false},
		{"darwin_nonzero_exit", engFail, 4, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			goChk, err := Check(ctx, CheckOptions{EnginePath: tc.path})
			if err != nil {
				t.Fatalf("Check err: %v", err)
			}
			validateEngineCheckSchema(t, goChk)
			if goChk.ExitCode != tc.wantExit {
				t.Fatalf("%s exit=%d want=%d res=%+v", tc.name, goChk.ExitCode, tc.wantExit, goChk)
			}
			if tc.wantEligible != nil && goChk.Details["eligible"] != tc.wantEligible {
				t.Fatalf("%s eligible=%v want=%v res=%+v", tc.name, goChk.Details["eligible"], tc.wantEligible, goChk)
			}
			raw, _ := canonicaljson.MarshalCompact(goChk.Details)
			if strings.Contains(string(raw), "sk-secret12345678") {
				t.Fatalf("secret leaked in engine check output: %s", raw)
			}
		})
	}
}
