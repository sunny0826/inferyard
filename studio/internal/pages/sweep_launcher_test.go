package pages

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func sweepLauncherState() *viewState {
	maxCtx := int64(32768)
	size := int64(4 << 30)
	return &viewState{
		selected: "benchmarks", loaded: true,
		engine: "llama.cpp", model: "tiny.gguf",
		speed: &speedWorkspace{sweep: true},
		registry: core.Registry{
			Engines: []core.EngineAsset{{Name: "llama.cpp", Family: "llama-cpp", Path: "/engines/llama-server"}, {Name: "PolyStrata", Family: "polystrata", Kind: "local_installation"}},
			Models:  []core.ModelAsset{{Name: "tiny.gguf", Format: "gguf", Available: true, SizeBytes: &size, ContextLength: &maxCtx, Path: "/models/tiny.gguf"}},
		},
		recentServices: []core.ServicePreset{{PresetName: "daily", Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 8192, ExtraArgs: []string{"-ctk", "f16", "--keep"}}},
	}
}

func TestSweepLauncherBuildsAxesPlanAndBase(t *testing.T) {
	s := sweepLauncherState()
	l := s.sweepState()
	l.values[core.RunParamKVCacheType] = map[string]bool{"f16": true, "q8_0": true}
	l.values[core.RunParamFlashAttn] = map[string]bool{"off": true}
	axes := s.sweepAxes()
	if len(axes) != 2 || axes[0].Field != core.RunParamFlashAttn || axes[1].Field != core.RunParamKVCacheType || !slices.Equal(axes[1].Values, []string{"f16", "q8_0"}) {
		t.Fatalf("axes %+v", axes)
	}
	s.refreshSweepPlan()
	if l.planErr != nil || l.plan == nil || len(l.plan.Items) != 2 || sweepPendingCount(l.plan) != 1 {
		t.Fatalf("plan %+v err %v", l.plan, l.planErr)
	}
	if excluded := l.plan.Items[1]; excluded.Reason != core.SweepExcludeInvalidCombo {
		t.Fatalf("q8_0 with FA off not excluded: %+v", excluded)
	}
	l.presetChoice, l.tier = "daily", serviceParamsTierMemory
	base := s.sweepBaseRequest()
	if got := strings.Join(base.ExtraArgs, " "); got != "-fa on -ctk q8_0 -ctv q8_0 --keep" || base.ContextSize != 32768 {
		t.Fatalf("tier base %q ctx %d", got, base.ContextSize)
	}
	l.tier = ""
	if got := strings.Join(s.sweepBaseRequest().ExtraArgs, " "); got != "-ctk f16 --keep" {
		t.Fatalf("named preset base %q", got)
	}
	if s.sweepStartBlockReason() == "" {
		t.Fatal("start allowed without environment")
	}
}

func TestSweepLauncherRendersAndBlocksUnsupportedEngine(t *testing.T) {
	s := sweepLauncherState()
	s.sweepState().values[core.SweepAxisContextSize] = map[string]bool{"8192": true, "16384": true}
	tt := ui.NewTester(func(c *ui.Context) { s.sweepSelection(c) }, 1280, 1200)
	tt.Frame()
	if s.sweepState().plan == nil || len(s.sweepState().plan.Items) != 2 {
		t.Fatalf("render did not plan: %+v", s.sweepState().plan)
	}
	s.engine = "PolyStrata"
	tt.Frame()
	if axes := s.sweepAxes(); len(axes) != 0 {
		t.Fatalf("unsupported engine produced axes %+v", axes)
	}
	if opts := sweepAxisOptions(core.SweepAxisContextSize, core.ModelAsset{ContextLength: ptrInt64(16384)}, true); len(opts) == 0 || opts[len(opts)-1].value != "16384" {
		t.Fatalf("context options not clamped: %+v", opts)
	}
}

func ptrInt64(v int64) *int64 { return &v }
