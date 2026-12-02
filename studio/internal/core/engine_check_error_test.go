package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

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

func TestVerifyEnginesSurfacesSanitizedErrorDetailInEligibility(t *testing.T) {
	var calls atomic.Int32
	s, workspace, _, engine := setupStandaloneTestService(t, true, &calls, nil)
	wait(t, func() bool { return !s.Assets().AssetsRefreshing && !s.Device().Refreshing })
	if runtime.GOOS == "windows" {
		receiptPath := filepath.Join(workspace, "engines", "llama-test", ".inferyard-runtime.json")
		_ = os.WriteFile(receiptPath, []byte(`{"schema_version":1}`), 0o600)
		_ = s.RefreshAssets()
		wait(t, func() bool { return !s.Assets().AssetsRefreshing })
	}
	origExec := s.exec
	s.exec = func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
		if len(args) >= 2 && args[0] == "engine" && args[1] == "check" {
			stdout, _ := json.Marshal(map[string]any{
				"command":      "engine check",
				"status":       "error",
				"completeness": "incomplete",
				"run_id":       nil,
				"evidence_dir": nil,
				"limitations":  []string{"engine_version_query_failed"},
				"details": map[string]any{
					"exit_code":   127,
					"stderr_tail": "dyld: Library not loaded: libggml-metal.dylib\n  Reason: image not found (Bearer sk-secret99999)",
				},
			})
			return inferyard.Execution{
				ExitCode: 4,
				Stdout:   stdout,
				Stderr:   []byte("engine check failed: engine_version_query_failed\n"),
			}, nil
		}
		return origExec(ctx, path, args...)
	}
	s.resetEngineChecks()
	s.VerifyEngines()
	wait(t, func() bool {
		overview := s.EngineChecks()
		el, ok := overview.Engines[engine]
		return ok && overview.Checking == 0 && el.State == EngineCheckUnknown
	})
	el := s.EngineChecks().Engines[engine]
	if el.Reason != "engine_version_query_failed" {
		t.Fatalf("expected Reason == engine_version_query_failed, got %+v", el)
	}
	if !strings.Contains(el.Detail, "libggml-metal.dylib") || strings.Contains(el.Detail, "sk-secret99999") || strings.Contains(el.Detail, "\n") {
		t.Fatalf("expected single-line sanitized Detail with libggml-metal.dylib, got %q", el.Detail)
	}
}
