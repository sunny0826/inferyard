package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestEngineMonitorPreservesLogTailOnStartupTimeoutAndPostHealthCrash(t *testing.T) {
	t.Run("startup timeout attaches log_tail", func(t *testing.T) {
		t.Setenv("ENGINE_HELPER", "1")
		t.Setenv("ENGINE_HELPER_NOREADY", "1")
		t.Setenv("ENGINE_HELPER_BOOT_LOG", "loading model weights...\nggml_cuda_init: waiting on device 0\n")

		workspace, candidate := engineWorkspace(t, freePort(t))
		rawSettings := []byte(`{"workspace_root": ` + strconv.Quote(workspace) + `}`)
		settingsPath := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(settingsPath, rawSettings, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := New(t.Context(), Options{
			SettingsPath:       settingsPath,
			EngineStartTimeout: 180 * time.Millisecond,
			Execute: func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
				if out, ok := version(args); ok {
					return out, nil
				}
				if out, ok := engineFixtureDescription(args); ok {
					return out, nil
				}
				return (inferyard.Client{Path: path}).Exec(ctx, args...)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		s.settings.InferyardPath = ptr(os.Args[0])
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = s.Shutdown(ctx)
		})

		if _, apiErr := s.StartEngine(candidate); apiErr != nil {
			t.Fatalf("StartEngine: %+v", apiErr)
		}
		failed := pollEngine(t, s, "failed")
		if failed.Error == nil || failed.Error.Code != "engine_start_timeout" {
			t.Fatalf("expected engine_start_timeout, got %+v", failed.Error)
		}
		tail, _ := failed.Error.Details["log_tail"].(string)
		if !strings.Contains(tail, "ggml_cuda_init: waiting on device 0") {
			t.Fatalf("expected startup timeout log_tail preserved, got %+v", failed.Error.Details)
		}
	})

	t.Run("post-health crash preserves log_tail and exit_hint", func(t *testing.T) {
		t.Setenv("ENGINE_HELPER", "1")
		workspace, candidate := engineWorkspace(t, freePort(t))
		s := engineService(t, workspace)

		if _, apiErr := s.StartEngine(candidate); apiErr != nil {
			t.Fatalf("StartEngine: %+v", apiErr)
		}
		running := pollEngine(t, s, "running")
		crashMsg := "llama_kv_cache: failed to allocate KV buffer\nCUDA error: out of memory\n"
		resp, err := http.Get(running.Endpoint + "/crash?msg=" + url.QueryEscape(crashMsg))
		if err != nil {
			t.Fatalf("trigger helper crash: %v", err)
		}
		_ = resp.Body.Close()

		failed := pollEngine(t, s, "failed")
		if failed.Error == nil || failed.Error.Code != "engine_exited" {
			t.Fatalf("expected engine_exited, got %+v", failed.Error)
		}
		tail, _ := failed.Error.Details["log_tail"].(string)
		if !strings.Contains(tail, "CUDA error: out of memory") {
			t.Fatalf("expected post-health crash log_tail preserved, got %+v", failed.Error.Details)
		}
		if failed.Error.Details["exit_hint"] != ExitHintOOM {
			t.Fatalf("expected exit_hint=%q on post-health OOM crash, got %+v", ExitHintOOM, failed.Error.Details)
		}
	})
}

func TestPrepareCandidateRunPreservesPrimaryFailureOnCleanupError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("local process isolation is unavailable on Windows")
	}
	f := newLocalQueueFixture(t, "llama-cpp")
	origExec := f.s.exec
	var liveEntry *engineEntry
	f.s.exec = func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
		if len(args) >= 2 && args[0] == "config" && args[1] == "bind" {
			f.s.mu.Lock()
			liveEntry = f.s.engine
			// Simulate an orphan state blocking stopEngineForHandoff during defer cleanup.
			f.s.orphan = &orphanEngine{}
			f.s.mu.Unlock()
			stdout, _ := json.Marshal(map[string]any{
				"command":      "config bind",
				"status":       "blocked",
				"completeness": "none",
				"limitations":  []string{"invalid_input"},
				"details": map[string]any{
					"field":  "endpoint.url",
					"reason": "bind target mismatch",
				},
			})
			return inferyard.Execution{ExitCode: 2, Stdout: stdout}, nil
		}
		return origExec(ctx, path, args...)
	}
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

	tasks, failure := f.s.StartCandidateRuns(CandidateRunsRequest{
		Candidates:        []CandidateRun{f.candidates[0]},
		AllowSingleBundle: true,
	})
	if failure != nil {
		t.Fatal(failure)
	}
	finished := f.done(t, tasks)[0]
	if finished.State != "failed" || finished.Error == nil {
		t.Fatalf("expected failed candidate run, got %+v", finished)
	}
	if finished.Error.Code != "cli_blocked" {
		t.Fatalf("primary failure code was overwritten by cleanup error: got %q, want cli_blocked (%+v)", finished.Error.Code, finished.Error)
	}
	if finished.Error.Details["detail"] != "endpoint.url: bind target mismatch" {
		t.Fatalf("expected primary bind detail preserved, got %+v", finished.Error.Details)
	}
	if finished.Error.Details["cleanup_warning"] != "engine_orphaned" {
		t.Fatalf("expected cleanup_warning=engine_orphaned attached, got %+v", finished.Error.Details)
	}
}
