package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func loadValidContextSpeedDocument(t *testing.T) json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "inferyard", "testdata", "context_speed_contract.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string `json:"name"`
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
	peer := newMockNodePeer("node-bench", "linux/amd64")
	peer.responses[remote.MethodNodeModelRootsGet] = map[string]any{
		"primary_root": "/srv/models",
		"extra_roots":  []string{},
	}
	peer.responses[remote.MethodNodeAssetsScan] = map[string]any{
		"definition": "asset-scan.v1",
		"models": []map[string]any{
			{
				"path":           "/srv/models/Qwen3-8B.gguf",
				"name":           "Qwen3-8B",
				"format":         "gguf",
				"size_bytes":     4096,
				"context_length": 131072,
				"available":      true,
				"reason":         nil,
			},
		},
		"engines": []map[string]any{
			{
				"path":         "/srv/engines/llama-cpp-b8500/llama-server",
				"receipt":      "/srv/engines/llama-cpp-b8500/engine-prepare.json",
				"family":       "llama-cpp",
				"version":      "b8500",
				"install_mode": "binary",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  100,
			},
			{
				"path":         "/srv/engines/vllm-env/installation.json",
				"receipt":      "/srv/engines/vllm-env/installation.json",
				"family":       "vllm",
				"version":      "0.8.0",
				"install_mode": "managed_venv",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  90,
			},
		},
		"roots":              []map[string]any{{"path": "/srv/models", "kind": "models", "disk_usage_bytes": 4096, "disk_free_bytes": 999999}},
		"total_model_bytes":  4096,
		"model_requests_sent": 0,
	}
	peer.responses[remote.MethodJobStart] = map[string]any{
		"job_id":            "job-cand-1",
		"task_id":           "job-cand-1",
		"kind":              "run",
		"state":             "starting",
		"preparation_stage": "preparing",
		"bundle":            "quick-check",
		"created_at":        "2026-11-29T12:00:00Z",
	}
	setRemoteReportResponse(peer, makeRemoteReportRaw(t, "run-remote-1", "Qwen3-8B", 72.5))

	hub := newMockRemoteHub()
	hub.peers[peer.NodeID()] = peer
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "node-bench", func(snap NodeSnapshot) bool {
		return snap.AssetsSnapshot.Parsed != nil && len(snap.AssetsSnapshot.Parsed.Engines) == 2
	})

	reg, apiErr := svc.NodeRegistry("node-bench")
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	llamaLabel := reg.Engines[0].Name
	vllmLabel := reg.Engines[1].Name

	task, apiErr := svc.StartNodeCandidateBenchmark(context.Background(), "node-bench", RemoteCandidateBenchmarkRequest{
		ModelName:      "Qwen3-8B",
		EngineName:     llamaLabel,
		Bundles:        []string{"quick-check"},
		ReuseServiceID: "svc-user-1",
	})
	if apiErr != nil || task.TaskId != "job-cand-1" {
		t.Fatalf("StartNodeCandidateBenchmark = %+v, err=%+v", task, apiErr)
	}
	calls := peer.methodCalls(remote.MethodJobStart)
	var sent map[string]any
	if err := json.Unmarshal(calls[0].Params, &sent); err != nil {
		t.Fatal(err)
	}
	if sent["action"] != "candidate_run" || sent["model_path"] != "/srv/models/Qwen3-8B.gguf" || sent["reuse_service_id"] != "svc-user-1" {
		t.Fatalf("unexpected candidate_run RPC params: %+v", sent)
	}

	// Stream job.progress with live resource samples.
	rssVal := 5368709120.0
	total := int64(4)
	progPayload, _ := json.Marshal(map[string]any{
		"job_id":  "job-cand-1",
		"task_id": "job-cand-1",
		"run_id":  "run-remote-1",
		"progress": map[string]any{
			"phase": "formal",
			"done":  2,
			"total": total,
			"cases": []any{},
		},
		"resources": []map[string]any{
			{
				"source": map[string]any{
					"metric": "service_rss", "collector": "psutil", "name": "server_tree",
					"clock_id": "monotonic_ns", "unit": "bytes", "semantics": "instant",
				},
				"seq":              1,
				"utc":              "2026-11-29T12:00:05Z",
				"read_started_ns":  1000,
				"read_finished_ns": 1001,
				"phase":            "formal",
				"value":            rssVal,
			},
		},
	})
	hub.events <- remote.HubEvent{
		Type:      remote.HubEventPeerEvent,
		NodeID:    "node-bench",
		EventName: remote.EventJobProgress,
		Payload:   progPayload,
	}
	waitForRemoteNodeState(t, svc, "node-bench", func(s NodeSnapshot) bool {
		return len(s.Jobs) == 1 && s.Jobs[0].Progress != nil && s.Jobs[0].Progress.Done == 2 && len(s.Jobs[0].Resources) == 1
	})

	detail, apiErr := svc.NodeRunDetail("node-bench", "job-cand-1")
	if apiErr != nil || detail.Progress == nil || detail.Progress.Done != 2 || len(detail.Resources) != 1 || detail.Task.RunId == nil || *detail.Task.RunId != "run-remote-1" {
		t.Fatalf("unexpected NodeRunDetail: %+v err=%+v", detail, apiErr)
	}

	// Transition to done with remote_report_id -> auto SyncNodeReport imports studio.json!
	donePayload, _ := json.Marshal(map[string]any{
		"job_id":           "job-cand-1",
		"task_id":          "job-cand-1",
		"kind":             "run",
		"state":            "done",
		"remote_report_id": "report-job-cand-1",
		"created_at":       "2026-11-29T12:00:00Z",
		"finished_at":      "2026-11-29T12:01:00Z",
	})
	hub.events <- remote.HubEvent{
		Type:      remote.HubEventPeerEvent,
		NodeID:    "node-bench",
		EventName: remote.EventJobUpdated,
		Payload:   donePayload,
	}

	deadline := time.Now().Add(3 * time.Second)
	imported := false
	for time.Now().Before(deadline) {
		reports, err := svc.AllReports()
		if err == nil {
			for _, rep := range reports {
				if rep.ReportRef == "remote://node-bench/report-job-cand-1" && rep.VerifiedFromRaw {
					imported = true
					break
				}
			}
		}
		if imported {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !imported {
		t.Fatal("completed remote candidate_run did not auto-sync remote report into Studio cache")
	}

	// Context Speed: reject managed_venv installation, accept binary llama-cpp, cache offline.
	if _, err := svc.StartNodeContextSpeed(context.Background(), "node-bench", StartContextSpeedRequest{
		Model: "Qwen3-8B", Engine: vllmLabel, Context: 65536,
	}); err == nil || err.Code != "local_engine_context_speed_unsupported" {
		t.Fatalf("expected local_engine_context_speed_unsupported for vllm, got %+v", err)
	}

	peer.responses[remote.MethodJobStart] = map[string]any{
		"job_id":     "job-speed-1",
		"task_id":    "job-speed-1",
		"kind":       "context_speed",
		"state":      "done",
		"created_at": "2026-11-29T12:02:00Z",
		"context_speed": map[string]any{
			"display_model":  "Qwen3-8B",
			"display_engine": llamaLabel,
			"model":          "/srv/models/Qwen3-8B.gguf",
			"engine":         "/srv/engines/llama-cpp-b8500/llama-server",
			"context":        65536,
			"stage":          "done",
			"completed":      5,
		},
	}
	peer.responses[remote.MethodJobSpeedResult] = loadValidContextSpeedDocument(t)

	speedTask, apiErr := svc.StartNodeContextSpeed(context.Background(), "node-bench", StartContextSpeedRequest{
		Model: "Qwen3-8B", Engine: llamaLabel, Context: 65536,
	})
	if apiErr != nil || speedTask.TaskId != "job-speed-1" || speedTask.ContextSpeed == nil || speedTask.ContextSpeed.Completed != 5 {
		t.Fatalf("StartNodeContextSpeed failed: task=%+v err=%+v", speedTask, apiErr)
	}

	resOnline, apiErr := svc.ReadNodeContextSpeed(context.Background(), "node-bench", "job-speed-1")
	if apiErr != nil || len(resOnline.Samples) != 5 {
		t.Fatalf("ReadNodeContextSpeed online failed: res=%+v err=%+v", resOnline, apiErr)
	}

	// Disconnect peer and verify offline cache hit without extra RPC calls.
	peer.mu.Lock()
	peer.connected = false
	peer.mu.Unlock()
	beforeSpeedCalls := len(peer.methodCalls(remote.MethodJobSpeedResult))
	resOffline, apiErr := svc.ReadNodeContextSpeed(context.Background(), "node-bench", "job-speed-1")
	if apiErr != nil || len(resOffline.Samples) != 5 || len(peer.methodCalls(remote.MethodJobSpeedResult)) != beforeSpeedCalls {
		t.Fatalf("ReadNodeContextSpeed offline cache failed: res=%+v err=%+v", resOffline, apiErr)
	}
}

func TestDecodeRemoteJobPreservesModelNameAndNormalizesLiveRunningState(t *testing.T) {
	raw := []byte(`{
		"job": {
			"job_id": "job-win-1",
			"kind": "run",
			"state": "starting",
			"queued": false,
			"preparation_stage": "",
			"bundle": "zh-core",
			"model_name": "Qwen3-8B-Q4_K_M.gguf",
			"engine_name": "llama-cuda",
			"engine_family": "llama-cpp",
			"backend": "cuda",
			"progress": {"done": 6, "total": 120, "current_case_id": "case-7"}
		}
	}`)
	job, err := decodeRemoteJob(raw)
	if err != nil {
		t.Fatalf("decodeRemoteJob failed: %v", err)
	}
	if job.Task.ModelName != "Qwen3-8B-Q4_K_M.gguf" {
		t.Fatalf("ModelName = %q, want Qwen3-8B-Q4_K_M.gguf", job.Task.ModelName)
	}
	if job.Task.State != "running" {
		t.Fatalf("State = %q, want running when live progress is active", job.Task.State)
	}
}
