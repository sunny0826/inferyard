package version

import "testing"

func TestSemverAndCLISemverParsing(t *testing.T) {
	v, ok := ParseSemver("v1.2.3")
	if !ok || v.String() != "1.2.3" {
		t.Fatalf("ParseSemver(v1.2.3) = (%+v, %v)", v, ok)
	}
	for _, bad := range []string{"", "1.2", "1.2.3-rc1", "1.2.3+meta", "1.2.3.post1"} {
		if _, ok := ParseSemver(bad); ok {
			t.Fatalf("ParseSemver(%q) unexpectedly succeeded", bad)
		}
	}
	for _, tc := range []struct {
		raw     string
		want    string
		wantPre bool
		wantOK  bool
	}{
		{"0.0.41", "0.0.41", false, true},
		{"v0.0.41+g1234", "0.0.41", false, true},
		{"0.0.41-rc.1", "0.0.41", true, true},
		{"0.0.41rc2", "0.0.41", true, true},
		{"0.0.41.dev3", "0.0.41", true, true},
		{"0.0.41+", "", false, false},
		{"0.0.41-", "", false, false},
	} {
		got, pre, ok := ParseCLISemver(tc.raw)
		if ok != tc.wantOK || pre != tc.wantPre || (ok && got.String() != tc.want) {
			t.Fatalf("ParseCLISemver(%q) = (%v, %v, %v), want (%s, %v, %v)", tc.raw, got, pre, ok, tc.want, tc.wantPre, tc.wantOK)
		}
	}
}

func TestCompareEngineVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b   string
		want   int
		wantOK bool
	}{
		{"0.2.25", "0.2.26", -1, true},
		{"v0.2.26", "0.2.26", 0, true},
		{"0.2.26-rc.1", "0.2.26", -1, true},
		{"0.2.26-rc.2", "0.2.26-rc.10", -1, true},
		{"0.2.26", "0.2.26.post1", -1, true},
		{"b8000", "b8500", -1, true},
		{"prism-b8500", "b8500", 0, true},
		{"b8000", "0.2.26", 0, false},
		{"0.2.26-alpha", "0.2.26-beta", 0, false},
	} {
		got, ok := CompareEngineVersions(tc.a, tc.b)
		if ok != tc.wantOK || got != tc.want {
			t.Fatalf("CompareEngineVersions(%q, %q) = (%d, %v), want (%d, %v)", tc.a, tc.b, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestFamilyWheelAndLlamaOutputHelpers(t *testing.T) {
	if got := NormalizeCatalogFamilyID("", "PolyStrata Engine"); got != "polystrata" {
		t.Fatalf("NormalizeCatalogFamilyID polystrata = %q", got)
	}
	if got := NormalizeCatalogFamilyID("strata"); got != "strata" {
		t.Fatalf("NormalizeCatalogFamilyID strata = %q", got)
	}
	for _, sample := range []string{"omlx", "oMLX", "oMLX · 0.8.5", "/Users/dev/.venvs/omlx/bin/omlx"} {
		if got := NormalizeCatalogFamilyID(sample); got != "omlx" {
			t.Fatalf("NormalizeCatalogFamilyID(%q) = %q, want omlx", sample, got)
		}
	}
	if got := NormalizeCatalogFamilyID("mlx-lm · 0.32.2"); got != "mlx-lm" {
		t.Fatalf("NormalizeCatalogFamilyID mlx-lm = %q", got)
	}
	for _, removed := range []string{"lmstudio", "LM Studio", "lm-studio"} {
		if got := NormalizeCatalogFamilyID(removed); got != "" {
			t.Fatalf("NormalizeCatalogFamilyID(%q) = %q, want empty", removed, got)
		}
	}
	if got := OMLXCacheKey("darwin/arm64", "12"); got != "omlx:darwin/arm64:cp312" {
		t.Fatalf("OMLXCacheKey(darwin/arm64, 12) = %q", got)
	}
	if got := OMLXCacheKey("linux/amd64", "12"); got != "" {
		t.Fatalf("OMLXCacheKey(linux/amd64, 12) = %q, want empty", got)
	}
	if got := ParsePythonMinor("3.12.7"); got != "12" {
		t.Fatalf("ParsePythonMinor = %q", got)
	}
	if !WheelsMatchPythonMinor([]string{"https://example/vllm-0.1-cp310-abi3-macosx_14_0_arm64.whl"}, "12") {
		t.Fatal("expected cp310 abi3 wheel to match Python 3.12")
	}
	if WheelsMatchPythonMinor([]string{"https://example/vllm-0.1-cp313-abi3-macosx_14_0_arm64.whl"}, "12") {
		t.Fatal("expected cp313 abi3 wheel to be rejected for Python 3.12")
	}
	if got := ExtractTagFromReleaseURL("https://github.com/ggml-org/llama.cpp/releases/download/b8700/llama.zip"); got != "b8700" {
		t.Fatalf("ExtractTagFromReleaseURL = %q", got)
	}
	if got := ParseLlamaServerVersionOutput("version: 8650 (abc123)\n"); got != "b8650" {
		t.Fatalf("ParseLlamaServerVersionOutput = %q", got)
	}
}
