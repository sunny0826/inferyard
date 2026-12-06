package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func loadValidContextSpeedDocument(t *testing.T) json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "inferyard", "testdata", "context_speed_contract.json"))
	must(t, err)
	var cases []struct {
		Response struct {
			Details json.RawMessage `json:"details"`
		} `json:"response"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("failed to parse context_speed_contract.json: %v", err)
	}
	return cases[0].Response.Details
}

func TestStartNodeCandidateBenchmarkProgressAndAutoReportSync(t *testing.T) {
	ctx := context.Background()
	svc, hub, peer, _ := newTestNodeEnv(t, "node-bench", "linux/amd64", func(p *mockNodePeer) {
		p.responses[remote.MethodNodeModelRootsGet] = map[string]any{"primary_root": "/srv/models", "extra_roots": []string{}}
		p.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(
			[]map[string]any{{"path": "/srv/models/Qwen3-8B.gguf", "name": "Qwen3-8B", "format": "gguf", "size_bytes": 4096, "context_length": 131072, "available": true, "reason": nil}},
			[]map[string]any{
				{"path": "/srv/engines/llama-cpp-b8500/llama-server", "receipt": "/srv/engines/llama-cpp-b8500/engine-prepare.json", "family": "llama-cpp", "version": "b8500", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 100},
				{"path": "/srv/engines/vllm-env/installation.json", "receipt": "/srv/engines/vllm-env/installation.json", "family": "vllm", "version": "0.8.0", "install_mode": "managed_venv", "managed": true, "deletable": true, "modified_ns": 90},
			},
			map[string]any{"path": "/srv/models", "kind": "models", "disk_usage_bytes": 4096, "disk_free_bytes": 999999},
		)
		p.responses[remote.MethodJobStart] = map[string]any{
			"job_id": "job-cand-1", "task_id": "job-cand-1", "kind": "run", "state": "starting",
			"preparation_stage": "preparing", "bundle": "quick-check", "created_at": "2026-11-29T12:00:00Z",
		}
		setRemoteReportResponse(p, makeRemoteReportRaw(t, "run-remote-1", "Qwen3-8B", 72.5))
	})
	waitForRemoteNodeState(t, svc, "node-bench", func(s NodeSnapshot) bool {
		return s.AssetsSnapshot.Parsed != nil && len(s.AssetsSnapshot.Parsed.Engines) == 2
	})

	reg, apiErr := svc.NodeRegistry("node-bench")
	mustAPI(t, apiErr)
	llamaLabel, vllmLabel := reg.Engines[0].Name, reg.Engines[1].Name

	task, apiErr := svc.StartNodeCandidateBenchmark(ctx, "node-bench", RemoteCandidateBenchmarkRequest{
		ModelName: "Qwen3-8B", EngineName: llamaLabel, Bundles: []string{"quick-check"}, ReuseServiceID: "svc-user-1",
	})
	if apiErr != nil || task.TaskId != "job-cand-1" {
		t.Fatalf("StartNodeCandidateBenchmark = %+v, err=%+v", task, apiErr)
	}
	if sent := nodeRPCParams[map[string]any](t, peer, remote.MethodJobStart); sent["action"] != "candidate_run" || sent["model_path"] != "/srv/models/Qwen3-8B.gguf" || sent["reuse_service_id"] != "svc-user-1" {
		t.Fatalf("unexpected candidate_run RPC params: %+v", sent)
	}

	emitPeerJSON(hub, "node-bench", remote.EventJobProgress, map[string]any{
		"job_id": "job-cand-1", "task_id": "job-cand-1", "run_id": "run-remote-1",
		"progress": map[string]any{"phase": "formal", "done": 2, "total": int64(4), "cases": []any{}},
		"resources": []map[string]any{{
			"source": map[string]any{"metric": "service_rss", "collector": "psutil", "name": "server_tree", "clock_id": "monotonic_ns", "unit": "bytes", "semantics": "instant"},
			"seq":    1, "utc": "2026-11-29T12:00:05Z", "read_started_ns": 1000, "read_finished_ns": 1001, "phase": "formal", "value": 5368709120.0,
		}},
	})
	waitForRemoteNodeState(t, svc, "node-bench", func(s NodeSnapshot) bool {
		return len(s.Jobs) == 1 && s.Jobs[0].Progress != nil && s.Jobs[0].Progress.Done == 2 && len(s.Jobs[0].Resources) == 1
	})
	if detail, err := svc.NodeRunDetail("node-bench", "job-cand-1"); err != nil || detail.Progress == nil || detail.Progress.Done != 2 || len(detail.Resources) != 1 || detail.Task.RunId == nil || *detail.Task.RunId != "run-remote-1" {
		t.Fatalf("unexpected NodeRunDetail: %+v err=%+v", detail, err)
	}

	emitPeerJSON(hub, "node-bench", remote.EventJobUpdated, map[string]any{
		"job_id": "job-cand-1", "task_id": "job-cand-1", "kind": "run", "state": "done",
		"remote_report_id": "report-job-cand-1", "created_at": "2026-11-29T12:00:00Z", "finished_at": "2026-11-29T12:01:00Z",
	})
	wait(t, func() bool {
		reports, err := svc.AllReports()
		return err == nil && slices.ContainsFunc(reports, func(r UnifiedReportSummary) bool {
			return r.ReportRef == "remote://node-bench/report-job-cand-1" && r.VerifiedFromRaw
		})
	})

	if _, err := svc.StartNodeContextSpeed(ctx, "node-bench", StartContextSpeedRequest{Model: "Qwen3-8B", Engine: vllmLabel, Context: 65536}); err == nil || err.Code != "local_engine_context_speed_unsupported" {
		t.Fatalf("expected local_engine_context_speed_unsupported for vllm, got %+v", err)
	}

	setNodeResponse(peer, remote.MethodJobStart, map[string]any{
		"job_id": "job-speed-1", "task_id": "job-speed-1", "kind": "context_speed", "state": "done", "created_at": "2026-11-29T12:02:00Z",
		"context_speed": map[string]any{
			"display_model": "Qwen3-8B", "display_engine": llamaLabel, "model": "/srv/models/Qwen3-8B.gguf",
			"engine": "/srv/engines/llama-cpp-b8500/llama-server", "context": 65536, "stage": "done", "completed": 5,
		},
	})
	setNodeResponse(peer, remote.MethodJobSpeedResult, loadValidContextSpeedDocument(t))

	if speedTask, err := svc.StartNodeContextSpeed(ctx, "node-bench", StartContextSpeedRequest{Model: "Qwen3-8B", Engine: llamaLabel, Context: 65536}); err != nil || speedTask.TaskId != "job-speed-1" || speedTask.ContextSpeed == nil || speedTask.ContextSpeed.Completed != 5 {
		t.Fatalf("StartNodeContextSpeed failed: task=%+v err=%+v", speedTask, err)
	}
	if res, err := svc.ReadNodeContextSpeed(ctx, "node-bench", "job-speed-1"); err != nil || len(res.Samples) != 5 {
		t.Fatalf("ReadNodeContextSpeed online failed: res=%+v err=%+v", res, err)
	}
	peer.setConnected(false)
	beforeSpeedCalls := len(peer.methodCalls(remote.MethodJobSpeedResult))
	if res, err := svc.ReadNodeContextSpeed(ctx, "node-bench", "job-speed-1"); err != nil || len(res.Samples) != 5 || len(peer.methodCalls(remote.MethodJobSpeedResult)) != beforeSpeedCalls {
		t.Fatalf("ReadNodeContextSpeed offline cache failed: res=%+v err=%+v", res, err)
	}
}

func TestDecodeRemoteJobPreservesModelNameAndNormalizesLiveRunningState(t *testing.T) {
	raw := []byte(`{"job":{"job_id":"job-win-1","kind":"run","state":"starting","queued":false,"preparation_stage":"","bundle":"zh-core","model_name":"Qwen3-8B-Q4_K_M.gguf","engine_name":"llama-cuda","engine_family":"llama-cpp","backend":"cuda","progress":{"done":6,"total":120,"current_case_id":"case-7"}}}`)
	job, err := decodeRemoteJob(raw)
	must(t, err)
	if job.Task.ModelName != "Qwen3-8B-Q4_K_M.gguf" || job.Task.State != "running" {
		t.Fatalf("unexpected decoded job: %+v", job.Task)
	}
}
