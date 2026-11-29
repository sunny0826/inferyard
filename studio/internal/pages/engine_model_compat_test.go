package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestMlxLMStandalonePairingAndContextReuse(t *testing.T) {
	dirModel := core.ModelAsset{Name: "Qwen3-4B-MLX", Path: "/models/Qwen3-4B-MLX", Format: "directory", Available: true}
	ggufModel := core.ModelAsset{Name: "Qwen3-4B.gguf", Path: "/models/Qwen3-4B.gguf", Format: "gguf", Available: true}
	mlxEng := core.EngineAsset{Name: "mlx-lm · 0.32.2", Family: "mlx-lm", Kind: "local_installation", Path: "/ws/engines/mlx-lm-0.32.2/installation.json"}
	llamaEng := core.EngineAsset{Name: "llama-prism", Family: "llama-cpp", Path: "/ws/engines/llama-prism/llama-server"}

	s := readyState("library")
	s.serveSupported = true
	s.engine = mlxEng.Name
	s.registry = core.Registry{
		Models:  []core.ModelAsset{dirModel, ggufModel},
		Engines: []core.EngineAsset{llamaEng, mlxEng},
	}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			llamaEng.Name: {State: core.EngineCheckEligible, Family: "llama-cpp"},
			mlxEng.Name:   {State: core.EngineCheckEligible, Family: "mlx-lm"},
		},
	}

	opts := s.standaloneEngineOptions(dirModel)
	if len(opts) != 1 || opts[0].Value != mlxEng.Name {
		t.Fatalf("expected mlx-lm standalone option for directory model, got %+v", opts)
	}
	s.openStandaloneDrawer(dirModel, false)
	if !s.standalone.drawerOpen || s.standalone.engineName != mlxEng.Name {
		t.Fatalf("expected standalone drawer to select %q, got %+v", mlxEng.Name, s.standalone)
	}

	// Upstream mlx_lm.server standalone service is not directly reused for formal benchmarks; it triggers handoff instead.
	s.managedServices = []core.EngineState{{
		ServiceID:   core.ServiceIDFor(dirModel.Name, mlxEng.Name),
		State:       "running",
		Origin:      core.EngineOriginStandalone,
		Family:      "mlx-lm",
		EngineName:  mlxEng.Name,
		ModelName:   dirModel.Name,
		Model:       dirModel.Path,
		Pid:         4242,
		Port:        18080,
		ContextSize: 4096,
	}}
	if _, ok := s.reusableStandaloneService(dirModel.Name, mlxEng.Name); ok {
		t.Fatal("expected mlx-lm standalone service to require handoff rather than direct benchmark reuse")
	}
	if !s.standaloneRunningForBenchmarkConflict() {
		t.Fatal("expected active mlx-lm standalone service to trigger benchmark conflict handoff")
	}

	// Without a compatible engine for strata_pack, model row Start button disables cleanly with no_engine tooltip.
	strataModel := core.ModelAsset{Name: "pack-only", Format: "strata_pack", Available: true}
	tt := ui.NewTester(func(c *ui.Context) {
		s.renderModelStandalonePrimaryAction(c, strataModel)
	}, 800, 200)
	tt.Frame()
	startLabel := l10n.TR("models.serve.action.start") + " · " + strataModel.Name
	btn, found := tt.AccessByRole(ui.RoleButton, startLabel)
	if !found || !btn.Disabled || btn.Description != l10n.TR("models.serve.drawer.no_engine") {
		t.Fatalf("expected incompatible model start button disabled with no_engine reason, got found=%v btn=%+v", found, btn)
	}
}
