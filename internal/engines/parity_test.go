package engines

import (
	"bytes"
	"context"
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
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func runPython(t *testing.T, script string, envOverrides map[string]string, args ...string) []byte {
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
		cmdArgs := append([]string{"-B", "-c", script}, args...)
		cmd = exec.Command(pyExe, cmdArgs...)
	} else if uvPath, err := exec.LookPath("uv"); err == nil {
		cmdArgs := append([]string{"run", "--frozen", "--project", cliDir, "python", "-B", "-c", script}, args...)
		cmd = exec.Command(uvPath, cmdArgs...)
	} else {
		t.Skip("neither cli/.venv nor uv available for Python parity check")
	}
	cmd.Dir = root
	env := append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	for k, v := range envOverrides {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
}

func assertJSONParity(t *testing.T, label string, goVal any, pyBytes []byte) {
	t.Helper()
	goBytes, err := canonicaljson.MarshalCompact(goVal)
	if err != nil {
		t.Fatalf("%s: marshal go value: %v", label, err)
	}
	if bytes.Equal(goBytes, pyBytes) {
		return
	}
	var goPretty, pyPretty bytes.Buffer
	_ = json.Indent(&goPretty, goBytes, "", "  ")
	_ = json.Indent(&pyPretty, pyBytes, "", "  ")
	t.Fatalf("%s: canonical JSON mismatch\n--- GO ---\n%s\n--- PY ---\n%s", label, goPretty.String(), pyPretty.String())
}

func TestParityEngineDetect(t *testing.T) {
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
	homeOMLX := writeTestFile(t, filepath.Join(home, ".omlx", "bin", "omlx"), []byte("#!/bin/sh\n"), 0o755)
	_ = homeOMLX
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

	pyScript := `
import json, os, sys
from pathlib import Path
import inferyard.platforms.local_engines.detect as detect
from inferyard.contracts.validation import json_bytes

home, cwd = Path(sys.argv[1]), Path(sys.argv[2])
extras = sys.argv[3:]
Path.home = classmethod(lambda cls: home)
Path.cwd = classmethod(lambda cls: cwd)
detect._STANDARD_LLAMA_PATHS = ()
detect._STANDARD_OMLX_PATHS = ()
detect.shutil.which = lambda _cmd: None
for k in ("VIRTUAL_ENV", "CONDA_PREFIX", "POLYSTRATA_ROOT"):
    os.environ.pop(k, None)
sys.stdout.buffer.write(json_bytes(detect.detect_local_engines(extra_paths=extras)))
`
	args := append([]string{home, cwd}, extras...)
	pyBytes := runPython(t, pyScript, nil, args...)
	assertJSONParity(t, "engine detect", goRes, pyBytes)
}

func TestParityEngineInitInstallationAndCheckInstallation(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	llamaExe := writeTestFile(t, filepath.Join(tmp, "llama", "llama-server"), []byte("llama-bin"), 0o755)
	mlxVenv := filepath.Join(tmp, "mlx-venv")
	mlxPy := makeTestVenv(t, mlxVenv, "mlx-lm")
	strataRoot := filepath.Join(tmp, "strata-v0.2.26")
	strataPy, _ := makeTestStrataLayout(t, strataRoot)

	pyInitScript := `
import sys
from pathlib import Path
from inferyard.application.engine_detect import execute
from inferyard.application.types import CommandRequest
from inferyard.contracts.validation import json_bytes

family, exe, out_path, data_dir = sys.argv[1], Path(sys.argv[2]), Path(sys.argv[3]), sys.argv[4]
req = CommandRequest(
    "engine init-installation",
    family=family,
    executable=exe,
    out=out_path,
    data_dir=Path(data_dir) if data_dir else None,
)
code, res = execute(req)
out = {
    "exit_code": code, "status": res.status, "completeness": res.completeness,
    "limitations": list(res.limitations), "details": res.details,
}
sys.stdout.buffer.write(json_bytes(out))
`
	pyCheckScript := `
import sys
from pathlib import Path
from inferyard.application.engine_check import execute
from inferyard.application.types import CommandRequest
from inferyard.contracts.redaction import redact_sensitive_text
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError

req = CommandRequest("engine check", installation=Path(sys.argv[1]))
try:
    code, res = execute(req)
    out = {
        "exit_code": code, "status": res.status, "completeness": res.completeness,
        "limitations": list(res.limitations), "details": res.details,
    }
except ContractError as exc:
    out = {
        "exit_code": 2, "status": "blocked", "completeness": "incomplete",
        "limitations": ["invalid_input"],
        "details": {"field": exc.path, "reason": redact_sensitive_text(exc.reason)},
    }
sys.stdout.buffer.write(json_bytes(out))
`
	type initCase struct {
		name    string
		family  string
		exe     string
		dataDir string
	}
	for _, tc := range []initCase{
		{"llama-cpp", "llama-cpp", llamaExe, ""},
		{"mlx-lm", "mlx-lm", mlxPy, ""},
		{"strata", "strata", strataPy, filepath.Join(strataRoot, "Strata-data")},
		{"bad-family", "lmstudio", llamaExe, ""},
		{"non-strata-data-dir", "llama-cpp", llamaExe, tmp},
	} {
		t.Run("init_"+tc.name, func(t *testing.T) {
			goOut := filepath.Join(tmp, "go-"+tc.name+".json")
			pyOut := filepath.Join(tmp, "py-"+tc.name+".json")
			goRes, err := InitInstallation(ctx, InitInstallationOptions{
				Family: tc.family, Executable: tc.exe, OutPath: goOut, DataDir: tc.dataDir,
			})
			if err != nil {
				t.Fatalf("InitInstallation err: %v", err)
			}
			pyBytes := runPython(t, pyInitScript, nil, tc.family, tc.exe, pyOut, tc.dataDir)
			// Normalize the "out" path in details before comparing since Go and Python wrote to separate files.
			goEnvelope := map[string]any{
				"exit_code": goRes.ExitCode, "status": goRes.Status, "completeness": goRes.Completeness,
				"limitations": goRes.Limitations, "details": cloneDetailsWithOut(goRes.Details, "<OUT>"),
			}
			parsedPy, err := canonicaljson.ParseStrict(pyBytes)
			if err != nil {
				t.Fatalf("parse py: %v", err)
			}
			pyObj := parsedPy.(map[string]any)
			if d, ok := pyObj["details"].(map[string]any); ok {
				d["out"] = "<OUT>"
			}
			pyNorm, _ := canonicaljson.MarshalCompact(pyObj)
			assertJSONParity(t, "init "+tc.name, goEnvelope, pyNorm)

			// For successful inits, verify Check --installation parity (including exact declaration_sha256!).
			if goRes.ExitCode == 0 {
				goChk, err := Check(ctx, CheckOptions{InstallationPath: goOut})
				if err != nil {
					t.Fatalf("Check err: %v", err)
				}
				validateEngineCheckSchema(t, goChk)
				pyChkBytes := runPython(t, pyCheckScript, nil, pyOut)
				assertJSONParity(t, "check "+tc.name, map[string]any{
					"exit_code": goChk.ExitCode, "status": goChk.Status, "completeness": goChk.Completeness,
					"limitations": goChk.Limitations, "details": goChk.Details,
				}, pyChkBytes)
			}
		})
	}

	// Negative Check --installation parity: missing file, secret env ContractError.
	secretInst := writeTestFile(t, filepath.Join(tmp, "secret-inst.json"), mustMarshal(t, map[string]any{
		"schema_version": 3, "definition": installationDef, "family": "llama-cpp",
		"executable": llamaExe, "working_directory": filepath.Dir(llamaExe),
		"runtime_roots": []string{filepath.Dir(llamaExe)},
		"environment":   map[string]any{"OPENAI_API_KEY": "sk-secret99999999"},
	}), 0o600)
	for _, neg := range []struct{ name, path string }{
		{"missing_file", filepath.Join(tmp, "absent.json")},
		{"secret_env", secretInst},
	} {
		t.Run("check_"+neg.name, func(t *testing.T) {
			goChk, err := Check(ctx, CheckOptions{InstallationPath: neg.path})
			if err != nil {
				t.Fatalf("Check err: %v", err)
			}
			validateEngineCheckSchema(t, goChk)
			pyChkBytes := runPython(t, pyCheckScript, nil, neg.path)
			assertJSONParity(t, "check "+neg.name, map[string]any{
				"exit_code": goChk.ExitCode, "status": goChk.Status, "completeness": goChk.Completeness,
				"limitations": goChk.Limitations, "details": goChk.Details,
			}, pyChkBytes)
		})
	}
}

func TestParityEngineCheckLegacyDarwinAndEngineFit(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Engine-Fit Engines parity (normalize server_script path, verify identical script bytes).
	stateDir := filepath.Join(tmp, "state")
	goFit, err := EngineFitEngines(ctx, stateDir)
	if err != nil || goFit.ExitCode != 0 {
		t.Fatalf("EngineFitEngines failed: err=%v res=%+v", err, goFit)
	}
	pyFitScript := `
import sys
from inferyard.application.engine_fit import execute
from inferyard.application.types import CommandRequest
from inferyard.contracts.validation import json_bytes

code, res = execute(CommandRequest("engine-fit engines"))
out = {
    "exit_code": code, "status": res.status, "completeness": res.completeness,
    "limitations": list(res.limitations), "details": res.details,
}
sys.stdout.buffer.write(json_bytes(out))
`
	pyFitBytes := runPython(t, pyFitScript, nil)
	parsedFit, err := canonicaljson.ParseStrict(pyFitBytes)
	if err != nil {
		t.Fatalf("parse py fit: %v", err)
	}
	pyFit := parsedFit.(map[string]any)
	pyScriptPath := pyFit["details"].(map[string]any)["engines"].([]any)[2].(map[string]any)["server_script"].(string)
	goScriptPath := goFit.Details["engines"].([]any)[2].(map[string]any)["server_script"].(string)
	pyScriptRaw, err := os.ReadFile(pyScriptPath)
	if err != nil {
		t.Fatalf("read py mlx_server.py: %v", err)
	}
	goScriptRaw, err := os.ReadFile(goScriptPath)
	if err != nil {
		t.Fatalf("read go mlx_server.py: %v", err)
	}
	if !bytes.Equal(goScriptRaw, pyScriptRaw) {
		t.Fatalf("materialized mlx_server.py bytes differ from Python package asset")
	}
	// Normalize server_script for JSON parity check.
	pyFit["details"].(map[string]any)["engines"].([]any)[2].(map[string]any)["server_script"] = "<SCRIPT>"
	goFitCopy := map[string]any{
		"exit_code": goFit.ExitCode, "status": goFit.Status, "completeness": goFit.Completeness,
		"limitations": goFit.Limitations, "details": cloneEngineFitWithScript(goFit.Details, "<SCRIPT>"),
	}
	pyFitNorm, _ := canonicaljson.MarshalCompact(pyFit)
	assertJSONParity(t, "engine-fit engines", goFitCopy, pyFitNorm)

	// 2. Darwin arm64 legacy `engine check --engine` parity (when running on Darwin arm64).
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

	pyEngineCheck := `
import sys
from pathlib import Path
from inferyard.application.engine_check import execute
from inferyard.application.types import CommandRequest
from inferyard.contracts.validation import json_bytes

code, res = execute(CommandRequest("engine check", engine_path=Path(sys.argv[1])))
out = {
    "exit_code": code, "status": res.status, "completeness": res.completeness,
    "limitations": list(res.limitations), "details": res.details,
}
sys.stdout.buffer.write(json_bytes(out))
`
	for _, tc := range []struct{ name, path string }{
		{"darwin_metal_eligible", eng},
		{"darwin_missing_dylib", engNoLib},
		{"darwin_nonzero_exit", engFail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			goChk, err := Check(ctx, CheckOptions{EnginePath: tc.path})
			if err != nil {
				t.Fatalf("Check err: %v", err)
			}
			validateEngineCheckSchema(t, goChk)
			pyBytes := runPython(t, pyEngineCheck, nil, tc.path)
			assertJSONParity(t, tc.name, map[string]any{
				"exit_code": goChk.ExitCode, "status": goChk.Status, "completeness": goChk.Completeness,
				"limitations": goChk.Limitations, "details": goChk.Details,
			}, pyBytes)
		})
	}
}

func cloneDetailsWithOut(details map[string]any, outVal string) map[string]any {
	if details == nil {
		return nil
	}
	cp := make(map[string]any, len(details))
	for k, v := range details {
		cp[k] = v
	}
	if _, ok := cp["out"]; ok {
		cp["out"] = outVal
	}
	return cp
}

func cloneEngineFitWithScript(details map[string]any, scriptVal string) map[string]any {
	raw, _ := canonicaljson.MarshalCompact(details)
	parsed, _ := canonicaljson.ParseStrict(raw)
	cp := parsed.(map[string]any)
	cp["engines"].([]any)[2].(map[string]any)["server_script"] = scriptVal
	return cp
}
