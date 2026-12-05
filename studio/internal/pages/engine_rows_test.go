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

// assertOrderIsInputIndependent asserts every permutation of engines produces
// the same row order, which is what a total display order guarantees.
func assertOrderIsInputIndependent(t *testing.T, label string, engines []core.EngineAsset, want []string) {
	t.Helper()
	for _, perm := range permutations(len(engines)) {
		input := make([]core.EngineAsset, len(perm))
		for i, idx := range perm {
			input[i] = engines[idx]
		}
		got := orderedEngineRows(input)
		for i, name := range want {
			if got[i].Name != name {
				t.Fatalf("%s: input order %v: row[%d] = %q, want %q (all: %+v)", label, perm, i, got[i].Name, name, got)
			}
		}
	}
}

func TestOrderedEngineRowsKeepsUnparseableVersionsLast(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "llama-cpp", Version: "b1000", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "B", Family: "llama-cpp", Version: "custom-build", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "C", Family: "llama-cpp", Version: "b2000", Distribution: "ggml-org", Backend: "cpu"},
	}
	assertOrderIsInputIndependent(t, "unparseable last", engines, []string{"C", "A", "B"})
}

func TestOrderedEngineRowsOrdersMixedVersionSchemes(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "llama-cpp", Version: "b1000", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "B", Family: "llama-cpp", Version: "v1.0.0", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "C", Family: "llama-cpp", Version: "b2000", Distribution: "ggml-org", Backend: "cpu"},
	}
	assertOrderIsInputIndependent(t, "mixed schemes", engines, []string{"B", "C", "A"})
}

func TestOrderedEngineRowsOrdersPrereleaseLabels(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "llama-cpp", Version: "v1.0.0-alpha.1", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "B", Family: "llama-cpp", Version: "v1.0.0-beta.1", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "C", Family: "llama-cpp", Version: "v1.0.0-alpha.2", Distribution: "ggml-org", Backend: "cpu"},
	}
	assertOrderIsInputIndependent(t, "prerelease labels", engines, []string{"B", "C", "A"})
}

func TestOrderedEngineRowsOrdersPrereleaseSegmentsOfDifferentLength(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "llama-cpp", Version: "v1.0.0-rc", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "B", Family: "llama-cpp", Version: "v1.0.0-rc-hotfix", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "C", Family: "llama-cpp", Version: "v1.0.0-rc.1", Distribution: "ggml-org", Backend: "cpu"},
	}
	// SemVer precedence: a shorter prefix ranks lowest, and within "rc" a numeric
	// segment ("1") ranks below an alphanumeric one ("hotfix").
	assertOrderIsInputIndependent(t, "prerelease segment lengths", engines, []string{"B", "C", "A"})
}

func TestOrderedEngineRowsPutsNewerCoreAboveOlderPrerelease(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "llama-cpp", Version: "v1.0.0", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "B", Family: "llama-cpp", Version: "v2.0.0-rc.1", Distribution: "ggml-org", Backend: "cpu"},
	}
	assertOrderIsInputIndependent(t, "newer core above older prerelease", engines, []string{"B", "A"})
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
		assertOrderIsInputIndependent(t, tc.name, tc.engines, tc.want)
	}
}

func TestEngineVersionKeyIgnoresBuildMetadata(t *testing.T) {
	plain := parseEngineVersionKey("v1.0.0")
	withMeta := parseEngineVersionKey("v1.0.0+ci-linux")
	if cmp := compareEngineVersionKeys(plain, withMeta); cmp != 0 {
		t.Fatalf("build metadata changed ordering: cmp=%d", cmp)
	}
}

func TestEngineVersionKeyComparesNumerically(t *testing.T) {
	low := parseEngineVersionKey("v9.0.0")
	high := parseEngineVersionKey("v10.0.0")
	if cmp := compareEngineVersionKeys(low, high); cmp >= 0 {
		t.Fatalf("compareEngineVersionKeys(v9.0.0, v10.0.0) = %d, want > 0 means newer first; got older first", cmp)
	}
	if got := parseEngineVersionKey("b12973"); got.class != 1 {
		t.Fatalf("parseEngineVersionKey(b12973).class = %d, want 1", got.class)
	}
}

func TestOrderedEngineRowsRanksReleaseAboveItsPrerelease(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "llama-cpp", Version: "v1.0.0-rc.1", Distribution: "ggml-org", Backend: "cpu"},
		{Name: "B", Family: "llama-cpp", Version: "v1.0.0", Distribution: "ggml-org", Backend: "cpu"},
	}
	assertOrderIsInputIndependent(t, "release above its prerelease", engines, []string{"B", "A"})
}

func TestOrderedEngineRowsOrdersPep440Candidates(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "A", Family: "mlx-lm", Version: "0.32.2rc1", Backend: "metal"},
		{Name: "B", Family: "mlx-lm", Version: "0.32.2rc2", Backend: "metal"},
	}
	assertOrderIsInputIndependent(t, "pep440 candidates", engines, []string{"B", "A"})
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
