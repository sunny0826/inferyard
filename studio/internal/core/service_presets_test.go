package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestServicePresetRejectsPlaintextCredentials(t *testing.T) {
	var calls atomic.Int32
	s, _, model, engine := setupStandaloneTestService(t, true, &calls, nil)
	for _, extra := range [][]string{
		{"--api-key", "secret123"}, {"--api-key=secret123"}, {"--hf-token", "hf_123"}, {"--alias", "sk-live-secret"},
	} {
		err := s.SaveServicePreset(ServicePreset{Model: model, Engine: engine, ContextSize: 8192, ExtraArgs: extra})
		var apiErr *ApiError
		if !errors.As(err, &apiErr) || apiErr.Code != "engine_credentials_forbidden" {
			t.Fatalf("expected engine_credentials_forbidden for %v, got %v", extra, err)
		}
	}
	if got := s.RecentServices(); len(got) != 0 {
		t.Fatalf("expected no presets written when credentials rejected, got %+v", got)
	}
	if _, err := s.StartStandalone(context.Background(), StandaloneStartRequest{
		Model: model, Engine: engine, ContextSize: 8192, ExtraArgs: []string{"--api-key", "secret123"},
	}); err == nil || err.Code != "engine_credentials_forbidden" {
		t.Fatalf("expected StartStandalone engine_credentials_forbidden, got %+v", err)
	}
}

func TestNamedServicePresetsCoexistAndMergeVLLMFlags(t *testing.T) {
	var calls atomic.Int32
	s, _, model, engine := setupStandaloneTestService(t, true, &calls, nil)
	must(t, s.SaveServicePreset(ServicePreset{Model: model, Engine: engine, ContextSize: 16384, LastStartedAt: "2026-11-30T01:00:00Z"}))
	must(t, s.SaveServicePreset(ServicePreset{
		PresetName: "64K Low-Mem", Model: model, Engine: engine, ContextSize: 65536,
		ExtraArgs: []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"}, LastStartedAt: "2026-11-30T02:00:00Z",
	}))
	if all := s.NodeServicePresetsFor(LocalNodeID, model, engine); len(all) != 2 {
		t.Fatalf("expected 2 presets (default + named), got %+v", all)
	}

	merged := applyStandaloneArgs(Startup{
		Family: "vllm", Args: []string{"-m", "vllm.entrypoints.openai.api_server", "--gpu-memory-utilization", "0.40"},
	}, StandaloneStartRequest{
		Model: model, Engine: engine, ContextSize: 32768, ExtraArgs: []string{"--gpu-memory-utilization", "0.90", "--kv-cache-dtype", "fp8"},
	})
	count, found90 := 0, false
	for i, arg := range merged.Args {
		if arg == "--gpu-memory-utilization" {
			count++
			found90 = found90 || (i+1 < len(merged.Args) && merged.Args[i+1] == "0.90")
		}
	}
	if count != 1 || !found90 {
		t.Fatalf("expected single replaced --gpu-memory-utilization 0.90, got %v", merged.Args)
	}

	bRaw := s.CheckServiceMemoryBudgetForRequest(StandaloneStartRequest{Model: model, Engine: engine, ContextSize: 65536})
	bQ8 := s.CheckServiceMemoryBudgetForRequest(StandaloneStartRequest{Model: model, Engine: engine, ContextSize: 65536, ExtraArgs: []string{"-ctk", "q8_0", "-ctv", "q8_0"}})
	if bRaw.EstimatedGB > 0 && !(bQ8.EstimatedGB < bRaw.EstimatedGB) {
		t.Fatalf("expected Q8_0 KV flags to reduce EstimatedGB: q8=%v raw=%v", bQ8.EstimatedGB, bRaw.EstimatedGB)
	}
}

func TestDeleteAndPruneServicePresetsNodeAndNamedIsolation(t *testing.T) {
	var calls atomic.Int32
	s, _, model, engine := setupStandaloneTestService(t, true, &calls, nil)
	must(t, s.SaveServicePreset(ServicePreset{Model: model, Engine: engine, ContextSize: 16384, LastStartedAt: "2026-12-01T01:00:00Z"}))
	must(t, s.SaveServicePreset(ServicePreset{PresetName: "64K Q8", Model: model, Engine: engine, ContextSize: 65536, LastStartedAt: "2026-12-01T02:00:00Z"}))
	must(t, s.SaveServicePreset(ServicePreset{Model: "Removed-Model.gguf", Engine: engine, ContextSize: 8192, LastStartedAt: "2026-12-01T00:30:00Z"}))
	must(t, s.SaveNodeServicePreset("node-remote-1", ServicePreset{Model: model, Engine: engine, ContextSize: 32768, LastStartedAt: "2026-12-01T03:00:00Z"}))

	must(t, s.DeleteNodeServicePreset(LocalNodeID, model, engine, ""))
	if len(s.RecentServices()) != 2 || len(s.RecentNodeServices("node-remote-1")) != 1 {
		t.Fatalf("unexpected preset isolation after default delete")
	}
	removed, err := s.DeleteNodeServicePresets(LocalNodeID, []ServicePresetKey{
		{Model: "Removed-Model.gguf", Engine: engine}, {Model: "Nonexistent.gguf", Engine: engine},
	})
	if err != nil || removed != 1 {
		t.Fatalf("DeleteNodeServicePresets = (%d, %v), want (1, nil)", removed, err)
	}
	if local := s.RecentServices(); len(local) != 1 || local[0].PresetName != "64K Q8" {
		t.Fatalf("expected only named preset remaining, got %+v", local)
	}
	must(t, s.DeleteNodeServicePreset(LocalNodeID, model, engine, "64K Q8"))
	if len(s.RecentServices()) != 0 {
		t.Fatalf("expected 0 local presets remaining, got %+v", s.RecentServices())
	}
}

func TestLANAccessDefaultLoopbackAndExplicitWildcard(t *testing.T) {
	s, workspace, engine := setupMultiServiceTestEnv(t, map[string]int64{"model-local.gguf": 4, "model-lan.gguf": 4}, nil)
	if _, err := s.StartStandalone(context.Background(), StandaloneStartRequest{
		Model: "model-local.gguf", Engine: engine, ContextSize: 4096, ExtraArgs: []string{"--host", "0.0.0.0"},
	}); err == nil || err.Code != "engine_host_not_loopback" {
		t.Fatalf("expected engine_host_not_loopback when LANAccess=false, got %+v", err)
	}

	stLocal, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "model-local.gguf", Engine: engine, ContextSize: 4096})
	mustAPI(t, apiErr)
	stLocal = waitManagedServiceState(t, s, stLocal.ServiceID, "running")
	if stLocal.LANAccess || !strings.HasPrefix(stLocal.Endpoint, "http://127.0.0.1:") {
		t.Fatalf("expected loopback endpoint for LANAccess=false, got %+v", stLocal)
	}

	stLAN, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "model-lan.gguf", Engine: engine, ContextSize: 4096, LANAccess: true})
	mustAPI(t, apiErr)
	stLAN = waitManagedServiceState(t, s, stLAN.ServiceID, "running")
	if !stLAN.LANAccess || !strings.HasPrefix(stLAN.Endpoint, "http://0.0.0.0:") {
		t.Fatalf("expected 0.0.0.0 endpoint for LANAccess=true, got %+v", stLAN)
	}
	if presets := s.NodeServicePresetsFor(LocalNodeID, "model-lan.gguf", engine); len(presets) == 0 || !presets[0].LANAccess {
		t.Fatalf("expected LANAccess=true persisted in ServicePreset, got %+v", presets)
	}
	rawOwner, err := os.ReadFile(serviceOwnerPath(workspace, stLAN.ServiceID))
	must(t, err)
	var owner engineOwner
	if err := json.Unmarshal(rawOwner, &owner); err != nil || !owner.LANAccess {
		t.Fatalf("expected LANAccess=true in owner file, got %+v err=%v", owner, err)
	}

	tmpDir := t.TempDir()
	origCfg := filepath.Join(tmpDir, "template.json")
	mustWriteFile(t, origCfg, []byte(`{"host":"127.0.0.1","port":8080,"model_name":"demo"}`), 0o600)
	updated, lanErr := applyLANAccess(Startup{Family: "polystrata", Endpoint: "http://127.0.0.1:8080", Args: []string{"--config", origCfg}}, tmpDir, true)
	mustAPI(t, lanErr)
	if origBytes, _ := os.ReadFile(origCfg); !strings.Contains(string(origBytes), `"127.0.0.1"`) {
		t.Fatalf("original polystrata config was mutated: %s", string(origBytes))
	}
	lanCfgPath, _, _ := findConfigArg(updated.Args)
	if lanCfgPath == origCfg || lanCfgPath == "" {
		t.Fatalf("expected copied LAN config path, got %q", lanCfgPath)
	}
	if lanBytes, _ := os.ReadFile(lanCfgPath); !strings.Contains(string(lanBytes), `"0.0.0.0"`) {
		t.Fatalf("expected copied polystrata config host 0.0.0.0, got %s", string(lanBytes))
	}
}

func TestProcessPortReservationPreventsCrossServiceCollision(t *testing.T) {
	svcA := &Service{engineRuntime: engineRuntime{reservedPorts: map[int]bool{}, services: map[string]*engineEntry{}}}
	svcB := &Service{engineRuntime: engineRuntime{reservedPorts: map[int]bool{}, services: map[string]*engineEntry{}}}
	portA, apiErr := svcA.reserveStandalonePort("127.0.0.1", 0)
	if apiErr != nil || portA <= 0 {
		t.Fatalf("svcA reserveStandalonePort failed: port=%d err=%+v", portA, apiErr)
	}
	defer svcA.releaseReservedPort(portA)
	portB, apiErr := svcB.reserveStandalonePort("127.0.0.1", 0)
	if apiErr != nil || portB <= 0 || portA == portB {
		t.Fatalf("svcB reserveStandalonePort failed or collided: a=%d b=%d err=%+v", portA, portB, apiErr)
	}
	defer svcB.releaseReservedPort(portB)
	if chosen, err := ChooseFreePortExcluding("127.0.0.1", portA, nil); err != nil || chosen == portA || chosen == portB {
		t.Fatalf("ChooseFreePortExcluding returned reserved port %d (held: %d, %d) err=%v", chosen, portA, portB, err)
	}
	svcA.releaseReservedPort(portA)
	if !svcB.tryReservePort("127.0.0.1", portA) {
		t.Fatalf("expected port %d to become reservable again after release", portA)
	}
	svcB.releaseReservedPort(portA)
}
