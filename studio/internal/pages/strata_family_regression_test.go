package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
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

func TestStrataAndPolyStrataBrandIcons(t *testing.T) {
	cases := []struct {
		name  string
		dark  bool
		want  *ui.SVG
		color bool
	}{
		{"strata", false, svgBrandStrataLight, true},
		{"strata", true, svgBrandStrataDark, true},
		{"Strata · v0.2.26", false, svgBrandStrataLight, true},
		{"Strata · v0.2.26", true, svgBrandStrataDark, true},
		{"polystrata", false, svgBrandPolyStrata, true},
		{"polystrata", true, svgBrandPolyStrata, true},
		{"PolyStrata · 0.1.0", false, svgBrandPolyStrata, true},
	}
	for _, tc := range cases {
		got, color := resolveBrandEngineIcon(tc.name, tc.dark)
		if got != tc.want || color != tc.color {
			t.Errorf("resolveBrandEngineIcon(%q, dark=%v) = (%v, %v), want (%v, %v)", tc.name, tc.dark, got, color, tc.want, tc.color)
		}
	}
	if got := engineFamilyTitle("strata", "polystrata_server"); got != "Strata" {
		t.Fatalf("engineFamilyTitle(strata) = %q, want %q", got, "Strata")
	}
}
