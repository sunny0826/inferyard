package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func sweepBase() StandaloneStartRequest {
	return StandaloneStartRequest{PresetName: "daily", Model: "m.gguf", Engine: "llama", ContextSize: 8192, Port: 9000, LANAccess: true, ExtraArgs: strings.Fields("-ctk f16 --keep")}
}

func TestBuildSweepItemsGridAndInvalidCombos(t *testing.T) {
	items, apiErr := BuildSweepItems("llama-cpp", sweepBase(), []SweepAxis{
		{Field: RunParamKVCacheType, Values: []string{"f16", "q8_0", "q4_0"}},
		{Field: RunParamFlashAttn, Values: []string{"on", "off"}},
	}, nil)
	if apiErr != nil || len(items) != 6 {
		t.Fatalf("items %d err %v", len(items), apiErr)
	}
	excluded := 0
	for _, it := range items {
		if it.Status == SweepItemExcluded {
			excluded++
			if it.Reason != SweepExcludeInvalidCombo || it.Values[RunParamFlashAttn] != "off" || it.Values[RunParamKVCacheType] == "f16" {
				t.Errorf("unexpected exclusion %+v", it)
			}
		}
		if it.Request.PresetName != "" || it.Request.Port != 0 || it.Request.LANAccess || it.Request.ContextSize != 8192 {
			t.Errorf("base identity leaked %+v", it.Request)
		}
	}
	if excluded != 2 {
		t.Fatalf("excluded %d", excluded)
	}
	if got := strings.Join(items[2].Request.ExtraArgs, " "); items[2].Values[RunParamKVCacheType] != "q8_0" || items[2].Values[RunParamFlashAttn] != "on" || got != "-fa on -ctk q8_0 -ctv q8_0 --keep" {
		t.Fatalf("item 2 %v %q", items[2].Values, got)
	}
	if got := strings.Join(items[1].Request.ExtraArgs, " "); got != "-fa off -ctk f16 -ctv f16 --keep" {
		t.Fatalf("item 1 %q", got)
	}
}

func TestBuildSweepItemsLimitsAndValidation(t *testing.T) {
	five := []string{"1", "2", "3", "4", "5"}
	if _, apiErr := BuildSweepItems("llama-cpp", sweepBase(), []SweepAxis{{Field: RunParamThreads, Values: five}, {Field: RunParamGPULayers, Values: five}}, nil); apiErr == nil || apiErr.Code != "sweep_too_large" {
		t.Fatalf("25 items accepted: %v", apiErr)
	}
	bad := [][]SweepAxis{
		{{Field: RunParamKVCacheType, Values: []string{"q8_0"}}, {Field: RunParamKVCacheType, Values: []string{"f16"}}},
		{{Field: RunParamFlashAttn, Values: []string{"auto"}}},
		{{Field: RunParamThreads, Values: []string{"4", "4"}}},
		{{Field: RunParamParallelSlots, Values: []string{"2"}}},
		{{Field: RunParamGPULayers, Values: nil}},
	}
	for _, axes := range bad {
		if _, apiErr := BuildSweepItems("llama-cpp", sweepBase(), axes, nil); apiErr == nil || apiErr.Code != "invalid_input" {
			t.Errorf("accepted %+v: %v", axes, apiErr)
		}
	}
	if _, apiErr := BuildSweepItems("vllm", sweepBase(), []SweepAxis{{Field: RunParamKVCacheType, Values: []string{"q8_0"}}}, nil); apiErr == nil {
		t.Fatal("llama axis accepted for vllm")
	}
	if _, apiErr := BuildSweepItems("polystrata", sweepBase(), nil, nil); apiErr == nil || apiErr.Code != "sweep_engine_unsupported" {
		t.Fatalf("polystrata accepted: %v", apiErr)
	}
	limit := int64(16384)
	items, _ := BuildSweepItems("llama-cpp", sweepBase(), []SweepAxis{{Field: SweepAxisContextSize, Values: []string{"8192", "32768"}}}, &limit)
	if items[0].Status != SweepItemPending || items[1].Reason != SweepExcludeContextLimit {
		t.Fatalf("context limit %+v", items)
	}
	vitems, _ := BuildSweepItems("vllm", StandaloneStartRequest{Model: "m", Engine: "v", ContextSize: 4096, ExtraArgs: strings.Fields("--gpu-memory-utilization 0.5")}, []SweepAxis{{Field: RunParamGPUMemoryUtil, Values: []string{"0.8"}}}, nil)
	if got := strings.Join(vitems[0].Request.ExtraArgs, " "); got != "--gpu-memory-utilization 0.8" {
		t.Fatalf("vllm override %q", got)
	}
}

func TestPlanSweepExcludesOverBudgetCombos(t *testing.T) {
	gib := int64(1 << 30)
	hw, _ := json.Marshal(map[string]any{"hardware": map[string]any{"apple_silicon": true, "memory_total_bytes": 16 * gib, "memory_available_bytes": 15 * gib}})
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"big.gguf": 10 * gib}, hw)
	plan, apiErr := s.PlanSweep(SweepPlanRequest{
		Base: StandaloneStartRequest{Model: "big.gguf", Engine: engine, ContextSize: 4096},
		Axes: []SweepAxis{{Field: SweepAxisContextSize, Values: []string{"4096", "32768"}}},
	})
	if apiErr != nil || plan.Family != "llama-cpp" || len(plan.Items) != 2 {
		t.Fatalf("plan %+v err %v", plan, apiErr)
	}
	small, large := plan.Items[0], plan.Items[1]
	if small.Status != SweepItemPending || small.EstimatedGB == nil || *small.EstimatedGB > *small.AvailableGB {
		t.Fatalf("small %+v", small)
	}
	if large.Status != SweepItemExcluded || large.Reason != SweepExcludeMemoryExceeded || *large.EstimatedGB <= *large.AvailableGB {
		t.Fatalf("large %+v", large)
	}
	if _, apiErr := s.PlanSweep(SweepPlanRequest{Base: StandaloneStartRequest{Model: "missing", Engine: engine, ContextSize: 4096}}); apiErr == nil || apiErr.Code != "not_found" {
		t.Fatalf("missing model: %v", apiErr)
	}
}

func TestBuildSweepItemsReviewRegressions(t *testing.T) {
	base := sweepBase()
	base.ExtraArgs = strings.Fields("-ctv q8_0")
	items, _ := BuildSweepItems("llama-cpp", base, []SweepAxis{{Field: RunParamFlashAttn, Values: []string{"off"}}}, nil)
	if items[0].Reason != SweepExcludeInvalidCombo {
		t.Fatalf("base -ctv q8_0 with FA off not excluded: %+v", items[0])
	}
	base.ExtraArgs = strings.Fields("-ctk f32 -ctv f32")
	items, _ = BuildSweepItems("llama-cpp", base, []SweepAxis{{Field: RunParamFlashAttn, Values: []string{"off"}}}, nil)
	if items[0].Status != SweepItemPending {
		t.Fatalf("f32 cache wrongly excluded: %+v", items[0])
	}
	reject := []struct {
		family string
		axes   []SweepAxis
	}{
		{"llama-cpp", nil},
		{"llama-cpp", []SweepAxis{{Field: RunParamThreads, Values: []string{"4", "04"}}}},
		{"vllm", []SweepAxis{{Field: RunParamGPUMemoryUtil, Values: []string{"0.9", "0.90"}}}},
		{"vllm", []SweepAxis{{Field: RunParamKVCacheDtype, Values: []string{"--ctx-size"}}}},
	}
	for _, c := range reject {
		if _, apiErr := BuildSweepItems(c.family, sweepBase(), c.axes, nil); apiErr == nil || apiErr.Code != "invalid_input" {
			t.Errorf("%s %+v accepted: %v", c.family, c.axes, apiErr)
		}
	}
	if _, apiErr := BuildSweepItems("mlx-lm", sweepBase(), []SweepAxis{{Field: SweepAxisContextSize, Values: []string{"4096"}}}, nil); apiErr == nil || apiErr.Code != "sweep_engine_unsupported" {
		t.Fatalf("mlx context axis has no launch effect but was accepted: %v", apiErr)
	}
}

func TestPlanSweepBudgetsLeftoverGPULayersOnGPUPool(t *testing.T) {
	gib := int64(1 << 30)
	hw, _ := json.Marshal(map[string]any{"hardware": map[string]any{
		"memory_total_bytes": 64 * gib, "memory_available_bytes": 60 * gib,
		"gpu": map[string]any{"devices": []map[string]any{{"memory_kind": "dedicated", "memory_total_bytes": 8 * gib, "memory_free_bytes": 8 * gib}}},
	}})
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"big.gguf": 10 * gib}, hw)
	zero := 0
	plan, apiErr := s.PlanSweep(SweepPlanRequest{
		Base: StandaloneStartRequest{Model: "big.gguf", Engine: engine, ContextSize: 4096, GPULayers: &zero, ExtraArgs: []string{"-ngl", "all"}},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4", "8"}}},
	})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	for _, it := range plan.Items {
		if it.Request.GPULayers != nil || it.Params.GPULayers != nil {
			t.Fatalf("leftover -ngl all must clear GPULayers so StartStandalone budgets the same pool: %+v", it.Request)
		}
		if it.Reason != SweepExcludeMemoryExceeded || *it.AvailableGB > 8 {
			t.Fatalf("leftover -ngl all budgeted on host pool: %+v", it)
		}
	}
}

func TestBuildSweepItemsSyncsLeftoverGPULayers(t *testing.T) {
	zero := 0
	cases := []struct {
		gpu   *int
		extra string
		want  *int
	}{
		{&zero, "-ngl", &zero},
		{nil, "-ngl --keep -ngl 0", &zero},
		{&zero, "--gpu-layers=all", nil},
		{&zero, "-ngl|0 ", &zero},
	}
	for _, c := range cases {
		extra := strings.Fields(c.extra)
		if strings.Contains(c.extra, "|") {
			extra = strings.Split(c.extra, "|")
		}
		base := StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 4096, GPULayers: c.gpu, ExtraArgs: extra}
		items, apiErr := BuildSweepItems("llama-cpp", base, []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}}, nil)
		if apiErr != nil {
			t.Fatal(apiErr)
		}
		got := items[0].Request.GPULayers
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%q: GPULayers %v want %v", c.extra, got, c.want)
		}
		before := applyStandaloneArgs(Startup{Family: "llama-cpp"}, base).Args
		after := applyStandaloneArgs(Startup{Family: "llama-cpp"}, items[0].Request).Args
		if strings.Join(before, " ") != strings.Join(strings.Fields(strings.Replace(strings.Join(after, " "), "--threads 4", "", 1)), " ") {
			t.Errorf("%q: gpu launch args changed %v -> %v", c.extra, before, after)
		}
	}
}

func TestSweepVLLMCacheDtypeWhitelistAndFactor(t *testing.T) {
	base := StandaloneStartRequest{Model: "m", Engine: "v", ContextSize: 4096}
	if _, apiErr := BuildSweepItems("vllm", base, []SweepAxis{{Field: RunParamKVCacheDtype, Values: []string{"fp88"}}}, nil); apiErr == nil {
		t.Fatal("fp88 accepted")
	}
	items, apiErr := BuildSweepItems("vllm", base, []SweepAxis{{Field: RunParamKVCacheDtype, Values: []string{"auto", "fp8_e5m2"}}}, nil)
	if apiErr != nil || len(items) != 2 {
		t.Fatalf("whitelist rejected: %v", apiErr)
	}
	if f := ExtraArgsKVFactor("vllm", items[1].Request.ExtraArgs); f != 0.55 {
		t.Fatalf("fp8_e5m2 factor %v", f)
	}
}

func TestRegistryEntryPublicAssetsCarryPath(t *testing.T) {
	e := registryEntry{path: "/models/PQ2_0/model.gguf", model: ModelAsset{Name: "model.gguf", Format: "gguf"}}
	if !IsPrismOnlyGGUF(e.publicModel()) {
		t.Fatal("prism-only model path lost")
	}
	eng := registryEntry{path: "/engines/llama/llama-server", engine: EngineAsset{Name: "llama", Family: "llama-cpp"}}.publicEngine()
	if eng.Path != "/engines/llama/llama-server" {
		t.Fatalf("engine path %q", eng.Path)
	}
}
