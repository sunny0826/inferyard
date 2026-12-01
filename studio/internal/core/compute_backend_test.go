package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestComputeBackendNormalizeAndLabel(t *testing.T) {
	cases := []struct {
		raw   string
		norm  string
		class string
		label string
	}{
		{"cpu", "cpu", "cpu", "CPU"},
		{"CPU", "cpu", "cpu", "CPU"},
		{"llama-server-win-cpu-x64.zip", "cpu", "cpu", "CPU"},
		{"cuda", "cuda", "gpu", "GPU · CUDA"},
		{"CUDA 12.8", "cuda", "gpu", "GPU · CUDA"},
		{"CPU / CUDA", "cuda", "gpu", "GPU · CUDA"},
		{"Metal / CPU", "metal", "gpu", "GPU · Metal"},
		{"rocm", "hip", "gpu", "GPU · HIP"},
		{"vulkan", "vulkan", "gpu", "GPU · Vulkan"},
		{"sycl", "sycl", "gpu", "GPU · SYCL"},
		{"", "", "", ""},
		{"unknown", "", "", ""},
	}
	for _, tc := range cases {
		if got := NormalizeComputeBackend(tc.raw); got != tc.norm {
			t.Errorf("NormalizeComputeBackend(%q) = %q, want %q", tc.raw, got, tc.norm)
		}
		if got := ComputeBackendClass(tc.raw); got != tc.class {
			t.Errorf("ComputeBackendClass(%q) = %q, want %q", tc.raw, got, tc.class)
		}
		if got := ComputeBackendLabel(tc.raw); got != tc.label {
			t.Errorf("ComputeBackendLabel(%q) = %q, want %q", tc.raw, got, tc.label)
		}
	}
}

func TestBackendFromEligibility(t *testing.T) {
	if got := BackendFromEligibility(EngineEligibility{Mode: "cuda"}); got != "cuda" {
		t.Fatalf("expected cuda from Mode, got %q", got)
	}
	if got := BackendFromEligibility(EngineEligibility{Modes: map[string]bool{"cpu": true, "metal": true}}); got != "metal" {
		t.Fatalf("expected metal from Modes, got %q", got)
	}
	if got := BackendFromEligibility(EngineEligibility{Modes: map[string]bool{"cpu": true}}); got != "cpu" {
		t.Fatalf("expected cpu from Modes, got %q", got)
	}
}

func TestDetectEngineBackendFromLocalDir(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "llama-server")
	if err := os.WriteFile(bin, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "libggml-cuda.so"), []byte("so"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DetectEngineBackend("llama-cpp", bin, "llama-server", "", "", "linux/amd64", true); got != "cuda" {
		t.Fatalf("expected cuda from libggml-cuda.so, got %q", got)
	}

	cpuDir := t.TempDir()
	cpuBin := filepath.Join(cpuDir, "llama-server")
	if err := os.WriteFile(cpuBin, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cpuDir, "libggml-cpu.so"), []byte("so"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DetectEngineBackend("llama-cpp", cpuBin, "llama-server", "", "", "linux/amd64", true); got != "cpu" {
		t.Fatalf("expected cpu from libggml-cpu.so, got %q", got)
	}
}

func TestDetectServiceBackendRespectsZeroGPULayers(t *testing.T) {
	zero := 0
	all := 99
	asset := &EngineAsset{Name: "llama-cuda", Family: "llama-cpp", Backend: "cuda"}
	if got := DetectServiceBackend(EngineState{Family: "llama-cpp", GPULayers: &zero}, asset, nil); got != "cpu" {
		t.Fatalf("expected cpu when gpu_layers=0, got %q", got)
	}
	if got := DetectServiceBackend(EngineState{Family: "llama-cpp", GPULayers: &all}, asset, nil); got != "cuda" {
		t.Fatalf("expected cuda when gpu_layers=99, got %q", got)
	}
}

func TestBackendFromConfigTOML(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "candidate.toml")
	content := "[model]\ndisplay_name = \"Qwen\"\n\n[engine]\nadapter = \"prism\"\nbackend = \"cuda\" # comment\n"
	if err := os.WriteFile(cfg, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := BackendFromConfigTOML(cfg); got != "cuda" {
		t.Fatalf("expected cuda from candidate.toml, got %q", got)
	}
}

func TestComputeBackendListMultiVariant(t *testing.T) {
	got := ComputeBackendList("NVIDIA CUDA / AMD HIP")
	if len(got) != 2 || got[0] != "cuda" || got[1] != "hip" {
		t.Fatalf("expected [cuda hip], got %v", got)
	}
	got = ComputeBackendList("Metal / CPU")
	if len(got) != 2 || got[0] != "metal" || got[1] != "cpu" {
		t.Fatalf("expected [metal cpu], got %v", got)
	}
	got = ComputeBackendList("CPU + vllm-metal")
	if len(got) != 2 || got[0] != "cpu" || got[1] != "metal" {
		t.Fatalf("expected [cpu metal], got %v", got)
	}
}
