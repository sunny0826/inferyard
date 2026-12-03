package core

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestServicePresetRejectsPlaintextCredentials(t *testing.T) {
	var calls atomic.Int32
	s, _, model, engine := setupStandaloneTestService(t, true, &calls, nil)

	forbidden := [][]string{
		{"--api-key", "secret123"},
		{"--api-key=secret123"},
		{"--hf-token", "hf_123"},
		{"--alias", "sk-live-secret"},
	}
	for _, extra := range forbidden {
		err := s.SaveServicePreset(ServicePreset{
			Model:       model,
			Engine:      engine,
			ContextSize: 8192,
			ExtraArgs:   extra,
		})
		var apiErr *ApiError
		if !errors.As(err, &apiErr) || apiErr.Code != "engine_credentials_forbidden" {
			t.Fatalf("expected engine_credentials_forbidden for %v, got %v", extra, err)
		}
	}
	if got := s.RecentServices(); len(got) != 0 {
		t.Fatalf("expected no presets written when credentials rejected, got %+v", got)
	}

	if _, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{
		Model:       model,
		Engine:      engine,
		ContextSize: 8192,
		ExtraArgs:   []string{"--api-key", "secret123"},
	}); apiErr == nil || apiErr.Code != "engine_credentials_forbidden" {
		t.Fatalf("expected StartStandalone engine_credentials_forbidden, got %+v", apiErr)
	}
}

func TestNamedServicePresetsCoexistAndMergeVLLMFlags(t *testing.T) {
	var calls atomic.Int32
	s, _, model, engine := setupStandaloneTestService(t, true, &calls, nil)

	if err := s.SaveServicePreset(ServicePreset{
		Model:         model,
		Engine:        engine,
		ContextSize:   16384,
		LastStartedAt: "2026-11-30T01:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveServicePreset(ServicePreset{
		PresetName:    "64K Low-Mem",
		Model:         model,
		Engine:        engine,
		ContextSize:   65536,
		ExtraArgs:     []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"},
		LastStartedAt: "2026-11-30T02:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	all := s.NodeServicePresetsFor(LocalNodeID, model, engine)
	if len(all) != 2 {
		t.Fatalf("expected 2 presets (default + named), got %+v", all)
	}

	merged := applyStandaloneArgs(Startup{
		Family: "vllm",
		Args:   []string{"-m", "vllm.entrypoints.openai.api_server", "--gpu-memory-utilization", "0.20"},
	}, StandaloneStartRequest{
		Model:       model,
		Engine:      engine,
		ContextSize: 32768,
		ExtraArgs:   []string{"--gpu-memory-utilization", "0.90", "--kv-cache-dtype", "fp8"},
	})
	count := 0
	found90 := false
	for i, arg := range merged.Args {
		if arg == "--gpu-memory-utilization" {
			count++
			if i+1 < len(merged.Args) && merged.Args[i+1] == "0.90" {
				found90 = true
			}
		}
	}
	if count != 1 || !found90 {
		t.Fatalf("expected single replaced --gpu-memory-utilization 0.90, got %v", merged.Args)
	}

	// Verify KV-aware memory budget parity in core.CheckServiceMemoryBudgetForRequest.
	bRaw := s.CheckServiceMemoryBudgetForRequest(StandaloneStartRequest{
		Model:       model,
		Engine:      engine,
		ContextSize: 65536,
	})
	bQ8 := s.CheckServiceMemoryBudgetForRequest(StandaloneStartRequest{
		Model:       model,
		Engine:      engine,
		ContextSize: 65536,
		ExtraArgs:   []string{"-ctk", "q8_0", "-ctv", "q8_0"},
	})
	if bRaw.EstimatedGB > 0 && !(bQ8.EstimatedGB < bRaw.EstimatedGB) {
		t.Fatalf("expected Q8_0 KV flags to reduce core EstimatedGB: q8=%v raw=%v", bQ8.EstimatedGB, bRaw.EstimatedGB)
	}
}

func TestDeleteAndPruneServicePresetsNodeAndNamedIsolation(t *testing.T) {
	var calls atomic.Int32
	s, _, model, engine := setupStandaloneTestService(t, true, &calls, nil)

	if err := s.SaveServicePreset(ServicePreset{
		Model: model, Engine: engine, ContextSize: 16384, LastStartedAt: "2026-12-01T01:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveServicePreset(ServicePreset{
		PresetName: "64K Q8", Model: model, Engine: engine, ContextSize: 65536, LastStartedAt: "2026-12-01T02:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveServicePreset(ServicePreset{
		Model: "Removed-Model.gguf", Engine: engine, ContextSize: 8192, LastStartedAt: "2026-12-01T00:30:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveNodeServicePreset("node-remote-1", ServicePreset{
		Model: model, Engine: engine, ContextSize: 32768, LastStartedAt: "2026-12-01T03:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	// Deleting default local preset must preserve local named preset and remote node preset.
	if err := s.DeleteServicePreset(model, engine, ""); err != nil {
		t.Fatalf("DeleteServicePreset default failed: %v", err)
	}
	local := s.RecentServices()
	if len(local) != 2 {
		t.Fatalf("expected 2 local presets remaining, got %+v", local)
	}
	if got := s.RecentNodeServices("node-remote-1"); len(got) != 1 {
		t.Fatalf("expected remote node preset untouched, got %+v", got)
	}

	// Batch prune removes only matching local entries and returns exact count.
	removed, err := s.DeleteNodeServicePresets(LocalNodeID, []ServicePresetKey{
		{Model: "Removed-Model.gguf", Engine: engine, PresetName: ""},
		{Model: "Nonexistent.gguf", Engine: engine, PresetName: ""},
	})
	if err != nil {
		t.Fatalf("DeleteNodeServicePresets failed: %v", err)
	}
	if removed != 1 {
		t.Fatalf("expected removed=1, got %d", removed)
	}
	local = s.RecentServices()
	if len(local) != 1 || local[0].PresetName != "64K Q8" {
		t.Fatalf("expected only named preset remaining, got %+v", local)
	}

	// Deleting named preset succeeds cleanly and leaves file valid.
	if err := s.DeleteServicePreset(model, engine, "64K Q8"); err != nil {
		t.Fatalf("DeleteServicePreset named failed: %v", err)
	}
	if len(s.RecentServices()) != 0 {
		t.Fatalf("expected 0 local presets remaining, got %+v", s.RecentServices())
	}
}
