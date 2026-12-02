package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestApiErrorStringNeverEmpty(t *testing.T) {
	var nilErr *ApiError
	if got := nilErr.Error(); got != "" {
		t.Fatalf("nil ApiError.Error() = %q, want empty", got)
	}
	if got := Err("invalid_request").Error(); got == "" {
		t.Fatal("expected non-empty message for known error code")
	}
	for _, code := range []string{
		"model_context_unsupported",
		"unauthorized",
		"host_key_changed",
		"tunnel_port_exhausted",
	} {
		err := Err(code)
		if err.Error() != code {
			t.Fatalf("Err(%q).Error() = %q, want %q", code, err.Error(), code)
		}
	}
}

func TestExitErrorStructuredDetailsAndStderrFallback(t *testing.T) {
	t.Run("exec error preserves sanitized stderr or error string", func(t *testing.T) {
		withStderr := exitError(inferyard.Execution{
			Stderr: []byte("\x1b[31mfatal: python runtime missing Bearer sk-secret999\x1b[0m\n"),
		}, errors.New("exit status 1"))
		if withStderr == nil || withStderr.Code != "internal_error" {
			t.Fatalf("unexpected error: %+v", withStderr)
		}
		detail, _ := withStderr.Details["detail"].(string)
		if !strings.Contains(detail, "fatal: python runtime missing Bearer [REDACTED]") || strings.Contains(detail, "sk-secret999") {
			t.Fatalf("unexpected detail: %q", detail)
		}

		fromErr := exitError(inferyard.Execution{}, errors.New("fork/exec /opt/inferyard: permission denied"))
		if fromErr == nil || fromErr.Details["detail"] != "fork/exec /opt/inferyard: permission denied" {
			t.Fatalf("expected exec error fallback detail, got %+v", fromErr)
		}
	})

	t.Run("ContractError synthesizes field and reason into detail", func(t *testing.T) {
		stdout, _ := json.Marshal(map[string]any{
			"command":      "config create",
			"status":       "blocked",
			"completeness": "none",
			"limitations":  []string{"invalid_input"},
			"details": map[string]any{
				"field":  "conditions.context_size",
				"reason": "must be >= 512",
				"secret": "ignored_unwhitelisted_key",
			},
		})
		apiErr := exitError(inferyard.Execution{
			ExitCode: 2,
			Stdout:   stdout,
			Stderr:   []byte("config: conditions.context_size must be >= 512\n"),
		}, nil)
		if apiErr == nil || apiErr.Code != "cli_blocked" {
			t.Fatalf("unexpected apiErr: %+v", apiErr)
		}
		if apiErr.Details["field"] != "conditions.context_size" || apiErr.Details["reason"] != "must be >= 512" {
			t.Fatalf("missing field/reason in Details: %+v", apiErr.Details)
		}
		if apiErr.Details["detail"] != "conditions.context_size: must be >= 512" {
			t.Fatalf("unexpected synthesized detail: %+v", apiErr.Details["detail"])
		}
		if _, exists := apiErr.Details["secret"]; exists {
			t.Fatalf("unwhitelisted key leaked: %+v", apiErr.Details)
		}
	})

	t.Run("ArgumentError synthesizes reason when field is absent", func(t *testing.T) {
		stdout, _ := json.Marshal(map[string]any{
			"command":      "serve prepare",
			"status":       "blocked",
			"completeness": "none",
			"limitations":  []string{"invalid_input"},
			"details":      map[string]any{"reason": "unrecognized arguments: --foo"},
		})
		apiErr := exitError(inferyard.Execution{ExitCode: 2, Stdout: stdout}, nil)
		if apiErr == nil || apiErr.Details["detail"] != "unrecognized arguments: --foo" {
			t.Fatalf("unexpected apiErr: %+v", apiErr)
		}
	})

	t.Run("stderr fallback strips boilerplate when limitations exist but keeps real diagnostics", func(t *testing.T) {
		pureBoilerplateStdout, _ := json.Marshal(map[string]any{
			"command":      "run",
			"status":       "blocked",
			"completeness": "none",
			"limitations":  []string{"service_not_ready"},
		})
		boilerplateOnly := exitError(inferyard.Execution{
			ExitCode: 2,
			Stdout:   pureBoilerplateStdout,
			Stderr:   []byte("preflight blocked; verify configuration, identity and service readiness\n"),
		}, nil)
		if boilerplateOnly == nil || boilerplateOnly.Details != nil {
			t.Fatalf("expected boilerplate stderr to be stripped, got %+v", boilerplateOnly)
		}

		contractStdout, _ := json.Marshal(map[string]any{
			"command":      "config describe",
			"status":       "blocked",
			"completeness": "none",
			"limitations":  []string{"invalid_input"},
		})
		withDiagnostic := exitError(inferyard.Execution{
			ExitCode: 2,
			Stdout:   contractStdout,
			Stderr:   []byte("config: model_path does not exist\npreflight blocked; verify configuration, identity and service readiness\n"),
		}, nil)
		if withDiagnostic == nil || withDiagnostic.Details["detail"] != "config: model_path does not exist" {
			t.Fatalf("expected ContractError stderr preserved without boilerplate, got %+v", withDiagnostic)
		}

		crashNoJSON := exitError(inferyard.Execution{
			ExitCode: 1,
			Stderr:   []byte("ImportError: libcuda.so.1: cannot open shared object file: No such file or directory\n"),
		}, nil)
		if crashNoJSON == nil || crashNoJSON.Code != "cli_error" || !strings.Contains(fmt.Sprint(crashNoJSON.Details["detail"]), "libcuda.so.1") {
			t.Fatalf("expected raw DLL/SO stderr preserved on crash, got %+v", crashNoJSON)
		}
	})

	t.Run("preserves model_context_unsupported scalar details", func(t *testing.T) {
		stdout, _ := json.Marshal(map[string]any{
			"command":      "config create",
			"status":       "blocked",
			"completeness": "none",
			"limitations":  []string{"model_context_unsupported"},
			"details": map[string]any{
				"requested_context_size": 65536,
				"max_context_size":       32768,
				"saved_version":          2,
				"exit_code":              2,
			},
		})
		apiErr := exitError(inferyard.Execution{ExitCode: 2, Stdout: stdout}, nil)
		if apiErr == nil || apiErr.Details["requested_context_size"] != float64(65536) || apiErr.Details["max_context_size"] != float64(32768) {
			t.Fatalf("expected context limits preserved, got %+v", apiErr)
		}
	})
}

func TestStartStandalonePreservesServePrepareDetailsAndStderr(t *testing.T) {
	var calls atomic.Int32
	s, _, model, engine := setupStandaloneTestService(t, true, &calls, nil)
	wait(t, func() bool { return !s.Assets().AssetsRefreshing && !s.Device().Refreshing })
	origExec := s.exec
	s.exec = func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
		if len(args) >= 2 && args[0] == "serve" && args[1] == "prepare" {
			stdout, _ := json.Marshal(map[string]any{
				"command":      "serve prepare",
				"status":       "blocked",
				"completeness": "none",
				"limitations":  []string{"model_context_unsupported"},
				"details": map[string]any{
					"requested_context_size": 131072,
					"max_context_size":       32768,
				},
			})
			return inferyard.Execution{
				ExitCode: 2,
				Stdout:   stdout,
				Stderr:   []byte("context size 131072 exceeds model max 32768\npreflight blocked; verify configuration, identity and service readiness\n"),
			}, nil
		}
		return origExec(ctx, path, args...)
	}

	_, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{
		Model: model, Engine: engine, ContextSize: 131072,
	})
	if apiErr == nil || apiErr.Code != "model_context_unsupported" {
		t.Fatalf("expected model_context_unsupported, got %+v", apiErr)
	}
	if apiErr.Details["requested_context_size"] != float64(131072) || apiErr.Details["max_context_size"] != float64(32768) {
		t.Fatalf("expected context size details preserved, got %+v", apiErr.Details)
	}
	if apiErr.Details["detail"] != "context size 131072 exceeds model max 32768" {
		t.Fatalf("expected diagnostic stderr detail preserved, got %+v", apiErr.Details)
	}
}

func TestInstallAndUpgradeSanitizeUTF8MultiByteANSIAndCredentials(t *testing.T) {
	noisyPrefix := strings.Repeat("下载引擎依赖包失败，请检查镜像源配置。", 18)
	noisyTail := "\n\x1b[31mERROR: Failed to fetch https://alice:supersecret@pypi.example.com/simple/vllm/ with token hf_mysecret99999: 连接超时（中文诊断尾部）\x1b[0m\n"
	rawOutput := []byte(noisyPrefix + noisyTail)

	assertCleanTail := func(t *testing.T, label string, apiErr *ApiError) {
		t.Helper()
		if apiErr == nil {
			t.Fatalf("%s: expected non-nil ApiError", label)
		}
		tail, _ := apiErr.Details["log_tail"].(string)
		if tail == "" {
			t.Fatalf("%s: expected non-empty Details[\"log_tail\"], got %+v", label, apiErr.Details)
		}
		if !utf8.ValidString(tail) {
			t.Fatalf("%s: log_tail contains invalid UTF-8 bytes: %q", label, tail)
		}
		if strings.Contains(tail, "\x1b") || strings.Contains(tail, "supersecret") || strings.Contains(tail, "hf_mysecret99999") {
			t.Fatalf("%s: ANSI or credentials leaked in log_tail: %q", label, tail)
		}
		if !strings.Contains(tail, "连接超时（中文诊断尾部）") || !strings.Contains(tail, "https://[REDACTED]@pypi.example.com") {
			t.Fatalf("%s: expected Chinese tail and redacted URL preserved, got %q", label, tail)
		}
	}

	t.Run("InstallCLI", func(t *testing.T) {
		stubInstall(t)
		installLookPath = func(name string) (string, error) {
			if name == uvBinaryName() {
				return "/opt/uv/uv", nil
			}
			return "", errors.New("not found")
		}
		installStat = func(p string) (os.FileInfo, error) {
			if p == "/opt/uv/uv" {
				return fakeInfo{}, nil
			}
			return os.Stat(p)
		}
		installCommandOutput = func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) == 1 && args[0] == "--version" {
				return []byte("uv " + uvRelease + "\n"), nil
			}
			return rawOutput, errors.New("exit status 1")
		}
		Version = "0.0.9"
		t.Cleanup(func() { Version = "dev" })
		s := installService(t, func(context.Context, string, ...string) (inferyard.Execution, error) {
			return inferyard.Execution{}, errors.New("not found")
		})
		_, apiErr := s.InstallCLI(context.Background(), nil)
		assertCleanTail(t, "InstallCLI", apiErr)
	})

	t.Run("ManagedEngineInstall", func(t *testing.T) {
		origCmd := managedEngineCommandOutput
		t.Cleanup(func() { managedEngineCommandOutput = origCmd })
		managedEngineCommandOutput = func(context.Context, string, ...string) ([]byte, error) {
			return rawOutput, errors.New("exit status 1")
		}
		apiErr := runManagedEngineCommand(context.Background(), "/opt/uv/uv", "pip", "install", "vllm")
		assertCleanTail(t, "ManagedEngineInstall", apiErr)
	})

	t.Run("VenvEngineUpgrade", func(t *testing.T) {
		dir := t.TempDir()
		venvDir := filepath.Join(dir, "mlx-venv")
		binDir := filepath.Join(venvDir, "bin")
		pyName := "python"
		if runtime.GOOS == "windows" {
			binDir = filepath.Join(venvDir, "Scripts")
			pyName = "python.exe"
		}
		_ = os.MkdirAll(binDir, 0o755)
		pyPath := filepath.Join(binDir, pyName)
		_ = os.WriteFile(pyPath, []byte("#!/bin/sh\n"), 0o755)
		siteDir := filepath.Join(venvDir, "lib", "python3.12", "site-packages", "mlx_lm-0.31.0.dist-info")
		if runtime.GOOS == "windows" {
			siteDir = filepath.Join(venvDir, "Lib", "site-packages", "mlx_lm-0.31.0.dist-info")
		}
		_ = os.MkdirAll(siteDir, 0o755)
		_ = os.WriteFile(filepath.Join(siteDir, "METADATA"), []byte("Name: mlx-lm\nVersion: 0.31.0\n"), 0o644)
		mlxInst := filepath.Join(venvDir, "installation.json")
		rawMlx, _ := json.Marshal(map[string]any{
			"schema_version": 3, "definition": "local-engine-installation.v1", "family": "mlx-lm",
			"executable": pyPath, "working_directory": venvDir, "runtime_roots": []string{venvDir}, "environment": map[string]string{},
		})
		_ = os.WriteFile(mlxInst, rawMlx, 0o644)

		svc, err := New(context.Background(), Options{
			SettingsPath: filepath.Join(dir, "settings.json"),
			EngineUpdate: EngineUpdateOptions{
				Platform: "darwin/arm64",
				ExecUpgrade: func(context.Context, string, ...string) (inferyard.Execution, error) {
					return inferyard.Execution{ExitCode: 1, Stderr: rawOutput}, errors.New("exit status 1")
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Shutdown(context.Background())
		svc.settingsMu.Lock()
		svc.settings.EngineInstallations = []string{mlxInst}
		svc.settingsMu.Unlock()

		engName := svc.Registry().Engines[0].Name
		if _, apiErr := svc.UpdateEngine(engName); apiErr != nil {
			t.Fatalf("UpdateEngine dispatch failed: %+v", apiErr)
		}
		var failedErr *ApiError
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if dls := svc.Downloads(); len(dls) > 0 && dls[0].State == "failed" {
				failedErr = dls[0].Error
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		assertCleanTail(t, "VenvEngineUpgrade", failedErr)
	})
}

func TestCheckEngineArgsWithCLIPreservesErrorDetailsAndFiltersBoilerplate(t *testing.T) {
	svc, err := New(context.Background(), Options{
		SettingsPath: filepath.Join(t.TempDir(), "settings.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	svc.exec = func(_ context.Context, _ string, _ ...string) (inferyard.Execution, error) {
		stdout, _ := json.Marshal(map[string]any{
			"command":      "engine check",
			"status":       "error",
			"completeness": "incomplete",
			"run_id":       nil,
			"evidence_dir": nil,
			"limitations":  []string{"engine_version_query_failed"},
			"details": map[string]any{
				"exit_code":   127,
				"timed_out":   false,
				"stderr_tail": "dyld: Library not loaded: @rpath/libllama.dylib (Bearer sk-secret99999999)",
			},
		})
		return inferyard.Execution{
			ExitCode: 4,
			Stdout:   stdout,
			Stderr:   []byte("engine check failed: engine_version_query_failed\n"),
		}, nil
	}
	_, apiErr := svc.checkEngineArgsWithCLI(context.Background(), "/usr/bin/inferyard", []string{"engine", "check", "--engine", "/tmp/llama"})
	if apiErr == nil || apiErr.Code != "engine_check_error" {
		t.Fatalf("expected engine_check_error, got %+v", apiErr)
	}
	if len(apiErr.Limitations) != 1 || apiErr.Limitations[0] != "engine_version_query_failed" {
		t.Fatalf("unexpected limitations: %+v", apiErr.Limitations)
	}
	detail, _ := apiErr.Details["detail"].(string)
	if !strings.Contains(detail, "libllama.dylib") || strings.Contains(detail, "sk-secret99999999") {
		t.Fatalf("expected sanitized stderr_tail synthesized into detail, got %+v", apiErr.Details)
	}
	if apiErr.Details["exit_code"] != float64(127) || apiErr.Details["timed_out"] != false {
		t.Fatalf("expected exit_code and timed_out preserved, got %+v", apiErr.Details)
	}

	svc.exec = func(_ context.Context, _ string, _ ...string) (inferyard.Execution, error) {
		stdout, _ := json.Marshal(map[string]any{
			"command":      "engine check",
			"status":       "blocked",
			"completeness": "incomplete",
			"run_id":       nil,
			"evidence_dir": nil,
			"limitations":  []string{"invalid_input"},
			"details":      nil,
		})
		return inferyard.Execution{
			ExitCode: 2,
			Stdout:   stdout,
			Stderr:   []byte("engine check failed: invalid_input\n"),
		}, nil
	}
	_, blockedErr := svc.checkEngineArgsWithCLI(context.Background(), "/usr/bin/inferyard", []string{"engine", "check", "--engine", "/tmp/missing"})
	if blockedErr == nil || blockedErr.Code != "cli_blocked" || blockedErr.Details != nil {
		t.Fatalf("expected boilerplate stderr filtered on blocked engine check, got %+v", blockedErr)
	}
}
