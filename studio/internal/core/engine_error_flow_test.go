package core

import (
	"context"
	"inferyard/internal/engines"
	"inferyard/studio/internal/inferyard"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestEngineMonitorPreservesLogTailOnStartupTimeoutAndPostHealthCrash(t *testing.T) {
	t.Run("startup timeout attaches log_tail", func(t *testing.T) {
		t.Setenv("ENGINE_HELPER", "1")
		t.Setenv("ENGINE_HELPER_NOREADY", "1")
		t.Setenv("ENGINE_HELPER_BOOT_LOG", "loading model weights...\nggml_cuda_init: waiting on device 0\n")

		workspace, candidate := engineWorkspace(t, freePort(t))
		settingsPath := filepath.Join(t.TempDir(), "settings.json")
		mustWriteFile(t, settingsPath, []byte(`{"workspace_root": `+strconv.Quote(workspace)+`}`), 0o600)
		s := newTestService(t, Options{
			SettingsPath: settingsPath, EngineStartTimeout: 180 * time.Millisecond,
			Execute: func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
				if out, ok := cliVersionReply(args); ok {
					return out, nil
				}
				return (inferyard.Client{Path: path}).Exec(ctx, args...)
			},
		})
		s.settings.InferyardPath = ptr(os.Args[0])
		_, apiErr := s.StartEngine(candidate)
		mustAPI(t, apiErr)
		failed := pollEngine(t, s, "failed")
		tail, _ := failed.Error.Details["log_tail"].(string)
		if failed.Error == nil || failed.Error.Code != "engine_start_timeout" || !strings.Contains(tail, "ggml_cuda_init: waiting on device 0") {
			t.Fatalf("unexpected startup timeout error: %+v", failed.Error)
		}
	})

	t.Run("post-health crash preserves log_tail and exit_hint", func(t *testing.T) {
		t.Setenv("ENGINE_HELPER", "1")
		workspace, candidate := engineWorkspace(t, freePort(t))
		s := engineService(t, workspace)
		_, apiErr := s.StartEngine(candidate)
		mustAPI(t, apiErr)
		running := pollEngine(t, s, "running")
		resp, err := http.Get(running.Endpoint + "/crash?msg=" + url.QueryEscape("llama_kv_cache: failed to allocate KV buffer\nCUDA error: out of memory\n"))
		must(t, err)
		_ = resp.Body.Close()

		failed := pollEngine(t, s, "failed")
		tail, _ := failed.Error.Details["log_tail"].(string)
		if failed.Error == nil || failed.Error.Code != "engine_exited" || !strings.Contains(tail, "CUDA error: out of memory") || failed.Error.Details["exit_hint"] != ExitHintOOM {
			t.Fatalf("unexpected post-health crash error: %+v", failed.Error)
		}
	})
}

func TestPrepareCandidateRunPreservesPrimaryFailureOnCleanupError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("local process isolation is unavailable on Windows")
	}
	f := newLocalQueueFixture(t, "llama-cpp")
	var liveEntry *engineEntry
	f.s.wrapExec(func(origExec Executor) Executor {
		return func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
			if len(args) >= 2 && args[0] == "config" && args[1] == "bind" {
				f.s.mu.Lock()
				liveEntry = f.s.engine
				f.s.orphan = &orphanEngine{}
				f.s.mu.Unlock()
				return cliJSONExec(2, "config bind", "blocked", "none", []string{"invalid_input"}, map[string]any{"field": "endpoint.url", "reason": "bind target mismatch"}), nil
			}
			return origExec(ctx, path, args...)
		}
	})
	t.Cleanup(func() {
		f.s.mu.Lock()
		f.s.orphan = nil
		entry := liveEntry
		if entry != nil {
			f.s.stopEngineLocked(entry)
		}
		f.s.mu.Unlock()
		if entry != nil {
			<-entry.done
		}
	})
	tasks, failure := f.s.StartCandidateRuns(CandidateRunsRequest{Candidates: []CandidateRun{f.candidates[0]}, AllowSingleBundle: true})
	mustAPI(t, failure)
	finished := f.done(t, tasks)[0]
	if finished.State != "failed" || finished.Error == nil || finished.Error.Code != "cli_blocked" ||
		finished.Error.Details["detail"] != "endpoint.url: bind target mismatch" || finished.Error.Details["cleanup_warning"] != "engine_orphaned" {
		t.Fatalf("unexpected failure preservation: %+v", finished)
	}
}

func TestRunEngineCheckOptsPreservesErrorDetailsAndNilBlockedDetails(t *testing.T) {
	_, apiErr := runEngineCheckOpts(context.Background(), func(_ context.Context, _ engines.CheckOptions) (*engines.CheckExecution, error) {
		return &engines.CheckExecution{
			ExitCode: 4, Status: "error", Completeness: "incomplete", Limitations: []string{"engine_version_query_failed"},
			Details: map[string]any{
				"exit_code": 127, "timed_out": false, "stderr_tail": "dyld: Library not loaded: @rpath/libllama.dylib (Bearer sk-secret99999999)",
			},
		}, nil
	}, engines.CheckOptions{EnginePath: "/tmp/llama"})
	detail, _ := apiErr.Details["detail"].(string)
	if apiErr == nil || apiErr.Code != "engine_check_error" || len(apiErr.Limitations) != 1 || apiErr.Limitations[0] != "engine_version_query_failed" ||
		!strings.Contains(detail, "libllama.dylib") || strings.Contains(detail, "sk-secret99999999") ||
		apiErr.Details["exit_code"] != float64(127) || apiErr.Details["timed_out"] != false {
		t.Fatalf("unexpected engine_check_error: %+v", apiErr)
	}

	_, blockedErr := runEngineCheckOpts(context.Background(), func(_ context.Context, _ engines.CheckOptions) (*engines.CheckExecution, error) {
		return &engines.CheckExecution{
			ExitCode: 2, Status: "blocked", Completeness: "incomplete", Limitations: []string{"invalid_input"}, Details: nil,
		}, nil
	}, engines.CheckOptions{EnginePath: "/tmp/missing"})
	if blockedErr == nil || blockedErr.Code != "cli_blocked" || blockedErr.Details != nil {
		t.Fatalf("expected nil details on blocked engine check, got %+v", blockedErr)
	}
}

func TestVerifyEnginesSurfacesSanitizedErrorDetailInEligibility(t *testing.T) {
	var calls atomic.Int32
	s, _, _, engine := setupStandaloneTestService(t, true, &calls, nil)
	wait(t, func() bool { return !s.Assets().AssetsRefreshing && !s.Device().Refreshing })
	t.Cleanup(SetTestCheckEngine(func(_ context.Context, _ engines.CheckOptions) (*engines.CheckExecution, error) {
		return &engines.CheckExecution{
			ExitCode: 4, Status: "error", Completeness: "incomplete", Limitations: []string{"engine_version_query_failed"},
			Details: map[string]any{
				"exit_code": 127, "stderr_tail": "dyld: Library not loaded: libggml-metal.dylib\n  Reason: image not found (Bearer sk-secret99999)",
			},
		}, nil
	}))
	s.resetEngineChecks()
	s.VerifyEngines()
	wait(t, func() bool {
		ov := s.EngineChecks()
		el, ok := ov.Engines[engine]
		return ok && ov.Checking == 0 && el.State == EngineCheckUnknown
	})
	el := s.EngineChecks().Engines[engine]
	if el.Reason != "engine_version_query_failed" || !strings.Contains(el.Detail, "libggml-metal.dylib") || strings.Contains(el.Detail, "sk-secret99999") || strings.Contains(el.Detail, "\n") {
		t.Fatalf("unexpected eligibility detail: %+v", el)
	}
}
