package core

import (
	"context"
	"errors"
	"fmt"
	"inferyard/studio/internal/inferyard"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

func TestApiErrorStringNeverEmpty(t *testing.T) {
	var nilErr *ApiError
	if got := nilErr.Error(); got != "" {
		t.Fatalf("nil ApiError.Error() = %q, want empty", got)
	}
	if Err("invalid_request").Error() == "" {
		t.Fatal("expected non-empty message for known error code")
	}
	for _, code := range []string{"model_context_unsupported", "unauthorized", "host_key_changed", "tunnel_port_exhausted"} {
		if got := Err(code).Error(); got != code {
			t.Fatalf("Err(%q).Error() = %q, want %q", code, got, code)
		}
	}
}

func TestExitErrorStructuredDetailsAndStderrFallback(t *testing.T) {
	t.Run("exec error preserves sanitized stderr or error string", func(t *testing.T) {
		withStderr := exitError(inferyard.Execution{
			Stderr: []byte("\x1b[31mfatal: python runtime missing Bearer sk-secret999\x1b[0m\n"),
		}, errors.New("exit status 1"))
		detail, _ := withStderr.Details["detail"].(string)
		if withStderr == nil || withStderr.Code != "internal_error" ||
			!strings.Contains(detail, "fatal: python runtime missing Bearer [REDACTED]") || strings.Contains(detail, "sk-secret999") {
			t.Fatalf("unexpected error/detail: %+v", withStderr)
		}
		fromErr := exitError(inferyard.Execution{}, errors.New("fork/exec /opt/inferyard: permission denied"))
		if fromErr == nil || fromErr.Details["detail"] != "fork/exec /opt/inferyard: permission denied" {
			t.Fatalf("expected exec error fallback detail, got %+v", fromErr)
		}
	})

	t.Run("ContractError synthesizes field and reason into detail", func(t *testing.T) {
		ex := cliJSONExec(2, "config create", "blocked", "none", []string{"invalid_input"}, map[string]any{
			"field": "conditions.context_size", "reason": "must be >= 512", "secret": "ignored_unwhitelisted_key",
		})
		ex.Stderr = []byte("config: conditions.context_size must be >= 512\n")
		apiErr := exitError(ex, nil)
		if apiErr == nil || apiErr.Code != "cli_blocked" ||
			apiErr.Details["field"] != "conditions.context_size" || apiErr.Details["reason"] != "must be >= 512" ||
			apiErr.Details["detail"] != "conditions.context_size: must be >= 512" {
			t.Fatalf("unexpected apiErr: %+v", apiErr)
		}
		if _, exists := apiErr.Details["secret"]; exists {
			t.Fatalf("unwhitelisted key leaked: %+v", apiErr.Details)
		}
	})

	t.Run("ArgumentError synthesizes reason when field is absent", func(t *testing.T) {
		ex := cliJSONExec(2, "serve prepare", "blocked", "none", []string{"invalid_input"}, map[string]any{
			"reason": "unrecognized arguments: --foo",
		})
		if apiErr := exitError(ex, nil); apiErr == nil || apiErr.Details["detail"] != "unrecognized arguments: --foo" {
			t.Fatalf("unexpected apiErr: %+v", apiErr)
		}
	})

	t.Run("stderr fallback strips boilerplate when limitations exist but keeps real diagnostics", func(t *testing.T) {
		bp := cliJSONExec(2, "run", "blocked", "none", []string{"service_not_ready"}, nil)
		bp.Stderr = []byte("preflight blocked; verify configuration, identity and service readiness\n")
		if got := exitError(bp, nil); got == nil || got.Details != nil {
			t.Fatalf("expected boilerplate stderr to be stripped, got %+v", got)
		}

		diag := cliJSONExec(2, "config describe", "blocked", "none", []string{"invalid_input"}, nil)
		diag.Stderr = []byte("config: model_path does not exist\npreflight blocked; verify configuration, identity and service readiness\n")
		if got := exitError(diag, nil); got == nil || got.Details["detail"] != "config: model_path does not exist" {
			t.Fatalf("expected ContractError stderr preserved without boilerplate, got %+v", got)
		}

		crash := exitError(inferyard.Execution{
			ExitCode: 1,
			Stderr:   []byte("ImportError: libcuda.so.1: cannot open shared object file: No such file or directory\n"),
		}, nil)
		if crash == nil || crash.Code != "cli_error" || !strings.Contains(fmt.Sprint(crash.Details["detail"]), "libcuda.so.1") {
			t.Fatalf("expected raw DLL/SO stderr preserved on crash, got %+v", crash)
		}

		ti := cliJSONExec(4, "engine prepare-polystrata", "error", "incomplete", []string{"tool_internal_error"}, map[string]any{
			"detail": "structured ImportError: cannot import name '_resolve_virtual_symlinks'",
		})
		ti.Stderr = []byte("stderr-fallback-only\n")
		got := exitError(ti, nil)
		if got == nil || got.Code != "cli_error" || len(got.Limitations) != 1 || got.Limitations[0] != "tool_internal_error" ||
			fmt.Sprint(got.Details["detail"]) != "structured ImportError: cannot import name '_resolve_virtual_symlinks'" {
			t.Fatalf("unexpected tool_internal_error result: %+v", got)
		}
	})

	t.Run("preserves model_context_unsupported scalar details", func(t *testing.T) {
		ex := cliJSONExec(2, "config create", "blocked", "none", []string{"model_context_unsupported"}, map[string]any{
			"requested_context_size": 65536, "max_context_size": 32768, "saved_version": 2, "exit_code": 2,
		})
		if apiErr := exitError(ex, nil); apiErr == nil || apiErr.Details["requested_context_size"] != float64(65536) || apiErr.Details["max_context_size"] != float64(32768) {
			t.Fatalf("expected context limits preserved, got %+v", apiErr)
		}
	})
}

func TestStartStandalonePreservesServePrepareDetailsAndStderr(t *testing.T) {
	var calls atomic.Int32
	s, _, model, engine := setupStandaloneTestService(t, true, &calls, nil)
	wait(t, func() bool { return !s.Assets().AssetsRefreshing && !s.Device().Refreshing })
	s.wrapExec(func(origExec Executor) Executor {
		return func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
			if len(args) >= 2 && args[0] == "serve" && args[1] == "prepare" {
				ex := cliJSONExec(2, "serve prepare", "blocked", "none", []string{"model_context_unsupported"}, map[string]any{
					"requested_context_size": 131072, "max_context_size": 32768,
				})
				ex.Stderr = []byte("context size 131072 exceeds model max 32768\npreflight blocked; verify configuration, identity and service readiness\n")
				return ex, nil
			}
			return origExec(ctx, path, args...)
		}
	})

	_, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{Model: model, Engine: engine, ContextSize: 131072})
	if apiErr == nil || apiErr.Code != "model_context_unsupported" ||
		apiErr.Details["requested_context_size"] != float64(131072) || apiErr.Details["max_context_size"] != float64(32768) ||
		apiErr.Details["detail"] != "context size 131072 exceeds model max 32768" {
		t.Fatalf("unexpected serve prepare error: %+v", apiErr)
	}
}

func TestInstallAndUpgradeSanitizeUTF8MultiByteANSIAndCredentials(t *testing.T) {
	rawOutput := []byte(strings.Repeat("下载引擎依赖包失败，请检查镜像源配置。", 18) +
		"\n\x1b[31mERROR: Failed to fetch https://alice:supersecret@pypi.example.com/simple/vllm/ with token hf_mysecret99999: 连接超时（中文诊断尾部）\x1b[0m\n")

	assertCleanTail := func(t *testing.T, label string, apiErr *ApiError) {
		t.Helper()
		if apiErr == nil {
			t.Fatalf("%s: expected non-nil ApiError", label)
		}
		tail, _ := apiErr.Details["log_tail"].(string)
		if tail == "" || !utf8.ValidString(tail) ||
			strings.Contains(tail, "\x1b") || strings.Contains(tail, "supersecret") || strings.Contains(tail, "hf_mysecret99999") ||
			!strings.Contains(tail, "连接超时（中文诊断尾部）") || !strings.Contains(tail, "https://[REDACTED]@pypi.example.com") {
			t.Fatalf("%s: invalid sanitized log_tail: %q (details=%+v)", label, tail, apiErr.Details)
		}
	}

	t.Run("InstallCLI", func(t *testing.T) {
		stubFakeUV(t, func(string, ...string) ([]byte, error) { return rawOutput, errors.New("exit status 1") })
		withHubVersion(t, "0.0.9")
		s := installService(t, func(context.Context, string, ...string) (inferyard.Execution, error) {
			return inferyard.Execution{}, errors.New("not found")
		})
		_, apiErr := installCLIForTest(s, context.Background(), nil)
		assertCleanTail(t, "InstallCLI", apiErr)
	})

	t.Run("ManagedEngineInstall", func(t *testing.T) {
		origCmd := managedEngineCommandOutput
		t.Cleanup(func() { managedEngineCommandOutput = origCmd })
		managedEngineCommandOutput = func(context.Context, string, ...string) ([]byte, error) {
			return rawOutput, errors.New("exit status 1")
		}
		svc := newTestService(t, Options{})
		assertCleanTail(t, "ManagedEngineInstall", svc.runManagedEngineCommand(context.Background(), "/opt/uv/uv", "pip", "install", "vllm"))
	})

	t.Run("VenvEngineUpgrade", func(t *testing.T) {
		dir := t.TempDir()
		mlxInst, _, _ := setupVenvEngineFixture(t, filepath.Join(dir, "mlx-venv"), "mlx-lm", "mlx-lm", "mlx_lm-0.31.0.dist-info", "0.31.0")
		svc := newTestService(t, Options{
			SettingsPath: filepath.Join(dir, "settings.json"),
			EngineUpdate: EngineUpdateOptions{
				Platform: "darwin/arm64",
				ExecUpgrade: func(context.Context, string, ...string) (inferyard.Execution, error) {
					return inferyard.Execution{ExitCode: 1, Stderr: rawOutput}, errors.New("exit status 1")
				},
			},
		})
		configureTestService(svc, "", "", mlxInst)
		_, apiErr := svc.UpdateEngine(svc.Registry().Engines[0].Name)
		mustAPI(t, apiErr)
		var failedErr *ApiError
		wait(t, func() bool {
			if dls := svc.Downloads(); len(dls) > 0 && dls[0].State == "failed" {
				failedErr = dls[0].Error
				return true
			}
			return false
		})
		assertCleanTail(t, "VenvEngineUpgrade", failedErr)
	})
}
