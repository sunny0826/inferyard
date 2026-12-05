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

func TestOrderedEngineRowsIsTransitiveWithMixedVersionSchemes(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "llama-cpp", Version: "b1000", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "B", Family: "llama-cpp", Version: "v1.0.0", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "C", Family: "llama-cpp", Version: "b2000", Distribution: "ggml-org", Backend: "cpu"},
	}
	want := []string{"B", "C", "A"}
	for _, perm := range permutations(3) {
		input := make([]core.EngineAsset, len(perm))
		for i, idx := range perm {
			input[i] = engines[idx]
		}
		got := orderedEngineRows(input)
		for i, name := range want {
			if got[i].Name != name {
				t.Fatalf("input order %v: row[%d] = %q, want %q (all: %+v)", perm, i, got[i].Name, name, got)
			}
		}
	}
}

func TestOrderedEngineRowsIsTransitiveAcrossPrereleaseLabels(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "llama-cpp", Version: "v1.0.0-alpha.1", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "B", Family: "llama-cpp", Version: "v1.0.0-beta.1", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "C", Family: "llama-cpp", Version: "v1.0.0-alpha.2", Distribution: "ggml-org", Backend: "cpu"},
	}
	// alpha and beta are different literal labels, so they form separate groups
	// ordered by label; inside the alpha group alpha.2 sorts above alpha.1.
	want := []string{"C", "A", "B"}
	for _, perm := range permutations(3) {
		input := make([]core.EngineAsset, len(perm))
		for i, idx := range perm {
			input[i] = engines[idx]
		}
		got := orderedEngineRows(input)
		for i, name := range want {
			if got[i].Name != name {
				t.Fatalf("input order %v: row[%d] = %q, want %q (all: %+v)", perm, i, got[i].Name, name, got)
			}
		}
	}
}

func TestEngineVersionShapeIgnoresBuildMetadata(t *testing.T) {
	if got, want := engineVersionShape("v1.0.0+ci-linux"), "1-semver"; got != want {
		t.Fatalf("engineVersionShape(v1.0.0+ci-linux) = %q, want %q", got, want)
	}
	if got, want := engineVersionShape("v1.0.0-alpha.1+ci-linux"), "1-semver.l:alpha.n"; got != want {
		t.Fatalf("engineVersionShape(v1.0.0-alpha.1+ci-linux) = %q, want %q", got, want)
	}
}

func TestOrderedEngineRowsPutsNewerCoreAboveOlderPrerelease(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "llama-cpp", Version: "v1.0.0", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "B", Family: "llama-cpp", Version: "v2.0.0-rc.1", Distribution: "ggml-org", Backend: "cpu"},
	}
	want := []string{"B", "A"}
	for _, perm := range permutations(2) {
		input := make([]core.EngineAsset, len(perm))
		for i, idx := range perm {
			input[i] = engines[idx]
		}
		got := orderedEngineRows(input)
		for i, name := range want {
			if got[i].Name != name {
				t.Fatalf("input order %v: row[%d] = %q, want %q (all: %+v)", perm, i, got[i].Name, name, got)
			}
		}
	}
}

func TestEngineSemverCoreComparesNumerically(t *testing.T) {
	low, okLow := engineSemverCore("v9.0.0")
	high, okHigh := engineSemverCore("v10.0.0")
	if !okLow || !okHigh {
		t.Fatalf("engineSemverCore failed: okLow=%v okHigh=%v", okLow, okHigh)
	}
	if cmp := compareSemverCore(low, high); cmp >= 0 {
		t.Fatalf("compareSemverCore(v9.0.0, v10.0.0) = %d, want < 0", cmp)
	}
	if _, ok := engineSemverCore("b12973"); ok {
		t.Fatal("engineSemverCore accepted a build number")
	}
}

func TestOrderedEngineRowsHandlesUppercasePrefixAndShorterPrerelease(t *testing.T) {
	cases := []struct {
		name    string
		engines []core.EngineAsset
		want    []string
	}{
		{
			name: "uppercase V prefix",
			engines: []core.EngineAsset{
				{Name: "A", Family: "llama-cpp", Version: "v1.0.0", Distribution: "ggml-org", Backend: "cpu"},
				{Name: "B", Family: "llama-cpp", Version: "V2.0.0", Distribution: "ggml-org", Backend: "cpu"},
			},
			want: []string{"B", "A"},
		},
		{
			name: "shorter prerelease label",
			engines: []core.EngineAsset{
				{Name: "A", Family: "llama-cpp", Version: "v1.0.0-rc", Distribution: "ggml-org", Backend: "cpu"},
				{Name: "B", Family: "llama-cpp", Version: "v1.0.0-rc.1", Distribution: "ggml-org", Backend: "cpu"},
			},
			want: []string{"B", "A"},
		},
	}
	for _, tc := range cases {
		for _, perm := range permutations(len(tc.engines)) {
			input := make([]core.EngineAsset, len(perm))
			for i, idx := range perm {
				input[i] = tc.engines[idx]
			}
			got := orderedEngineRows(input)
			for i, name := range tc.want {
				if got[i].Name != name {
					t.Fatalf("%s: input order %v: row[%d] = %q, want %q (all: %+v)", tc.name, perm, i, got[i].Name, name, got)
				}
			}
		}
	}
}

func permutations(n int) [][]int {
	var out [][]int
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	var recurse func(start int)
	recurse = func(start int) {
		if start == n-1 {
			out = append(out, append([]int(nil), idx...))
			return
		}
		for i := start; i < n; i++ {
			idx[start], idx[i] = idx[i], idx[start]
			recurse(start + 1)
			idx[start], idx[i] = idx[i], idx[start]
		}
	}
	recurse(0)
	return out
}
