package core

import (
	"context"
	"inferyard/studio/internal/remote"
	"testing"
)

func firstNodeServicePreset(svc *Service, nodeID, model, engine string) (ServicePreset, bool) {
	if list := svc.NodeServicePresetsFor(nodeID, model, engine); len(list) > 0 {
		return list[0], true
	}
	return ServicePreset{}, false
}

func TestServicePresetsScopedByNodeIDAndBackwardCompatible(t *testing.T) {
	svc, _ := newNodeTestService(t, newMockRemoteHub())
	mustWriteFile(t, svc.presetsPath(), []byte(`{"version":1,"presets":[{"model":"Qwen3-8B","engine":"llama-cpp (b8000)","context_size":8192,"last_started_at":"2026-01-01T00:00:00Z"}]}`), 0o600)

	if p, ok := firstNodeServicePreset(svc, LocalNodeID, "Qwen3-8B", "llama-cpp (b8000)"); !ok || p.ContextSize != 8192 || p.NodeID != "" {
		t.Fatalf("legacy local preset not loaded: ok=%v preset=%+v", ok, p)
	}
	if _, ok := firstNodeServicePreset(svc, "node-a", "Qwen3-8B", "llama-cpp (b8000)"); ok {
		t.Fatal("local preset leaked into node-a")
	}
	must(t, svc.SaveNodeServicePreset("node-a", ServicePreset{
		Model: "Qwen3-8B", Engine: "llama-cpp (b8000)", Port: 18080, LANAccess: true, ContextSize: 16384,
		GPULayers: ptr(32), ExtraArgs: []string{"--flash-attn", "on"}, LastStartedAt: "2026-01-02T00:00:00Z",
	}))
	must(t, svc.SaveNodeServicePreset("node-b", ServicePreset{
		Model: "Qwen3-8B", Engine: "llama-cpp (b8000)", ContextSize: 32768, LastStartedAt: "2026-01-03T00:00:00Z",
	}))

	if p, ok := firstNodeServicePreset(svc, LocalNodeID, "Qwen3-8B", "llama-cpp (b8000)"); !ok || p.ContextSize != 8192 {
		t.Fatalf("local preset overwritten: ok=%v preset=%+v", ok, p)
	}
	if p, ok := firstNodeServicePreset(svc, "node-a", "Qwen3-8B", "llama-cpp (b8000)"); !ok || p.ContextSize != 16384 || !p.LANAccess || p.Port != 18080 || p.GPULayers == nil || *p.GPULayers != 32 {
		t.Fatalf("unexpected node-a preset: ok=%v preset=%+v", ok, p)
	}
	if p, ok := firstNodeServicePreset(svc, "node-b", "Qwen3-8B", "llama-cpp (b8000)"); !ok || p.ContextSize != 32768 {
		t.Fatalf("unexpected node-b preset: ok=%v preset=%+v", ok, p)
	}
	if len(svc.RecentServices()) != 1 || len(svc.RecentNodeServices("node-a")) != 1 || len(svc.RecentNodeServices("node-b")) != 1 {
		t.Fatalf("preset lists not isolated: local=%d a=%d b=%d", len(svc.RecentServices()), len(svc.RecentNodeServices("node-a")), len(svc.RecentNodeServices("node-b")))
	}
}

func TestStartTargetServiceLifecycleLogsAndExitNotices(t *testing.T) {
	ctx := context.Background()
	svc, hub, peer, _ := newTestNodeEnv(t, "node-svc", "linux/amd64", func(p *mockNodePeer) {
		p.responses[remote.MethodNodeModelRootsGet] = map[string]any{"primary_root": "/srv/models", "extra_roots": []string{}}
		p.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(
			[]map[string]any{{"path": "/srv/models/Qwen3-8B.gguf", "name": "Qwen3-8B", "format": "gguf", "size_bytes": 4096, "architecture": "qwen3", "context_length": 32768, "available": true, "reason": nil}},
			[]map[string]any{{"path": "/srv/engines/llama-cpp-b8000/llama-server", "receipt": "/srv/engines/llama-cpp-b8000/runtime-receipt.json", "family": "llama-cpp", "version": "b8000", "install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 100}},
			map[string]any{"path": "/srv/models", "kind": "models", "disk_usage_bytes": 4096, "disk_free_bytes": 999999},
		)
		p.responses[remote.MethodServiceStart] = map[string]any{
			"service_id": "svc-qwen-1", "status": "starting", "port": 18090, "endpoint_url": "http://127.0.0.1:18090",
			"model": "/srv/models/Qwen3-8B.gguf", "model_name": "Qwen3-8B", "engine": "llama-cpp", "engine_name": "llama-cpp (b8000)",
			"family": "llama-cpp", "context_size": 16384, "lan_access": true, "started_at": 1700000000.0,
		}
		p.responses[remote.MethodServiceLogs] = map[string]any{"service_id": "svc-qwen-1", "logs": "line-1\nline-2"}
		p.responses[remote.MethodServiceStop] = map[string]any{"service_id": "svc-qwen-1", "status": "stopped"}
	})
	waitForRemoteNodeState(t, svc, "node-svc", func(s NodeSnapshot) bool {
		return s.AssetsSnapshot.Parsed != nil && len(s.AssetsSnapshot.Parsed.Engines) == 1
	})

	reg, apiErr := svc.NodeRegistry("node-svc")
	if apiErr != nil || len(reg.Engines) != 1 {
		t.Fatalf("NodeRegistry failed: reg=%+v err=%+v", reg, apiErr)
	}
	engineLabel := reg.Engines[0].Name

	started, apiErr := svc.StartTargetService(ctx, "node-svc", StandaloneStartRequest{
		Model: "Qwen3-8B", Engine: engineLabel, Port: 18090, LANAccess: true, ContextSize: 16384,
		GPULayers: ptr(28), Threads: ptr(8), ExtraArgs: []string{"--ctx-shift"},
	})
	mustAPI(t, apiErr)
	if started.ServiceID != "svc-qwen-1" || started.State != "starting" || started.Origin != EngineOriginStandalone {
		t.Fatalf("unexpected started service state: %+v", started)
	}
	if sent := nodeRPCParams[map[string]any](t, peer, remote.MethodServiceStart); sent["model"] != "/srv/models/Qwen3-8B.gguf" || sent["model_name"] != "Qwen3-8B" ||
		sent["engine"] != "/srv/engines/llama-cpp-b8000/llama-server" || sent["engine_name"] != engineLabel ||
		sent["runtime_receipt"] != "/srv/engines/llama-cpp-b8000/runtime-receipt.json" || sent["lan_access"] != true {
		t.Fatalf("unexpected service.start payload: %+v", sent)
	}
	if preset, ok := firstNodeServicePreset(svc, "node-svc", "Qwen3-8B", engineLabel); !ok || preset.ContextSize != 16384 || !preset.LANAccess {
		t.Fatalf("node preset not saved: ok=%v preset=%+v", ok, preset)
	}

	emitPeerJSON(hub, "node-svc", remote.EventServiceUpdated, map[string]any{
		"service_id": "svc-qwen-1", "status": "running", "port": 18090, "endpoint_url": "http://127.0.0.1:18090",
		"model": "/srv/models/Qwen3-8B.gguf", "model_name": "Qwen3-8B", "engine_name": engineLabel,
		"served_model": "qwen3-8b-instruct", "memory_bytes": int64(5 * 1024 * 1024 * 1024),
	})
	snap := waitForRemoteNodeState(t, svc, "node-svc", func(s NodeSnapshot) bool { return len(s.Services) == 1 && s.Services[0].State == "running" })
	if snap.Services[0].ServedModel != "qwen3-8b-instruct" || snap.Services[0].RuntimeMemoryGB == nil || *snap.Services[0].RuntimeMemoryGB != 5 {
		t.Fatalf("running service runtime fields not decoded: %+v", snap.Services[0])
	}
	if logs, err := svc.TargetServiceLogs(ctx, "node-svc", "svc-qwen-1", 50); err != nil || logs != "line-1\nline-2" {
		t.Fatalf("TargetServiceLogs failed: logs=%q err=%+v", logs, err)
	}

	emitPeerJSON(hub, "node-svc", remote.EventServiceExited, map[string]any{
		"service_id": "svc-qwen-1", "status": "exited", "crashed": true, "model": "/srv/models/Qwen3-8B.gguf",
		"model_name": "Qwen3-8B", "engine": "llama-cpp", "engine_name": engineLabel,
		"exit_code": 137, "finished_at": 1700000100.0, "log_tail": []string{"CUDA error: out of memory"},
	})
	snap = waitForRemoteNodeState(t, svc, "node-svc", func(s NodeSnapshot) bool { return len(s.ExitNotices) == 1 })
	notice := snap.ExitNotices[0]
	if notice.Model != "Qwen3-8B" || notice.Engine != engineLabel || notice.Hint != ExitHintOOM || notice.ExitedAt == "" {
		t.Fatalf("unexpected exit notice decoding: %+v", notice)
	}
	must(t, svc.DismissTargetExitedServiceNotice("node-svc", notice.ID))
	if snap, _ = svc.Node("node-svc"); len(snap.ExitNotices) != 0 {
		t.Fatalf("exit notice was not dismissed: %+v", snap.ExitNotices)
	}
	mustAPI(t, svc.StopTargetServiceAndWait(ctx, "node-svc", "svc-qwen-1"))
}
