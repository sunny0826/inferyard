package pages

import (
	"slices"
	"testing"

	"inferyard/studio/internal/core"
)

func TestEngineReleaseMetaShowsPlatformOnceAndKeepsDistinctVariant(t *testing.T) {
	rel := core.EngineRelease{Distribution: "GitHub", Version: "v1.0"}
	platform := core.PlatformLabel("darwin/arm64")
	base := []string{core.DistributionLabel(rel.Distribution), rel.Version, platform}
	for _, variant := range []string{platform, "", "CPU + vllm-metal"} {
		got := engineReleaseMetaParts(rel, core.EnginePlatformBuild{Platform: "darwin/arm64", Variant: variant})
		want := base
		if variant == "CPU + vllm-metal" {
			want = append(want, variant)
		}
		if !slices.Equal(got, want) {
			t.Errorf("variant %q: got %v, want %v", variant, got, want)
		}
	}
}

func TestOrderedEngineRowsGroupsTracksAndNewestFirst(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "llama.cpp · b11146", Family: "llama-cpp", Version: "b11146", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "mlx-lm · 0.32.2", Family: "mlx-lm", Version: "0.32.2", Backend: "metal"},
		{Name: "llama.cpp · b12973", Family: "llama-cpp", Version: "b12973", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "llama.cpp · PrismML · b12232", Family: "llama-cpp", Version: "prism-b12232-f702476", Distribution: "PrismML", Backend: "cpu"},
	}
	got := orderedEngineRows(engines)
	want := []string{"llama.cpp · b12973", "llama.cpp · b11146", "llama.cpp · PrismML · b12232", "mlx-lm · 0.32.2"}
	if len(got) != len(want) {
		t.Fatalf("orderedEngineRows returned %d rows, want %d: %+v", len(got), len(want), got)
	}
	for i, name := range want {
		if got[i].Name != name {
			t.Fatalf("row[%d] = %q, want %q (all: %+v)", i, got[i].Name, name, got)
		}
	}
	if engines[0].Name != "llama.cpp · b11146" {
		t.Fatalf("orderedEngineRows mutated input slice: %+v", engines)
	}
}

func TestEngineTrackKeySeparatesSideBySideLlamaBuilds(t *testing.T) {
	keys := map[string]string{
		"upstream":  engineTrackKey("llama-cpp", "llama.cpp · b12973", "b12973", "ggml-org", "cpu"),
		"prismCPU":  engineTrackKey("llama-cpp", "llama.cpp · PrismML · b12232", "prism-b12232-f702476", "PrismML", "cpu"),
		"prismCUDA": engineTrackKey("llama-cpp", "llama.cpp · PrismML · b12232 · CUDA", "prism-b12232-f702476", "PrismML", "cuda"),
	}
	seen := map[string]string{}
	for label, key := range keys {
		if other, dup := seen[key]; dup {
			t.Fatalf("tracks %s and %s collided on key %q", label, other, key)
		}
		seen[key] = label
	}
}

func TestOrderedEngineRowsVersionSortingIsInputIndependent(t *testing.T) {
	llama := func(name, ver string) core.EngineAsset {
		return core.EngineAsset{Name: name, Family: "llama-cpp", Version: ver, Distribution: "ggml-org", Backend: "cpu"}
	}
	for _, tc := range []struct {
		name    string
		engines []core.EngineAsset
		want    []string
	}{
		{"unparseable last", []core.EngineAsset{llama("A", "b1000"), llama("B", "custom-build"), llama("C", "b2000")}, []string{"C", "A", "B"}},
		{"mixed schemes", []core.EngineAsset{llama("A", "b1000"), llama("B", "v1.0.0"), llama("C", "b2000")}, []string{"B", "C", "A"}},
		{"prerelease labels", []core.EngineAsset{llama("A", "v1.0.0-alpha.1"), llama("B", "v1.0.0-beta.1"), llama("C", "v1.0.0-alpha.2")}, []string{"B", "C", "A"}},
		{"prerelease segment lengths", []core.EngineAsset{llama("A", "v1.0.0-rc"), llama("B", "v1.0.0-rc-hotfix"), llama("C", "v1.0.0-rc.1")}, []string{"B", "C", "A"}},
		{"newer core above older prerelease", []core.EngineAsset{llama("A", "v1.0.0"), llama("B", "v2.0.0-rc.1")}, []string{"B", "A"}},
		{"uppercase V prefix", []core.EngineAsset{llama("A", "v1.0.0"), llama("B", "V2.0.0")}, []string{"B", "A"}},
		{"shorter prerelease label", []core.EngineAsset{llama("A", "v1.0.0-rc"), llama("B", "v1.0.0-rc.1")}, []string{"B", "A"}},
		{"release above its prerelease", []core.EngineAsset{llama("A", "v1.0.0-rc.1"), llama("B", "v1.0.0")}, []string{"B", "A"}},
		{"pep440 candidates", []core.EngineAsset{
			{Name: "A", Family: "mlx-lm", Version: "0.32.2rc1", Backend: "metal"},
			{Name: "B", Family: "mlx-lm", Version: "0.32.2rc2", Backend: "metal"},
		}, []string{"B", "A"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, perm := range permutations(len(tc.engines)) {
				input := make([]core.EngineAsset, len(perm))
				for i, idx := range perm {
					input[i] = tc.engines[idx]
				}
				got := orderedEngineRows(input)
				for i, name := range tc.want {
					if got[i].Name != name {
						t.Fatalf("perm %v: row[%d]=%q want %q (all: %+v)", perm, i, got[i].Name, name, got)
					}
				}
			}
		})
	}
}

func TestEngineVersionKeySemantics(t *testing.T) {
	if cmp := compareEngineVersionKeys(parseEngineVersionKey("v1.0.0"), parseEngineVersionKey("v1.0.0+ci-linux")); cmp != 0 {
		t.Fatalf("build metadata changed ordering: cmp=%d", cmp)
	}
	if cmp := compareEngineVersionKeys(parseEngineVersionKey("v9.0.0"), parseEngineVersionKey("v10.0.0")); cmp >= 0 {
		t.Fatalf("compareEngineVersionKeys(v9.0.0, v10.0.0) = %d, want < 0", cmp)
	}
	if got := parseEngineVersionKey("b12973"); got.class != 1 {
		t.Fatalf("parseEngineVersionKey(b12973).class = %d, want 1", got.class)
	}
}

func permutations(n int) [][]int {
	var out [][]int
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	var rec func(int)
	rec = func(start int) {
		if start == n-1 {
			out = append(out, append([]int(nil), idx...))
			return
		}
		for i := start; i < n; i++ {
			idx[start], idx[i] = idx[i], idx[start]
			rec(start + 1)
			idx[start], idx[i] = idx[i], idx[start]
		}
	}
	rec(0)
	return out
}
