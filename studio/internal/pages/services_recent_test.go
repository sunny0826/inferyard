package pages

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func newRecentServicesTestState() *viewState {
	size6G := int64(6 << 30)
	size20G := int64(20 << 30)
	maxCtx := int64(131072)
	s := readyState("services")
	s.serveSupported = true
	s.device = core.DeviceResponse{
		Snapshot: []byte(`{"hardware":{"apple_silicon":true,"memory_total_bytes":25769803776,"memory_available_bytes":17179869184}}`),
	}
	s.registry = core.Registry{
		Engines: []core.EngineAsset{
			{Name: "llama.cpp · Metal", Family: "llama-cpp", Path: "/engines/llama-server"},
			{Name: "mlx-lm · 0.32", Family: "mlx-lm", Path: "/engines/mlx.json"},
		},
		Models: []core.ModelAsset{
			{Name: "Qwen3-14B-Q4_K_M.gguf", Format: "gguf", Available: true, SizeBytes: &size6G, ContextLength: &maxCtx, Path: "/models/Qwen3-14B-Q4_K_M.gguf"},
			{Name: "Qwen3-14B-MLX-4bit", Format: "directory", Available: true, SizeBytes: &size6G, ContextLength: &maxCtx, Path: "/models/Qwen3-14B-MLX-4bit"},
			{Name: "DeepSeek-R1-32B-Q4_K_M.gguf", Format: "gguf", Available: true, SizeBytes: &size20G, ContextLength: &maxCtx, Path: "/models/DeepSeek-R1-32B-Q4_K_M.gguf"},
			{Name: "Gemma-3-12B-Q4_K_M.gguf", Format: "gguf", Available: true, SizeBytes: &size6G, ContextLength: &maxCtx, Path: "/models/Gemma-3-12B-Q4_K_M.gguf"},
			{Name: "Phi-4-Mini-Q4_K_M.gguf", Format: "gguf", Available: true, SizeBytes: &size6G, ContextLength: &maxCtx, Path: "/models/Phi-4-Mini-Q4_K_M.gguf"},
			{Name: "Mistral-7B-Q4_K_M.gguf", Format: "gguf", Available: true, SizeBytes: &size6G, ContextLength: &maxCtx, Path: "/models/Mistral-7B-Q4_K_M.gguf"},
		},
	}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			"llama.cpp · Metal": {State: core.EngineCheckEligible, Family: "llama-cpp"},
			"mlx-lm · 0.32":     {State: core.EngineCheckEligible, Family: "mlx-lm"},
		},
	}
	return s
}

func TestRecentServicesMetadataSiblingPresetAndMissingPrune(t *testing.T) {
	s := newRecentServicesTestState()
	gpuAll := -1
	// Running default preset for Qwen3-14B: should hide default entry while keeping its named preset visible!
	s.managedServices = []core.EngineState{{
		ServiceID:   core.ServiceIDFor("Qwen3-14B-Q4_K_M.gguf", "llama.cpp · Metal"),
		State:       "running",
		Origin:      core.EngineOriginStandalone,
		ModelName:   "Qwen3-14B-Q4_K_M.gguf",
		EngineName:  "llama.cpp · Metal",
		ContextSize: 16384,
		Port:        48857,
		Endpoint:    "http://127.0.0.1:48857",
	}}
	s.engineState = s.managedServices[0]
	now := time.Now().UTC()
	s.recentServices = []core.ServicePreset{
		{
			Model:         "Qwen3-14B-Q4_K_M.gguf",
			Engine:        "llama.cpp · Metal",
			ContextSize:   16384,
			LastStartedAt: now.Add(-30 * time.Minute).Format(time.RFC3339),
		},
		{
			PresetName:    "LongCtx-Q8",
			Model:         "Qwen3-14B-Q4_K_M.gguf",
			Engine:        "llama.cpp · Metal",
			ContextSize:   65536,
			GPULayers:     &gpuAll,
			ExtraArgs:     []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"},
			LastStartedAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
		},
		{
			Model:         "DeepSeek-R1-32B-Q4_K_M.gguf",
			Engine:        "llama.cpp · Metal",
			ContextSize:   32768,
			LastStartedAt: now.Add(-26 * time.Hour).Format(time.RFC3339),
		},
		{
			Model:         "Removed-Old-Model.gguf",
			Engine:        "llama.cpp · Metal",
			ContextSize:   8192,
			LastStartedAt: now.Add(-10 * 24 * time.Hour).Format(time.RFC3339),
		},
	}

	tt := ui.NewTester(s.view, 1280, 1400)
	tt.Frame()

	// Sibling named preset remains visible with tuning chips, relative time, and switch_restart action.
	for _, want := range []string{
		"LongCtx-Q8",
		l10n.TRf("services.recent.chip.kv", "value", "q8_0"),
		l10n.TR("services.recent.chip.flash_attn"),
		l10n.TR("services.recent.sibling_running"),
		l10n.TR("services.recent.badge.model_missing"),
		l10n.TRf("services.recent.action.prune_unavailable", "count", 1),
		l10n.TR("services.recent.time.yesterday"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected recent UI text %q: %v", want, tt.Texts())
		}
	}
	if _, ok := tt.Find(l10n.TR("services.recent.action.switch_restart") + " · Qwen3-14B-Q4_K_M.gguf"); !ok {
		t.Fatalf("expected sibling named preset to expose switch_restart button")
	}
	// Missing model row must not render a disabled start button.
	if _, ok := tt.Find(l10n.TR("services.recent.action.start") + " · Removed-Old-Model.gguf"); ok {
		t.Fatalf("missing model row should not expose Start button")
	}

	// Clicking whole row opens params drawer for that preset.
	click(t, tt, l10n.TR("services.recent.action.params")+" · Qwen3-14B-Q4_K_M.gguf · LongCtx-Q8")
	tt.Frame()
	if !s.serviceParams.open || s.serviceParams.mode != serviceParamsModePreset || s.serviceParams.presetChoice != "LongCtx-Q8" {
		t.Fatalf("clicking recent row body should open params drawer for preset, got %+v", s.serviceParams)
	}
	s.serviceParams.open = false
	tt.Frame()

	// Prune unavailable removes missing model entry cleanly in one click.
	click(t, tt, l10n.TRf("services.recent.action.prune_unavailable", "count", 1))
	tt.Frame()
	if len(s.recentServices) != 3 {
		t.Fatalf("expected unavailable entry pruned (3 remaining), got %+v", s.recentServices)
	}
	if tt.HasText(l10n.TR("services.recent.badge.model_missing")) {
		t.Fatalf("expected model_missing badge gone after prune: %v", tt.Texts())
	}

	// Auto history delete is immediate (no confirm dialog).
	click(t, tt, l10n.TR("services.recent.action.remove")+" · DeepSeek-R1-32B-Q4_K_M.gguf")
	tt.Frame()
	if len(s.recentServices) != 2 || s.pendingDeletePreset != nil {
		t.Fatalf("expected auto history removed immediately without modal: len=%d pending=%+v", len(s.recentServices), s.pendingDeletePreset)
	}

	// Named preset delete requires confirmation modal.
	click(t, tt, l10n.TR("services.recent.action.delete_preset")+" · Qwen3-14B-Q4_K_M.gguf · LongCtx-Q8")
	tt.Frame()
	settleMotion(tt)
	if s.pendingDeletePreset == nil || !tt.HasText(l10n.TR("services.recent.delete_preset.title")) {
		t.Fatalf("expected named preset delete confirmation dialog: pending=%+v texts=%v", s.pendingDeletePreset, tt.Texts())
	}
	click(t, tt, l10n.TR("services.recent.delete_preset.confirm"))
	tt.Frame()
	if len(s.recentServices) != 1 || s.pendingDeletePreset != nil {
		t.Fatalf("expected named preset deleted after confirmation: remaining=%+v pending=%+v", s.recentServices, s.pendingDeletePreset)
	}
}

func TestRecentServicesCollapseThresholdRule(t *testing.T) {
	s := newRecentServicesTestState()
	models := []string{
		"Qwen3-14B-Q4_K_M.gguf",
		"Qwen3-14B-MLX-4bit",
		"Gemma-3-12B-Q4_K_M.gguf",
		"Phi-4-Mini-Q4_K_M.gguf",
		"Mistral-7B-Q4_K_M.gguf",
	}
	for i, m := range models {
		eng := "llama.cpp · Metal"
		if m == "Qwen3-14B-MLX-4bit" {
			eng = "mlx-lm · 0.32"
		}
		s.recentServices = append(s.recentServices, core.ServicePreset{
			Model:         m,
			Engine:        eng,
			ContextSize:   8192,
			LastStartedAt: time.Date(2026, 12, 3, 9-i, 0, 0, 0, time.UTC).Format(time.RFC3339),
		})
	}

	tt := ui.NewTester(s.view, 1280, 1400)
	tt.Frame()
	// Exactly 5 items: never show an awkward "Show 1 more" toggle!
	if tt.HasText(l10n.TRf("services.recent.action.expand_more", "count", 1)) {
		t.Fatalf("5 items should all render without a 'Show 1 more' footer")
	}
	if !tt.HasText("Mistral-7B-Q4_K_M") {
		t.Fatalf("expected 5th item visible when count <= 5: %v", tt.Texts())
	}

	// Add 6th item (> 5): collapses to 4 + "Show 2 more".
	s.recentServices = append(s.recentServices, core.ServicePreset{
		Model:         "DeepSeek-R1-32B-Q4_K_M.gguf",
		Engine:        "llama.cpp · Metal",
		ContextSize:   8192,
		LastStartedAt: "2026-12-01T01:00:00Z",
	})
	tt.Frame()
	expandLabel := l10n.TRf("services.recent.action.expand_more", "count", 2)
	if !tt.HasText(expandLabel) {
		t.Fatalf("expected %q when 6 items exist, texts=%v", expandLabel, tt.Texts())
	}
	if tt.HasText("DeepSeek-R1-32B-Q4_K_M") {
		t.Fatalf("expected 6th item hidden before expanding")
	}

	click(t, tt, expandLabel)
	tt.Frame()
	if !tt.HasText("DeepSeek-R1-32B-Q4_K_M") || !tt.HasText(l10n.TR("services.recent.action.collapse")) {
		t.Fatalf("expected all 6 items and collapse button after expanding: %v", tt.Texts())
	}
}
