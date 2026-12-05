package pages

import (
	"testing"

	"inferyard/studio/internal/core"
)

func TestStrataWizardAndServiceSelection(t *testing.T) {
	found := false
	for _, option := range localEngineFamilyOptions {
		if option.Value == "strata" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("local engine wizard does not offer Strata")
	}

	s := readyState("services")
	if got := s.serviceParamsEngineFamily("Strata"); got != "strata" {
		t.Fatalf("Strata service family = %q", got)
	}
	if got := serviceParamsFormatKeyForFamily("strata"); got != "services.params.format.strata" {
		t.Fatalf("Strata service format key = %q", got)
	}
	engine := core.EngineAsset{
		Name: "Strata", Family: "strata", Kind: "local_installation",
	}
	model := core.ModelAsset{
		Name: "qwen4-compact", Format: "strata_pack", Available: true,
	}
	s.registry = core.Registry{
		Engines: []core.EngineAsset{engine},
		Models:  []core.ModelAsset{model},
	}
	s.checks = core.EngineCheckOverview{Engines: map[string]core.EngineEligibility{
		engine.Name: {State: core.EngineCheckEligible, Family: "strata"},
	}}
	models := s.compatibleModelsForStandaloneEngine(engine.Name)
	if len(models) != 1 || models[0].Name != model.Name {
		t.Fatalf("Strata service selector omitted prepared config: %+v", models)
	}
}
