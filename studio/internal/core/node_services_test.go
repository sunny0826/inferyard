package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"os"
	"path/filepath"
	"testing"
)

func TestServicePresetsScopedByNodeIDAndBackwardCompatible(t *testing.T) {
	hub := newMockRemoteHub()
	svc, _ := newNodeTestService(t, hub)

	legacyRaw := `{
  "version": 1,
  "presets": [
    {
      "model": "Qwen3-8B",
      "engine": "llama-cpp (b8000)",
      "context_size": 8192,
      "last_started_at": "2026-01-01T00:00:00Z"
    }
  ]
}`
	if err := os.MkdirAll(filepath.Dir(svc.presetsPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svc.presetsPath(), []byte(legacyRaw), 0o600); err != nil {
		t.Fatal(err)
	}

	localPreset, ok := svc.ServicePresetFor("Qwen3-8B", "llama-cpp (b8000)")
	if !ok || localPreset.ContextSize != 8192 || localPreset.NodeID != "" {
		t.Fatalf("legacy local preset not loaded: ok=%v preset=%+v", ok, localPreset)
	}
	if _, ok := svc.NodeServicePresetFor("node-a", "Qwen3-8B", "llama-cpp (b8000)"); ok {
		t.Fatal("local preset leaked into node-a")
	}

	gpuLayersA := 32
	if err := svc.SaveNodeServicePreset("node-a", ServicePreset{
		Model:         "Qwen3-8B",
		Engine:        "llama-cpp (b8000)",
		Port:          18080,
		LANAccess:     true,
		ContextSize:   16384,
		GPULayers:     &gpuLayersA,
		ExtraArgs:     []string{"--flash-attn", "on"},
		LastStartedAt: "2026-01-02T00:00:00Z",
	}); err != nil {
		t.Fatalf("SaveNodeServicePreset node-a failed: %v", err)
	}
	if err := svc.SaveNodeServicePreset("node-b", ServicePreset{
		Model:         "Qwen3-8B",
		Engine:        "llama-cpp (b8000)",
		ContextSize:   32768,
		LastStartedAt: "2026-01-03T00:00:00Z",
	}); err != nil {
		t.Fatalf("SaveNodeServicePreset node-b failed: %v", err)
	}

	gotLocal, ok := svc.ServicePresetFor("Qwen3-8B", "llama-cpp (b8000)")
	if !ok || gotLocal.ContextSize != 8192 {
		t.Fatalf("local preset overwritten by remote preset: ok=%v preset=%+v", ok, gotLocal)
	}
	gotA, ok := svc.NodeServicePresetFor("node-a", "Qwen3-8B", "llama-cpp (b8000)")
	if !ok || gotA.ContextSize != 16384 || !gotA.LANAccess || gotA.Port != 18080 || gotA.GPULayers == nil || *gotA.GPULayers != 32 {
		t.Fatalf("unexpected node-a preset: ok=%v preset=%+v", ok, gotA)
	}
	gotB, ok := svc.NodeServicePresetFor("node-b", "Qwen3-8B", "llama-cpp (b8000)")
	if !ok || gotB.ContextSize != 32768 {
		t.Fatalf("unexpected node-b preset: ok=%v preset=%+v", ok, gotB)
	}
	if len(svc.RecentServices()) != 1 || len(svc.RecentNodeServices("node-a")) != 1 || len(svc.RecentNodeServices("node-b")) != 1 {
		t.Fatalf("preset lists not isolated: local=%d a=%d b=%d",
			len(svc.RecentServices()), len(svc.RecentNodeServices("node-a")), len(svc.RecentNodeServices("node-b")))
	}
}

func TestStartTargetServiceLifecycleLogsAndExitNotices(t *testing.T) {
	peer := newMockNodePeer("node-svc", "linux/amd64")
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
				"architecture":   "qwen3",
				"context_length": 32768,
				"available":      true,
				"reason":         nil,
			},
		},
		"engines": []map[string]any{
			{
				"path":         "/srv/engines/llama-cpp-b8000/llama-server",
				"receipt":      "/srv/engines/llama-cpp-b8000/runtime-receipt.json",
				"family":       "llama-cpp",
				"version":      "b8000",
				"install_mode": "binary",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  100,
			},
		},
		"roots": []map[string]any{
			{
				"path":             "/srv/models",
				"kind":             "models",
				"disk_usage_bytes": 4096,
				"disk_free_bytes":  999999,
			},
		},
		"total_model_bytes":   4096,
		"model_requests_sent": 0,
	}
	peer.responses[remote.MethodServiceStart] = map[string]any{
		"service_id":   "svc-qwen-1",
		"status":       "starting",
		"port":         18090,
		"endpoint_url": "http://127.0.0.1:18090",
		"model":        "/srv/models/Qwen3-8B.gguf",
		"model_name":   "Qwen3-8B",
		"engine":       "llama-cpp",
		"engine_name":  "llama-cpp (b8000)",
		"family":       "llama-cpp",
		"context_size": 16384,
		"lan_access":   true,
		"started_at":   1700000000.0,
	}
	peer.responses[remote.MethodServiceLogs] = map[string]any{
		"service_id": "svc-qwen-1",
		"logs":       "line-1\nline-2",
	}
	peer.responses[remote.MethodServiceStop] = map[string]any{
		"service_id": "svc-qwen-1",
		"status":     "stopped",
	}

	hub := newMockRemoteHub()
	hub.peers[peer.NodeID()] = peer
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "node-svc", func(snap NodeSnapshot) bool {
		return snap.AssetsSnapshot.Parsed != nil && len(snap.AssetsSnapshot.Parsed.Engines) == 1
	})

	reg, apiErr := svc.NodeRegistry("node-svc")
	if apiErr != nil || len(reg.Engines) != 1 {
		t.Fatalf("NodeRegistry failed: reg=%+v err=%+v", reg, apiErr)
	}
	engineLabel := reg.Engines[0].Name

	gpuLayers := 28
	threads := 8
	started, apiErr := svc.StartTargetService(context.Background(), "node-svc", StandaloneStartRequest{
		Model:       "Qwen3-8B",
		Engine:      engineLabel,
		Port:        18090,
		LANAccess:   true,
		ContextSize: 16384,
		GPULayers:   &gpuLayers,
		Threads:     &threads,
		ExtraArgs:   []string{"--ctx-shift"},
	})
	if apiErr != nil {
		t.Fatalf("StartTargetService failed: %+v", apiErr)
	}
	if started.ServiceID != "svc-qwen-1" || started.State != "starting" || started.Origin != EngineOriginStandalone {
		t.Fatalf("unexpected started service state: %+v", started)
	}

	calls := peer.methodCalls(remote.MethodServiceStart)
	if len(calls) != 1 {
		t.Fatalf("expected 1 service.start call, got %d", len(calls))
	}
	var sent map[string]any
	if err := json.Unmarshal(calls[0].Params, &sent); err != nil {
		t.Fatal(err)
	}
	if sent["model"] != "/srv/models/Qwen3-8B.gguf" || sent["model_name"] != "Qwen3-8B" ||
		sent["engine"] != "/srv/engines/llama-cpp-b8000/llama-server" || sent["engine_name"] != engineLabel ||
		sent["runtime_receipt"] != "/srv/engines/llama-cpp-b8000/runtime-receipt.json" || sent["lan_access"] != true {
		t.Fatalf("unexpected service.start payload: %+v", sent)
	}

	if preset, ok := svc.NodeServicePresetFor("node-svc", "Qwen3-8B", engineLabel); !ok || preset.ContextSize != 16384 || !preset.LANAccess {
		t.Fatalf("node preset was not saved after start: ok=%v preset=%+v", ok, preset)
	}

	// Simulate transition to running with memory_bytes and served_model.
	runningPayload, _ := json.Marshal(map[string]any{
		"service_id":   "svc-qwen-1",
		"status":       "running",
		"port":         18090,
		"endpoint_url": "http://127.0.0.1:18090",
		"model":        "/srv/models/Qwen3-8B.gguf",
		"model_name":   "Qwen3-8B",
		"engine_name":  engineLabel,
		"served_model": "qwen3-8b-instruct",
		"memory_bytes": int64(5 * 1024 * 1024 * 1024),
	})
	hub.events <- remote.HubEvent{
		Type:      remote.HubEventPeerEvent,
		NodeID:    "node-svc",
		EventName: remote.EventServiceUpdated,
		Payload:   runningPayload,
	}
	snap := waitForRemoteNodeState(t, svc, "node-svc", func(s NodeSnapshot) bool {
		return len(s.Services) == 1 && s.Services[0].State == "running"
	})
	if snap.Services[0].ServedModel != "qwen3-8b-instruct" || snap.Services[0].RuntimeMemoryGB == nil || *snap.Services[0].RuntimeMemoryGB != 5 {
		t.Fatalf("running service runtime fields not decoded: %+v", snap.Services[0])
	}

	logs, apiErr := svc.TargetServiceLogs(context.Background(), "node-svc", "svc-qwen-1", 50)
	if apiErr != nil || logs != "line-1\nline-2" {
		t.Fatalf("TargetServiceLogs failed: logs=%q err=%+v", logs, apiErr)
	}

	// Simulate unexpected OOM exit notice and dismissal.
	exitPayload, _ := json.Marshal(map[string]any{
		"service_id":  "svc-qwen-1",
		"status":      "exited",
		"crashed":     true,
		"model":       "/srv/models/Qwen3-8B.gguf",
		"model_name":  "Qwen3-8B",
		"engine":      "llama-cpp",
		"engine_name": engineLabel,
		"exit_code":   137,
		"finished_at": 1700000100.0,
		"log_tail":    []string{"CUDA error: out of memory"},
	})
	hub.events <- remote.HubEvent{
		Type:      remote.HubEventPeerEvent,
		NodeID:    "node-svc",
		EventName: remote.EventServiceExited,
		Payload:   exitPayload,
	}
	snap = waitForRemoteNodeState(t, svc, "node-svc", func(s NodeSnapshot) bool {
		return len(s.ExitNotices) == 1
	})
	notice := snap.ExitNotices[0]
	if notice.Model != "Qwen3-8B" || notice.Engine != engineLabel || notice.Hint != ExitHintOOM || notice.ExitedAt == "" {
		t.Fatalf("unexpected exit notice decoding: %+v", notice)
	}
	if err := svc.DismissTargetExitedServiceNotice("node-svc", notice.ID); err != nil {
		t.Fatalf("DismissTargetExitedServiceNotice failed: %v", err)
	}
	snap, _ = svc.Node("node-svc")
	if len(snap.ExitNotices) != 0 {
		t.Fatalf("exit notice was not dismissed: %+v", snap.ExitNotices)
	}

	if apiErr := svc.StopTargetServiceAndWait(context.Background(), "node-svc", "svc-qwen-1"); apiErr != nil {
		t.Fatalf("StopTargetServiceAndWait failed: %+v", apiErr)
	}
}
