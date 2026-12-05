package pages

import (
	"testing"

	"inferyard/studio/internal/core"
)

func TestOrderedEngineRowsGroupsTracksAndNewestFirst(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "llama.cpp · b11146", Family: "llama-cpp", Version: "b11146", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "mlx-lm · 0.32.2", Family: "mlx-lm", Version: "0.32.2", Backend: "metal"},
		{Name: "llama.cpp · b12973", Family: "llama-cpp", Version: "b12973", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "llama.cpp · PrismML · b12232", Family: "llama-cpp", Version: "prism-b12232-f702476", Distribution: "PrismML", Backend: "cpu"},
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
	upstream := engineTrackKey("llama-cpp", "llama.cpp · b12973", "b12973", "ggml-org", "cpu")
	prismCPU := engineTrackKey("llama-cpp", "llama.cpp · PrismML · b12232", "prism-b12232-f702476", "PrismML", "cpu")
	prismCUDA := engineTrackKey("llama-cpp", "llama.cpp · PrismML · b12232 · CUDA", "prism-b12232-f702476", "PrismML", "cuda")
	keys := map[string]string{"upstream": upstream, "prismCPU": prismCPU, "prismCUDA": prismCUDA}
	seen := map[string]string{}
	for label, key := range keys {
		if other, dup := seen[key]; dup {
			t.Fatalf("tracks %s and %s collided on key %q", label, other, key)
		}
		seen[key] = label
	}
}

func TestOrderedEngineRowsKeepsUnparseableVersionsLast(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "llama-cpp", Version: "b1000", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "B", Family: "llama-cpp", Version: "custom-build", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "C", Family: "llama-cpp", Version: "b2000", Distribution: "ggml-org", Backend: "cpu"},
	}
	got := orderedEngineRows(engines)
	want := []string{"C", "A", "B"}
	for i, name := range want {
		if got[i].Name != name {
			t.Fatalf("row[%d] = %q, want %q (all: %+v)", i, got[i].Name, name, got)
		}
	}
}
