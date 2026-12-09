package core

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestComputeBackendNormalizeAndLabel(t *testing.T) {
	for _, tc := range []struct{ raw, norm, class, label string }{
		{"cpu", "cpu", "cpu", "CPU"}, {"CPU", "cpu", "cpu", "CPU"},
		{"llama-server-win-cpu-x64.zip", "cpu", "cpu", "CPU"},
		{"cuda", "cuda", "gpu", "GPU · CUDA"}, {"CUDA 12.8", "cuda", "gpu", "GPU · CUDA"},
		{"CPU / CUDA", "cuda", "gpu", "GPU · CUDA"}, {"Metal / CPU", "metal", "gpu", "GPU · Metal"},
		{"rocm", "hip", "gpu", "GPU · HIP"}, {"vulkan", "vulkan", "gpu", "GPU · Vulkan"},
		{"sycl", "sycl", "gpu", "GPU · SYCL"}, {"", "", "", ""}, {"unknown", "", "", ""},
	} {
		if NormalizeComputeBackend(tc.raw) != tc.norm || ComputeBackendClass(tc.raw) != tc.class || ComputeBackendLabel(tc.raw) != tc.label {
			t.Errorf("%q -> (%q, %q, %q), want (%q, %q, %q)", tc.raw, NormalizeComputeBackend(tc.raw), ComputeBackendClass(tc.raw), ComputeBackendLabel(tc.raw), tc.norm, tc.class, tc.label)
		}
	}
}

func TestBackendFromEligibility(t *testing.T) {
	for _, tc := range []struct {
		el   EngineEligibility
		want string
	}{
		{EngineEligibility{Mode: "cuda"}, "cuda"},
		{EngineEligibility{Modes: map[string]bool{"cpu": true, "metal": true}}, "metal"},
		{EngineEligibility{Modes: map[string]bool{"cpu": true}}, "cpu"},
	} {
		if got := BackendFromEligibility(tc.el); got != tc.want {
			t.Fatalf("BackendFromEligibility(%+v) = %q, want %q", tc.el, got, tc.want)
		}
	}
}

func TestDetectEngineBackendFromLocalDir(t *testing.T) {
	for _, tc := range []struct{ lib, want string }{
		{"libggml-cuda.so", "cuda"}, {"libggml-cpu.so", "cpu"},
	} {
		dir := t.TempDir()
		bin := filepath.Join(dir, "llama-server")
		mustWriteFile(t, bin, []byte("bin"), 0o755)
		mustWriteFile(t, filepath.Join(dir, tc.lib), []byte("so"), 0o644)
		if got := DetectEngineBackend(EngineBackendQuery{Family: "llama-cpp", EnginePath: bin, Name: "llama-server", Platform: "linux/amd64", CheckLocalFS: true}); got != tc.want {
			t.Fatalf("expected %s from %s, got %q", tc.want, tc.lib, got)
		}
	}
}

func TestDetectServiceBackendRespectsZeroGPULayers(t *testing.T) {
	asset := &EngineAsset{Name: "llama-cuda", Family: "llama-cpp", Backend: "cuda"}
	if got := DetectServiceBackend(EngineState{Family: "llama-cpp", GPULayers: ptr(0)}, asset, nil); got != "cpu" {
		t.Fatalf("expected cpu when gpu_layers=0, got %q", got)
	}
	if got := DetectServiceBackend(EngineState{Family: "llama-cpp", GPULayers: ptr(99)}, asset, nil); got != "cuda" {
		t.Fatalf("expected cuda when gpu_layers=99, got %q", got)
	}
}

func TestBackendFromConfigTOML(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "candidate.toml")
	mustWriteFile(t, cfg, []byte("[model]\ndisplay_name = \"Qwen\"\n\n[engine]\nadapter = \"prism\"\nbackend = \"cuda\" # comment\n"), 0o644)
	if got := BackendFromConfigTOML(cfg); got != "cuda" {
		t.Fatalf("expected cuda from candidate.toml, got %q", got)
	}
}

func TestComputeBackendListMultiVariant(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"NVIDIA CUDA / AMD HIP", []string{"cuda", "hip"}},
		{"Metal / CPU", []string{"metal", "cpu"}},
		{"CPU + vllm-metal", []string{"cpu", "metal"}},
	} {
		if got := ComputeBackendList(tc.in); !slices.Equal(got, tc.want) {
			t.Fatalf("ComputeBackendList(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestLlamaCppReadableLabel(t *testing.T) {
	for in, want := range map[string]string{
		"llama-cpp-prism-b12232-f702476": "llama.cpp · PrismML · b12232",
		"prism-b10743-adfffbe":           "llama.cpp · PrismML · b10743",
		"llama-cpp-b6000":                "llama.cpp · b6000",
		"llama-cpp-upstream-v1.0.0":      "llama.cpp · v1.0.0",
		"v1.0.0":                         "llama.cpp · v1.0.0",
		"llama-prism-b10743-2":           "llama.cpp · PrismML · b10743",
		"custom-engine":                  "", "mlx-lm-0.32.2": "", "llama-safe": "",
	} {
		got, ok := llamaCppReadableLabel(in)
		if (want == "" && ok) || (want != "" && (!ok || got != want)) {
			t.Fatalf("%q = (%q, %v), want %q", in, got, ok, want)
		}
	}
}

func TestEngineReadableNameFormatting(t *testing.T) {
	tmp := t.TempDir()
	cudaDir := filepath.Join(tmp, "llama-prism-b10743")
	mustWriteFile(t, filepath.Join(cudaDir, "runtime-receipt.json"), []byte(`{"mode":"cuda","engine_release":"prism-b10743-adfffbe"}`), 0o600)
	for _, tc := range []struct{ path, dir, want string }{
		{filepath.Join(cudaDir, "llama-server.exe"), "", "llama.cpp · PrismML · b10743 · CUDA"},
		{filepath.Join(tmp, "llama-cpp-b6000", "llama-server"), "llama-cpp-b6000", "llama.cpp · b6000"},
		{filepath.Join(tmp, "my-build", "llama-server"), "my-build", "my-build · llama-server"},
		{filepath.Join(tmp, "v1.0.0", "custom-server"), "v1.0.0", "v1.0.0 · custom-server"},
	} {
		if got := engineReadableName(tc.path, tc.dir, ""); got != tc.want {
			t.Fatalf("engineReadableName(%q, %q) = %q, want %q", tc.path, tc.dir, got, tc.want)
		}
	}
}

func TestUnreceiptedAndInstallationLlamaCppNames(t *testing.T) {
	tmp := t.TempDir()
	entries := []registryEntry{
		{path: filepath.Join(tmp, "llama-b11146", "llama-server"), source: "engines"},
		{path: filepath.Join(tmp, "llama-b11147", "bin", "llama-server"), source: "engines"},
		{path: filepath.Join(tmp, "llama-cpp-prism-b12232-f702476", "llama-server"), source: "engines"},
		{path: filepath.Join(tmp, "llama", "llama-server"), source: "engines"},
	}
	nameEntries(entries, true)
	for i, w := range []string{"llama.cpp · b11146", "llama.cpp · b11147", "llama.cpp · PrismML · b12232", "llama · llama-server"} {
		if entries[i].engine.Name != w {
			t.Fatalf("entry[%d].Name = %q, want %q", i, entries[i].engine.Name, w)
		}
	}

	instDir := filepath.Join(tmp, "engine-installations")
	brewInst := filepath.Join(instDir, "llama-cpp-homebrew.json")
	releaseInst := filepath.Join(instDir, "llama-cpp-b11146.json")
	prismInst := filepath.Join(instDir, "llama-cpp-prism.json")
	mustWriteFile(t, brewInst, []byte(`{"family":"llama-cpp","executable":"/opt/homebrew/bin/llama-server","working_directory":"/opt/homebrew/bin"}`), 0o600)
	mustWriteFile(t, releaseInst, []byte(`{"family":"llama-cpp","executable":"/tmp/llama-b11146/bin/llama-server","working_directory":"/tmp/llama-b11146/bin"}`), 0o600)
	mustWriteFile(t, prismInst, []byte(`{"family":"llama-cpp","version":"prism-b12232-f702476","executable":"/tmp/custom/llama-server"}`), 0o600)

	instEntries := installationEntries([]string{brewInst, releaseInst, prismInst})
	nameEntries(instEntries, true)
	for i, w := range []string{"llama.cpp", "llama.cpp · b11146", "llama.cpp · PrismML · b12232"} {
		if instEntries[i].engine.Name != w {
			t.Fatalf("instEntries[%d].Name = %q, want %q", i, instEntries[i].engine.Name, w)
		}
	}
}
