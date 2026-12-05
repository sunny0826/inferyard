package pages

import (
	"testing"

	"inferyard/studio/internal/core"
)

func TestOrderedEngineRowsGroupsTracksAndNewestFirst(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "llama.cpp · b11146", Family: "llama-cpp", Version: "b11146", Distribution: "ggml-org"},
		{Name: "mlx-lm · 0.32.2", Family: "mlx-lm", Version: "0.32.2"},
		{Name: "llama.cpp · b12973", Family: "llama-cpp", Version: "b12973", Distribution: "ggml-org"},
		{Name: "llama.cpp · PrismML · b12232", Family: "llama-cpp", Version: "prism-b12232-f702476", Distribution: "PrismML"},
	}
	got := orderedEngineRows(engines)
	want := []string{
		"llama.cpp · b12973",
		"llama.cpp · b11146",
		"llama.cpp · PrismML · b12232",
		"mlx-lm · 0.32.2",
	}
	if len(got) != len(want) {
		t.Fatalf("orderedEngineRows returned %d rows, want %d: %+v", len(got), len(want), got)
	}
	for i, name := range want {
		if got[i].Name != name {
			t.Fatalf("row[%d] = %q, want %q (all: %+v)", i, got[i].Name, name, got)
		}
	}
	if engines[0].Name != "llama.cpp · b11146" {
		t.Fatalf("orderedEngineRows mutated the input slice: %+v", engines)
	}
}

func TestEngineTrackKeySeparatesSideBySideLlamaBuilds(t *testing.T) {
	upstream := engineTrackKey("llama-cpp", "llama.cpp · b12973", "b12973", "ggml-org")
	prism := engineTrackKey("llama-cpp", "llama.cpp · PrismML · b12232", "prism-b12232-f702476", "PrismML")
	cuda := engineTrackKey("llama-cpp", "llama-cpp · b8500-cuda", "b8500", "b8500-cuda")
	if upstream == prism || upstream == cuda || prism == cuda {
		t.Fatalf("side-by-side tracks collided: upstream=%q prism=%q cuda=%q", upstream, prism, cuda)
	}
}
