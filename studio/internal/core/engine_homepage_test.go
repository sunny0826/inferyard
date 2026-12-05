package core

import "testing"

func TestEngineFamilyHomepageURL(t *testing.T) {
	cases := []struct {
		name                          string
		family, engine, version, dist string
		want                          string
	}{
		{"upstream llama.cpp", "llama-cpp", "llama.cpp · b12973", "b12973", "ggml-org", "https://github.com/ggml-org/llama.cpp"},
		{"prism fork by version", "llama-cpp", "llama.cpp · PrismML · b12232", "prism-b12232-f702476", "", "https://github.com/PrismML-Eng/llama.cpp"},
		{"prism fork by name", "", "llama-cpp-prism · llama-server", "", "", "https://github.com/PrismML-Eng/llama.cpp"},
		{"prism fork by distribution", "llama-cpp", "llama.cpp · b10743", "b10743", "PrismML", "https://github.com/PrismML-Eng/llama.cpp"},
		{"polystrata", "polystrata", "PolyStrata", "v0.2.20-poly.5", "", "https://github.com/simplexai-labs/PolyStrata"},
		{"mlx-lm", "mlx-lm", "mlx-lm", "0.32.2", "", "https://github.com/ml-explore/mlx-lm"},
		{"ninfer by family id", "ninfer", "NInfer", "0.19.ninfer1", "KVMem", "https://github.com/kvmem/kvmem"},
		{"unknown family", "not-an-engine", "custom", "", "", ""},
	}
	for _, tc := range cases {
		if got := EngineFamilyHomepageURL(tc.family, tc.engine, tc.version, tc.dist); got != tc.want {
			t.Fatalf("%s: EngineFamilyHomepageURL = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestEngineHomepageURLMatchesCatalogReleaseDistribution(t *testing.T) {
	catalog := DefaultEngineCatalog()
	fam, ok := catalog.FamilyByID("llama-cpp")
	if !ok {
		t.Fatal("llama-cpp family missing from default catalog")
	}
	for _, rel := range fam.Releases {
		want := "https://github.com/ggml-org/llama.cpp"
		if IsPrismLlamaEngine("", rel.Version, rel.Distribution) {
			want = "https://github.com/PrismML-Eng/llama.cpp"
		}
		if got := engineHomepageURL(catalog, fam.ID, "", rel.Version, rel.Distribution); got != want {
			t.Fatalf("release %s: homepage = %q, want %q", rel.Version, got, want)
		}
	}
}
