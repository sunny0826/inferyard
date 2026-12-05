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
		{"polystrata", "polystrata", "PolyStrata", "v0.2.20-poly.5", "", "https://github.com/simplexai-labs/PolyStrata"},
		{"mlx-lm", "mlx-lm", "mlx-lm", "0.32.2", "", "https://github.com/ml-explore/mlx-lm"},
		{"unknown family", "not-an-engine", "custom", "", "", ""},
	}
	for _, tc := range cases {
		if got := EngineFamilyHomepageURL(tc.family, tc.engine, tc.version, tc.dist); got != tc.want {
			t.Fatalf("%s: EngineFamilyHomepageURL = %q, want %q", tc.name, got, tc.want)
		}
	}
}
