package core

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

func TestReadContextSpeedPureGoCompleteAndCached(t *testing.T) {
	s, _, results := newNoCLISpeedService(t)
	batchDir := filepath.Join(results, "speed-complete")
	planSHA, _ := writeSyntheticSpeedBatch(t, batchDir, 5)
	taskID := findDiscoveredSpeedTaskID(t, s, batchDir)

	res, apiErr := s.ReadContextSpeed(context.Background(), taskID)
	mustAPI(t, apiErr)
	if res.ReadState != "readable" || res.Measurement.Status != "complete" || res.Summary == nil ||
		len(res.Samples) != 5 || res.Execution.Counts.Completed != 5 || res.Metadata.Model.DisplayName != "pure-go-speed-model" {
		t.Fatalf("unexpected complete result: %+v", res)
	}
	s.caches.mu.Lock()
	entry, cached := s.caches.speedResults[batchDir]
	s.caches.mu.Unlock()
	if !cached || entry.cliPath != contextSpeedCacheKey || entry.planSHA != planSHA {
		t.Fatalf("expected cache hit under key %q, got cached=%v entry=%+v", contextSpeedCacheKey, cached, entry)
	}
	mustWriteFile(t, filepath.Join(batchDir, "runs", "speed-run-0", "events.jsonl"), []byte("corrupt\n"), 0o600)
	res2, apiErr := s.ReadContextSpeed(context.Background(), taskID)
	mustAPI(t, apiErr)
	if res2.Summary == nil || res2.Execution.Counts.Completed != 5 {
		t.Fatalf("expected cached complete result on second read, got %+v", res2)
	}
}

func TestReadContextSpeedPureGoPartialNotCached(t *testing.T) {
	s, _, results := newNoCLISpeedService(t)
	batchDir := filepath.Join(results, "speed-partial")
	writeSyntheticSpeedBatch(t, batchDir, 2)
	taskID := findDiscoveredSpeedTaskID(t, s, batchDir)

	res, apiErr := s.ReadContextSpeed(context.Background(), taskID)
	mustAPI(t, apiErr)
	if res.Measurement.Status != "incomplete" || res.Summary != nil ||
		res.Execution.Counts.Completed != 2 || res.Execution.Counts.NotExecuted != 3 {
		t.Fatalf("unexpected partial result: %+v", res)
	}
	s.caches.mu.Lock()
	_, cached := s.caches.speedResults[batchDir]
	s.caches.mu.Unlock()
	if cached {
		t.Fatal("partial context-speed result must not be cached")
	}
	mustWriteFile(t, filepath.Join(batchDir, "runs", "speed-run-0", "events.jsonl"), []byte("corrupt\n"), 0o600)
	_, apiErr = s.ReadContextSpeed(context.Background(), taskID)
	if apiErr == nil || apiErr.Code != "cli_error" || !slices.Contains(apiErr.Limitations, "context_speed_evidence_invalid") {
		t.Fatalf("expected cli_error/context_speed_evidence_invalid, got %+v", apiErr)
	}
}

func TestReadContextSpeedPureGoNonSpeedAndUnsupportedBlocked(t *testing.T) {
	s, ws, results := newNoCLISpeedService(t)
	recordRoot := filepath.Join(ws, "logs", "context-speed-tasks")

	ordinaryDir := filepath.Join(results, "ordinary-batch")
	freezeBatchPlan(t, ordinaryDir, "zh-core", "exp-ordinary-pure-go", "", "single", "quality", "", 1, func(cfg, bnd jsonObj) {
		cfg["bundle"] = jsonObj{"path": "bundle.json", "version": bnd["version"].(string)}
		cfg["conditions"].(jsonObj)["context_size"] = int64(4096)
		cfg["engine"].(jsonObj)["startup_args"] = []any{}
	})
	must(t, saveSpeedTask(recordRoot, RunTask{
		TaskId: "non-speed-task", Kind: "context_speed", State: "done", CreatedAt: now(),
		ContextSpeed: &ContextSpeedTask{Stage: "done", Batch: &SpeedBatchRef{Path: ordinaryDir}},
	}))
	if _, apiErr := s.ReadContextSpeed(context.Background(), "non-speed-task"); apiErr == nil || apiErr.Code != "cli_blocked" || !slices.Contains(apiErr.Limitations, "context_speed_batch_required") {
		t.Fatalf("expected cli_blocked/context_speed_batch_required, got %+v", apiErr)
	}

	unsupDir := filepath.Join(results, "unsupported-batch")
	planSHA, _ := writeSyntheticSpeedBatch(t, unsupDir, 1)
	writeCanonicalFixtureJSON(t, filepath.Join(unsupDir, "batch.json"), jsonObj{
		"schema_version": int64(2), "plan_sha256": planSHA, "diagnostic": false, "tool_source_sha256": synthHex("2"),
	})
	if _, apiErr := s.ReadContextSpeed(context.Background(), findDiscoveredSpeedTaskID(t, s, unsupDir)); apiErr == nil || apiErr.Code != "cli_blocked" || !slices.Contains(apiErr.Limitations, "unsupported_format") {
		t.Fatalf("expected cli_blocked/unsupported_format, got %+v", apiErr)
	}
}

func TestReadContextSpeedPureGoCancellationAndPlanMismatch(t *testing.T) {
	s, ws, results := newNoCLISpeedService(t)
	batchDir := filepath.Join(results, "speed-cancel")
	_, trialIDs := writeSyntheticSpeedBatch(t, batchDir, 5)
	taskID := findDiscoveredSpeedTaskID(t, s, batchDir)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, apiErr := s.ReadContextSpeed(cancelledCtx, taskID); apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("expected cancelled on cold read, got %+v", apiErr)
	}
	_, apiErr := s.ReadContextSpeed(context.Background(), taskID)
	mustAPI(t, apiErr)
	if _, apiErr := s.ReadContextSpeed(cancelledCtx, taskID); apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("expected cancelled on warm read, got %+v", apiErr)
	}
	must(t, saveSpeedTask(filepath.Join(ws, "logs", "context-speed-tasks"), RunTask{
		TaskId: "mismatch-plan-task", Kind: "context_speed", State: "done", CreatedAt: now(),
		ContextSpeed: &ContextSpeedTask{
			Stage: "done",
			Plan:  &SpeedPlanRef{Path: filepath.Join(batchDir, "frozen-plan", "plan.json"), SHA256: synthHex("f"), TrialIDs: trialIDs, MaxWallSeconds: 600},
			Batch: &SpeedBatchRef{Path: batchDir},
		},
	}))
	if _, apiErr := s.ReadContextSpeed(context.Background(), "mismatch-plan-task"); apiErr == nil || apiErr.Code != "plan_identity_mismatch" {
		t.Fatalf("expected plan_identity_mismatch, got %+v", apiErr)
	}
}
