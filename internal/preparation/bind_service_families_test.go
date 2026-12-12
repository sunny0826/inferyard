package preparation

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

func bindTestWriteFamilyCandidate(
	t *testing.T, dir, family, modelKind, backend, modelPath, tplPath, tplSHA, rtPath, rtSHA, workDir, bundlePath, extraEngineTOML string,
	args []string,
) string {
	t.Helper()
	candTOML := fmt.Sprintf(`schema_version = 3
definition = "local-engine-config.v1"
[device]
id = "DEV-FAM"
client_position = "same_host_native"
[model]
display_name = "Family Model"
repo = "fixture/fam"
revision = "v1"
kind = %s
local_path = %s
packing = "Q4_K_M"
template_path = %s
template_sha256 = %s
[engine]
adapter = "local_openai_v1"
family = %s
backend = %s
installation_path = %s
installation_sha256 = %s
%sstartup_args = %s
working_directory = %s
served_model = "fam-model"
[engine.environment]
[endpoint]
url = "http://127.0.0.1:48857"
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
		bindTestQuoteTOML(modelKind), bindTestQuoteTOML(modelPath), bindTestQuoteTOML(tplPath), bindTestQuoteTOML(tplSHA),
		bindTestQuoteTOML(family), bindTestQuoteTOML(backend), bindTestQuoteTOML(rtPath), bindTestQuoteTOML(rtSHA),
		extraEngineTOML, bindTestTOMLStringArray(args), bindTestQuoteTOML(workDir), bindTestQuoteTOML(bundlePath),
	)
	return bindTestWriteFile(t, filepath.Join(dir, "candidate.toml"), []byte(candTOML), 0o644)
}

func TestBindServiceLocalMLXOMLXAndPolystrataSibling(t *testing.T) {
	origTicks, origInspect := bindStartTicksFn, bindInspectLiveFn
	origListen, origWorkers := bindVerifyListenerFn, bindObserveWorkersFn
	t.Cleanup(func() {
		bindStartTicksFn, bindInspectLiveFn = origTicks, origInspect
		bindVerifyListenerFn, bindObserveWorkersFn = origListen, origWorkers
	})
	bindStartTicksFn = func(int) (int64, error) { return 7777, nil }
	bindVerifyListenerFn = func(host string, port, pid int, _ bool) (int, string, error) {
		return pid, fmt.Sprintf("tcp://%s:%d/pid:%d", host, port, pid), nil
	}
	bindObserveWorkersFn = func(int) ([]map[string]any, error) { return nil, nil }

	t.Run("polystrata_sibling", func(t *testing.T) {
		resTmp, _ := evidence.ResolvePathStrict(t.TempDir())
		strataRoot := filepath.Join(resTmp, "strata")
		serverPy := bindTestWriteFile(t, filepath.Join(strataRoot, "serve", "server.py"), []byte("# srv\n"), 0o755)
		bindTestWriteFile(t, filepath.Join(strataRoot, "setup.py"), []byte("# setup\n"), 0o644)
		system := hostTestSystem()
		strataBin := bindTestWriteFile(t, filepath.Join(strataRoot, "engine", testExeName(system, "strata")), []byte("#!/bin/sh\n"), 0o755)
		pyExe := bindTestWriteFile(t, testVenvPython(system, filepath.Join(strataRoot, ".venv")), []byte("#!/bin/sh\n"), 0o755)
		modelPath := bindTestWriteFile(t, filepath.Join(resTmp, "model.gguf"), []byte("GGUF"), 0o644)
		tplBytes := []byte("{{ messages }}")
		tplPath := bindTestWriteFile(t, filepath.Join(resTmp, "chat.jinja"), tplBytes, 0o644)
		bundlePath := bindTestWriteBundle(t, resTmp)
		rtPath, rtSHA := bindTestBuildRuntime(t, resTmp, "strata", pyExe, strataRoot)

		psPayload := map[string]any{
			"exe": strataBin, "cwd": strataRoot, "model_name": "test-strata",
			"args": []any{"--model", modelPath, "--max-context", "4096"},
		}
		psOrig, psSHA := bindTestWriteCanonicalJSON(t, filepath.Join(resTmp, "strata-orig.json"), psPayload)
		psSibling, _ := bindTestWriteCanonicalJSON(t, filepath.Join(resTmp, "strata-sibling.json"), psPayload)
		extra := fmt.Sprintf("polystrata_config_path = %s\npolystrata_config_sha256 = %s\n", bindTestQuoteTOML(psOrig), bindTestQuoteTOML(psSHA))
		candArgs := []string{serverPy, "--engine", "strata", "--config", psOrig, "--host", "127.0.0.1", "--port", "48857"}
		candPath := bindTestWriteFamilyCandidate(
			t, resTmp, "strata", "gguf", "cpu", modelPath, tplPath, evidence.SHA256Bytes(tplBytes),
			rtPath, rtSHA, strataRoot, bundlePath, extra, candArgs,
		)
		bindInspectLiveFn = func(pid int) (platforms.LiveProcessSnapshot, error) {
			return platforms.LiveProcessSnapshot{
				PID: pid, StartTicks: 7777, Executable: pyExe, CWD: strataRoot, SameUser: true,
				Argv: []string{pyExe, serverPy, "--engine", "strata", "--config", psSibling, "--host", "127.0.0.1", "--port", "48857"},
			}, nil
		}
		outDir := filepath.Join(resTmp, "out-strata")
		if _, err := BindLocalService(context.Background(), BindServiceOptions{
			CandidatePath: candPath, PID: 4242, Endpoint: "http://127.0.0.1:48857", OutDir: outDir,
		}); err != nil {
			t.Fatalf("BindLocalService(polystrata sibling): %v", err)
		}
		reloaded, err := config.LoadConfig(filepath.Join(outDir, "config.toml"))
		if err != nil {
			t.Fatalf("reload strata config: %v", err)
		}
		if reloaded["engine"].(map[string]any)["polystrata_config_path"] != psSibling {
			t.Fatalf("polystrata_config_path not reconciled to %q: %#v", psSibling, reloaded["engine"])
		}
	})

	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return
	}

	for _, family := range []string{"mlx-lm", "omlx"} {
		t.Run(family, func(t *testing.T) {
			resTmp, _ := evidence.ResolvePathStrict(t.TempDir())
			workDir := filepath.Join(resTmp, "venv")
			exePath := bindTestWriteFile(t, filepath.Join(workDir, "bin", "python3"), []byte("#!/bin/sh\n"), 0o755)
			modelDir := filepath.Join(resTmp, "model-dir")
			_ = os.MkdirAll(modelDir, 0o755)
			tplBytes := []byte("{{ messages }}")
			tplPath := bindTestWriteFile(t, filepath.Join(resTmp, "chat.jinja"), tplBytes, 0o644)
			bundlePath := bindTestWriteBundle(t, resTmp)
			rtPath, rtSHA := bindTestBuildRuntime(t, resTmp, family, exePath, workDir)
			stateDir := filepath.Join(resTmp, "mlx-state")
			mat, err := MaterializeFormalMLXScript(stateDir)
			if err != nil {
				t.Fatalf("MaterializeFormalMLXScript: %v", err)
			}
			var candArgs, liveArgv []string
			if family == "mlx-lm" {
				candArgs = []string{"/legacy/site-packages/inferyard/data/local_engine/mlx_server.py", "--model", modelDir, "--max-model-len", "4096", "--host", "127.0.0.1", "--port", "48857"}
				liveArgv = []string{exePath, mat.FormalPath, "--model", modelDir, "--max-model-len", "4096", "--host", "127.0.0.1", "--port", "48857"}
			} else {
				candArgs = []string{"-m", "omlx.cli", "serve", "--model-dir", modelDir, "--host", "127.0.0.1", "--port", "48857"}
				liveArgv = []string{"omlx-server", "", ""}
			}
			candPath := bindTestWriteFamilyCandidate(
				t, resTmp, family, "directory", "metal", modelDir, tplPath, evidence.SHA256Bytes(tplBytes),
				rtPath, rtSHA, workDir, bundlePath, "", candArgs,
			)
			bindInspectLiveFn = func(pid int) (platforms.LiveProcessSnapshot, error) {
				return platforms.LiveProcessSnapshot{
					PID: pid, StartTicks: 7777, Executable: exePath, CWD: workDir, SameUser: true, Argv: liveArgv,
				}, nil
			}
			outDir := filepath.Join(resTmp, "out-"+family)
			if _, err := BindLocalService(context.Background(), BindServiceOptions{
				CandidatePath: candPath, PID: 4242, Endpoint: "http://127.0.0.1:48857", OutDir: outDir, MLXStateDir: stateDir,
			}); err != nil {
				t.Fatalf("BindLocalService(%s): %v", family, err)
			}
			raw, _ := os.ReadFile(filepath.Join(outDir, "binding.json"))
			var b map[string]any
			_ = json.Unmarshal(raw, &b)
			mb := b["service"].(map[string]any)["model_binding"].(map[string]any)
			if mb["source"] != "verified_startup_directory_identity" {
				t.Fatalf("%s model_binding source = %v", family, mb["source"])
			}
		})
	}
}
