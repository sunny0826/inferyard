package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	iyruntime "inferyard/internal/runtime"
	"inferyard/studio/internal/inferyard"
)

func TestExecuteRunLiveEventsImmediateRunningAndNoExitSleep(t *testing.T) {
	fixtureInputs, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "evidence", "testdata", "run", "inputs.json"))
	must(t, err)
	var runningObservedAt atomic.Int64
	t.Cleanup(SetTestExecuteSingleRun(func(_ context.Context, opts iyruntime.SingleRunOptions) iyruntime.RunResult {
		if opts.LiveEvents == nil {
			t.Error("expected LiveEvents emitter attached to SingleRunOptions")
		}
		_, outRoot, _, _ := readConfig(opts.ConfigPath)
		runDir := filepath.Join(outRoot, "live-run-1")
		mustWriteFile(t, filepath.Join(runDir, "inputs.json"), fixtureInputs, 0o600)
		if opts.LiveEvents != nil {
			opts.LiveEvents.Emit(inferyard.LiveEventRunCreated, map[string]any{"run_id": "fixture-run", "run_path": runDir})
			opts.LiveEvents.Emit(inferyard.LiveEventTrialEvent, map[string]any{
				"run_id": "fixture-run",
				"row": map[string]any{
					"seq": 1, "utc": "2026-12-04T00:00:00Z", "phase": "formal", "request_id": "req-1",
					"event_type": "request_started", "data": map[string]any{"case_id": "c1", "plan_index": 0},
				},
			})
			opts.LiveEvents.Emit(inferyard.LiveEventTrialEvent, map[string]any{
				"run_id": "fixture-run",
				"row": map[string]any{
					"seq": 2, "utc": "2026-12-04T00:00:01Z", "phase": "formal", "request_id": "req-1",
					"event_type": "request_finished", "data": map[string]any{"execution_state": "completed", "content": "42", "t_send_ns": 1000000, "t_terminal_ns": 5000000},
				},
			})
		}
		return iyruntime.RunResult{ExitCode: 0, Status: "finished", Completeness: "complete", Limitations: []string{}}
	}))
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := cliVersionReply(args); ok {
			return v, nil
		}
		t.Fatalf("unexpected CLI call in TestExecuteRunLiveEventsImmediateRunningAndNoExitSleep: %v", args)
		return inferyard.Execution{}, nil
	})

	wake, unsub, cursor := s.Bus.Subscribe()
	defer unsub()
	go func() {
		for range wake {
			evs, _, next := s.Bus.After(cursor)
			cursor = next
			for _, ev := range evs {
				if ev.Type == "run.state" && strings.Contains(string(ev.Data), `"state":"running"`) {
					runningObservedAt.CompareAndSwap(0, time.Now().UnixNano())
				}
			}
		}
	}()

	ws := t.TempDir()
	s.settings.WorkspaceRoot = &ws
	startAt := time.Now()
	tasks, apiErr := s.StartRuns(StartRunsRequest{
		ConfigPaths: []string{config(t, filepath.Join(ws, "results"), "a")}, AllowSingleBundle: ptr(true),
	})
	mustAPI(t, apiErr)
	wait(t, func() bool { d, _ := s.RunDetail(tasks[0].TaskId); return terminal(d.Task.State) })
	if elapsed := time.Since(startAt); elapsed >= 350*time.Millisecond {
		t.Fatalf("expected executeRun to finish without 500ms trailing sleep, took %v", elapsed)
	}
	if ns := runningObservedAt.Load(); ns == 0 || time.Unix(0, ns).Sub(startAt) > 150*time.Millisecond {
		t.Fatalf("expected immediate running state transition, startAt=%v runningAt=%d", startAt, ns)
	}
	if detail, _ := s.RunDetail(tasks[0].TaskId); detail.Task.State != "done" || str(detail.Task.RunId) != "fixture-run" || detail.Progress == nil || detail.Progress.Done != 1 {
		t.Fatalf("unexpected live detail: %+v progress=%+v", detail.Task, detail.Progress)
	}
}

func TestExecuteContextSpeedLiveBatchTrialSealed(t *testing.T) {
	observedCompleted := make(chan int, 8)
	release := make(chan struct{})
	t.Cleanup(SetTestExecuteBatchRun(func(_ context.Context, opts iyruntime.BatchRunOptions) iyruntime.RunResult {
		if opts.LiveEvents != nil {
			opts.LiveEvents.Emit(inferyard.LiveEventBatchTrialSealed, map[string]any{"trial_id": "t0", "completed": 1})
			opts.LiveEvents.Emit(inferyard.LiveEventBatchTrialSealed, map[string]any{"trial_id": "t2", "completed": 3})
		}
		<-release
		return iyruntime.RunResult{ExitCode: 0, Status: "finished", Completeness: "complete", Limitations: []string{}}
	}))
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := cliVersionReply(args); ok {
			return v, nil
		}
		t.Fatalf("unexpected CLI call in TestExecuteContextSpeedLiveBatchTrialSealed: %v", args)
		return inferyard.Execution{}, nil
	})
	ws, err := canonical(t.TempDir())
	must(t, err)
	s.settings.WorkspaceRoot = &ws
	resultsDir, recordRoot := filepath.Join(ws, "results"), filepath.Join(ws, "logs", "context-speed-tasks")
	mustMkdir(t, resultsDir, recordRoot)

	planPath := filepath.Join(ws, "ops", "plans", "selected", "plan.json")
	planDoc := fmt.Sprintf(`{"schema_version":3,"plan_sha256":%q,"experiment":{"profile":"context-speed.v1","budget":{"max_requests":5,"max_wall_seconds":600}},"trials":[{"trial_id":"t0","repeat_index":0},{"trial_id":"t1","repeat_index":1},{"trial_id":"t2","repeat_index":2},{"trial_id":"t3","repeat_index":3},{"trial_id":"t4","repeat_index":4}]}`, strings.Repeat("a", 64))
	mustWriteFile(t, planPath, []byte(planDoc), 0o600)
	planRef, apiErr := readSpeedPlan(planPath)
	mustAPI(t, apiErr)

	wake, unsub, cursor := s.Bus.Subscribe()
	defer unsub()
	go func() {
		for range wake {
			evs, _, next := s.Bus.After(cursor)
			cursor = next
			for _, ev := range evs {
				var payload struct {
					Task RunTask `json:"task"`
				}
				if ev.Type == "run.state" && json.Unmarshal(ev.Data, &payload) == nil && payload.Task.ContextSpeed != nil && payload.Task.ContextSpeed.Completed > 0 {
					observedCompleted <- payload.Task.ContextSpeed.Completed
				}
			}
		}
	}()

	batchRoot := filepath.Join(resultsDir, "cs-batch")
	s.mu.Lock()
	s.runs = append(s.runs, &runEntry{
		Task: RunTask{
			TaskId: "cs-live-1", Kind: "context_speed", State: "starting", Queued: true, CreatedAt: now(),
			ContextSpeed: &ContextSpeedTask{
				Model: "m.gguf", Engine: "llama", Context: inferyard.ContextSpeed64K, Stage: "queued",
				Operations: filepath.Join(ws, "ops"), Plan: &planRef, Batch: &SpeedBatchRef{Path: batchRoot},
			},
		},
		root: batchRoot, recordRoot: recordRoot,
	})
	s.mu.Unlock()
	s.signal()

	deadline := time.After(200 * time.Millisecond)
	for {
		select {
		case c := <-observedCompleted:
			if c == 3 {
				goto done
			}
		case <-deadline:
			t.Fatal("timed out waiting for immediate live batch_trial_sealed update (<200ms)")
		}
	}
done:
	close(release)
	wait(t, func() bool { d, _ := s.RunDetail("cs-live-1"); return terminal(d.Task.State) })
}

func TestResumeSingleDirDirectCheckParityAndSpeed(t *testing.T) {
	var resumedFrom atomic.Value
	t.Cleanup(SetTestExecuteBatchRun(func(_ context.Context, opts iyruntime.BatchRunOptions) iyruntime.RunResult {
		resumedFrom.Store(opts.ResumeFrom)
		return iyruntime.RunResult{ExitCode: 0, Status: "finished", Completeness: "complete", Limitations: []string{}}
	}))
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := cliVersionReply(args); ok {
			return v, nil
		}
		t.Fatalf("unexpected CLI call in TestResumeSingleDirDirectCheckParityAndSpeed: %v", args)
		return inferyard.Execution{}, nil
	})
	ws := t.TempDir()
	results := filepath.Join(ws, "results")
	s.settings.WorkspaceRoot = &ws

	if _, e := s.Resume(ResumeRunRequest{FromRun: filepath.Join(results, "missing-run")}); e == nil || e.Code != "not_found" {
		t.Fatalf("expected not_found on missing dir, got %+v", e)
	}

	standalone := filepath.Join(results, "standalone-1")
	for _, name := range []string{"inputs.json", "events.jsonl"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "evidence", "testdata", "run", name))
		must(t, err)
		mustWriteFile(t, filepath.Join(standalone, name), raw, 0o600)
	}
	if _, e := s.Resume(ResumeRunRequest{FromRun: standalone}); e == nil || e.Details["reason"] != "not_resumable" {
		t.Fatalf("expected not_resumable on standalone run, got %+v", e)
	}

	batchDir := filepath.Join(results, "batch-resumable")
	runDir := filepath.Join(batchDir, "runs", "r1")
	mustWriteFile(t, filepath.Join(batchDir, "batch.json"), []byte(`{"batch_id":"batch-resumable"}`), 0o600)
	mustWriteJSON(t, filepath.Join(runDir, "inputs.json"), map[string]any{
		"schema_version": 3, "evidence_layout_version": 2, "run_id": "r1",
		"documents": map[string]any{
			"run":       map[string]any{"payload": map[string]any{"trial_id": "t1", "relation": "initial"}},
			"config":    map[string]any{"payload": map[string]any{"model": map[string]any{"display_name": "m"}, "engine": map[string]any{"adapter": "llama"}}},
			"bundle":    map[string]any{"payload": map[string]any{"bundle_id": "zh-core", "cases": []any{map[string]any{"case_id": "c1"}, map[string]any{"case_id": "c2"}}}},
			"selection": map[string]any{"payload": map[string]any{"case_ids": []any{"c1", "c2"}}},
			"plan":      map[string]any{"payload": map[string]any{"trials": []any{map[string]any{"trial_id": "t1"}}}},
		},
	}, 0o600)
	mustWriteFile(t, filepath.Join(runDir, "events.jsonl"), []byte(
		`{"seq":1,"utc":"2026-12-04T00:00:00Z","phase":"formal","request_id":"q1","event_type":"request_started","data":{"case_id":"c1"}}`+"\n"+
			`{"seq":2,"utc":"2026-12-04T00:00:01Z","phase":"formal","request_id":"q1","event_type":"request_finished","data":{"execution_state":"completed"}}`+"\n"+
			`{"seq":3,"utc":"2026-12-04T00:00:02Z","phase":"formal","event_type":"run_stopped","data":{"reason":"user_cancelled"}}`+"\n",
	), 0o600)

	t0 := time.Now()
	task, apiErr := s.Resume(ResumeRunRequest{FromRun: runDir})
	mustAPI(t, apiErr)
	if time.Since(t0) > 100*time.Millisecond {
		t.Fatalf("Resume took unexpectedly long: %v", time.Since(t0))
	}
	if str(task.Bundle) != "zh-core" || task.Kind != "resume" {
		t.Fatalf("unexpected resumed task: %+v", task)
	}
	wait(t, func() bool { d, _ := s.RunDetail(task.TaskId); return terminal(d.Task.State) })
	gotFrom, _ := resumedFrom.Load().(string)
	if gotFrom != mustResolve(t, results, runDir) {
		t.Fatalf("expected ResumeFrom=%q, got %q", mustResolve(t, results, runDir), gotFrom)
	}
}
