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

	"inferyard/studio/internal/inferyard"
)

func TestExecuteRunLiveEventsImmediateRunningAndNoExitSleep(t *testing.T) {
	fixtureInputs, err := os.ReadFile(filepath.Join("..", "evidence", "testdata", "run", "inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var runningObservedAt atomic.Int64
	s := testService(t, func(ctx context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := version(args); ok {
			return v, nil
		}
		onEvent := inferyard.EventHandlerFrom(ctx)
		if onEvent == nil {
			t.Error("expected LiveEvent handler attached to executeRun ctx")
		}
		var cfgPath string
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--config" {
				cfgPath = args[i+1]
			}
		}
		_, outRoot, _, _ := readConfig(cfgPath)
		runDir := filepath.Join(outRoot, "live-run-1")
		_ = os.MkdirAll(runDir, 0o700)
		_ = os.WriteFile(filepath.Join(runDir, "inputs.json"), fixtureInputs, 0o600)
		if onEvent != nil {
			onEvent(inferyard.LiveEvent{Kind: inferyard.LiveEventRunCreated, RunID: "fixture-run", RunPath: runDir})
			onEvent(inferyard.LiveEvent{
				Kind:  inferyard.LiveEventTrialEvent,
				RunID: "fixture-run",
				Row:   json.RawMessage(`{"seq":1,"utc":"2026-12-04T00:00:00Z","phase":"formal","request_id":"req-1","event_type":"request_started","data":{"case_id":"c1","plan_index":0}}`),
			})
			onEvent(inferyard.LiveEvent{
				Kind:  inferyard.LiveEventTrialEvent,
				RunID: "fixture-run",
				Row:   json.RawMessage(`{"seq":2,"utc":"2026-12-04T00:00:01Z","phase":"formal","request_id":"req-1","event_type":"request_finished","data":{"execution_state":"completed","content":"42","t_send_ns":1000000,"t_terminal_ns":5000000}}`),
			})
		}
		return result(0), nil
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
	root := filepath.Join(ws, "results")
	s.settings.WorkspaceRoot = &ws

	startAt := time.Now()
	tasks, apiErr := s.StartRuns(StartRunsRequest{
		ConfigPaths:       []string{config(t, root, "a")},
		AllowSingleBundle: ptr(true),
	})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	wait(t, func() bool {
		d, _ := s.RunDetail(tasks[0].TaskId)
		return terminal(d.Task.State)
	})
	totalElapsed := time.Since(startAt)
	if totalElapsed >= 350*time.Millisecond {
		t.Fatalf("expected executeRun to finish without 500ms trailing sleep, took %v", totalElapsed)
	}
	if ns := runningObservedAt.Load(); ns == 0 || time.Unix(0, ns).Sub(startAt) > 150*time.Millisecond {
		t.Fatalf("expected immediate running state transition, startAt=%v runningAt=%d", startAt, ns)
	}
	detail, _ := s.RunDetail(tasks[0].TaskId)
	if detail.Task.State != "done" || str(detail.Task.RunId) != "fixture-run" || detail.Progress == nil || detail.Progress.Done != 1 {
		t.Fatalf("unexpected live detail: %+v progress=%+v", detail.Task, detail.Progress)
	}
}

func TestExecuteContextSpeedLiveBatchTrialSealed(t *testing.T) {
	observedCompleted := make(chan int, 8)
	release := make(chan struct{})
	s := testService(t, func(ctx context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := version(args); ok {
			return v, nil
		}
		if onEvent := inferyard.EventHandlerFrom(ctx); onEvent != nil {
			onEvent(inferyard.LiveEvent{Kind: inferyard.LiveEventBatchTrialSealed, TrialID: "t0", Completed: 1})
			onEvent(inferyard.LiveEvent{Kind: inferyard.LiveEventBatchTrialSealed, TrialID: "t2", Completed: 3})
		}
		<-release
		return result(0), nil
	})
	ws, err := canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.settings.WorkspaceRoot = &ws
	resultsDir := filepath.Join(ws, "results")
	mustMkdir(t, resultsDir)
	recordRoot := filepath.Join(ws, "logs", "context-speed-tasks")
	mustMkdir(t, recordRoot)

	planPath := filepath.Join(ws, "ops", "plans", "selected", "plan.json")
	mustMkdir(t, filepath.Dir(planPath))
	planSHA := strings.Repeat("a", 64)
	planDoc := fmt.Sprintf(`{"schema_version":3,"plan_sha256":%q,"experiment":{"profile":"context-speed.v1","budget":{"max_requests":5,"max_wall_seconds":600}},"trials":[{"trial_id":"t0","repeat_index":0},{"trial_id":"t1","repeat_index":1},{"trial_id":"t2","repeat_index":2},{"trial_id":"t3","repeat_index":3},{"trial_id":"t4","repeat_index":4}]}`, planSHA)
	mustWriteFile(t, planPath, []byte(planDoc), 0o600)
	planRef, apiErr := readSpeedPlan(planPath)
	if apiErr != nil {
		t.Fatal(apiErr)
	}

	wake, unsub, cursor := s.Bus.Subscribe()
	defer unsub()
	go func() {
		for range wake {
			evs, _, next := s.Bus.After(cursor)
			cursor = next
			for _, ev := range evs {
				if ev.Type != "run.state" {
					continue
				}
				var payload struct {
					Task RunTask `json:"task"`
				}
				if json.Unmarshal(ev.Data, &payload) == nil && payload.Task.ContextSpeed != nil && payload.Task.ContextSpeed.Completed > 0 {
					observedCompleted <- payload.Task.ContextSpeed.Completed
				}
			}
		}
	}()

	batchRoot := filepath.Join(resultsDir, "cs-batch")
	entry := &runEntry{
		Task: RunTask{
			TaskId:    "cs-live-1",
			Kind:      "context_speed",
			State:     "starting",
			Queued:    true,
			CreatedAt: now(),
			ContextSpeed: &ContextSpeedTask{
				Model:      "m.gguf",
				Engine:     "llama",
				Context:    inferyard.ContextSpeed64K,
				Stage:      "queued",
				Operations: filepath.Join(ws, "ops"),
				Plan:       &planRef,
				Batch:      &SpeedBatchRef{Path: batchRoot},
			},
		},
		root:       batchRoot,
		binary:     os.Args[0],
		args:       []string{"run", "--plan", planPath},
		recordRoot: recordRoot,
	}
	s.mu.Lock()
	s.runs = append(s.runs, entry)
	s.mu.Unlock()
	s.signal()

	deadline := time.After(200 * time.Millisecond)
	sawThree := false
	for !sawThree {
		select {
		case c := <-observedCompleted:
			if c == 3 {
				sawThree = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for immediate live batch_trial_sealed update (<200ms)")
		}
	}
	close(release)
	wait(t, func() bool {
		d, _ := s.RunDetail("cs-live-1")
		return terminal(d.Task.State)
	})
}

func TestResumeSingleDirDirectCheckParityAndSpeed(t *testing.T) {
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := version(args); ok {
			return v, nil
		}
		return result(0), nil
	})
	ws := t.TempDir()
	results := filepath.Join(ws, "results")
	s.settings.WorkspaceRoot = &ws

	if _, e := s.Resume(ResumeRunRequest{FromRun: filepath.Join(results, "missing-run")}); e == nil || e.Code != "not_found" {
		t.Fatalf("expected not_found on missing dir, got %+v", e)
	}

	standalone := filepath.Join(results, "standalone-1")
	mustMkdir(t, standalone)
	for _, name := range []string{"inputs.json", "events.jsonl"} {
		raw, err := os.ReadFile(filepath.Join("..", "evidence", "testdata", "run", name))
		if err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, filepath.Join(standalone, name), raw, 0o600)
	}
	if _, e := s.Resume(ResumeRunRequest{FromRun: standalone}); e == nil || e.Details["reason"] != "not_resumable" {
		t.Fatalf("expected not_resumable on standalone run, got %+v", e)
	}

	batchDir := filepath.Join(results, "batch-resumable")
	runDir := filepath.Join(batchDir, "runs", "r1")
	mustMkdir(t, runDir)
	mustWriteFile(t, filepath.Join(batchDir, "batch.json"), []byte(`{"batch_id":"batch-resumable"}`), 0o600)
	inputsDoc := map[string]any{
		"schema_version":          3,
		"evidence_layout_version": 2,
		"run_id":                  "r1",
		"documents": map[string]any{
			"run":       map[string]any{"payload": map[string]any{"trial_id": "t1", "relation": "initial"}},
			"config":    map[string]any{"payload": map[string]any{"model": map[string]any{"display_name": "m"}, "engine": map[string]any{"adapter": "llama"}}},
			"bundle":    map[string]any{"payload": map[string]any{"bundle_id": "zh-core", "cases": []any{map[string]any{"case_id": "c1"}, map[string]any{"case_id": "c2"}}}},
			"selection": map[string]any{"payload": map[string]any{"case_ids": []any{"c1", "c2"}}},
			"plan":      map[string]any{"payload": map[string]any{"trials": []any{map[string]any{"trial_id": "t1"}}}},
		},
	}
	inRaw, _ := json.Marshal(inputsDoc)
	mustWriteFile(t, filepath.Join(runDir, "inputs.json"), inRaw, 0o600)
	mustWriteFile(t, filepath.Join(runDir, "events.jsonl"), []byte(
		`{"seq":1,"utc":"2026-12-04T00:00:00Z","phase":"formal","request_id":"q1","event_type":"request_started","data":{"case_id":"c1"}}`+"\n"+
			`{"seq":2,"utc":"2026-12-04T00:00:01Z","phase":"formal","request_id":"q1","event_type":"request_finished","data":{"execution_state":"completed"}}`+"\n"+
			`{"seq":3,"utc":"2026-12-04T00:00:02Z","phase":"formal","event_type":"run_stopped","data":{"reason":"user_cancelled"}}`+"\n",
	), 0o600)

	t0 := time.Now()
	task, apiErr := s.Resume(ResumeRunRequest{FromRun: runDir})
	if apiErr != nil {
		t.Fatalf("Resume failed on resumable batch run: %+v", apiErr)
	}
	if time.Since(t0) > 100*time.Millisecond {
		t.Fatalf("Resume took unexpectedly long: %v", time.Since(t0))
	}
	if str(task.Bundle) != "zh-core" || task.Kind != "resume" {
		t.Fatalf("unexpected resumed task: %+v", task)
	}
	wait(t, func() bool {
		d, _ := s.RunDetail(task.TaskId)
		return terminal(d.Task.State)
	})
}
