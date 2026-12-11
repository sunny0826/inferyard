package remotenode

import (
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/adapters"
)

func TestResolveFallbackBackendAndNGL(t *testing.T) {
	cases := []struct {
		name         string
		system       string
		selectedMode string
		libs         []string
		wantBackend  string
		wantNGL      string
	}{
		{
			name:         "linux_nvidia_static_or_fake_binary_requests_cuda_offload",
			system:       "Linux",
			selectedMode: "cuda",
			wantBackend:  "cuda",
			wantNGL:      "999",
		},
		{
			name:         "linux_nvidia_cuda_build_requests_cuda_offload",
			system:       "Linux",
			selectedMode: "cuda",
			libs:         []string{"libggml-base.so", "libggml-cpu.so", "libggml-cuda.so"},
			wantBackend:  "cuda",
			wantNGL:      "999",
		},
		{
			name:         "linux_nvidia_cpu_only_build_downgrades_to_cpu",
			system:       "Linux",
			selectedMode: "cuda",
			libs:         []string{"libggml-base.so", "libggml-cpu.so"},
			wantBackend:  "cpu",
			wantNGL:      "0",
		},
		{
			name:         "windows_nvidia_cpu_only_build_downgrades_to_cpu",
			system:       "Windows",
			selectedMode: "cuda",
			libs:         []string{"ggml-base.dll", "ggml-cpu.dll"},
			wantBackend:  "cpu",
			wantNGL:      "0",
		},
		{
			name:         "darwin_metal_build_uses_metal_99",
			system:       "Darwin",
			selectedMode: "metal",
			libs:         []string{"libggml-base.dylib", "libggml-metal.dylib"},
			wantBackend:  "metal",
			wantNGL:      "99",
		},
		{
			name:         "darwin_cpu_only_build_downgrades_to_cpu",
			system:       "Darwin",
			selectedMode: "metal",
			libs:         []string{"libggml-base.dylib", "libggml-cpu.dylib"},
			wantBackend:  "cpu",
			wantNGL:      "0",
		},
		{
			name:         "cpu_host_stays_cpu_0",
			system:       "Linux",
			selectedMode: "cpu",
			wantBackend:  "cpu",
			wantNGL:      "0",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, "llama-server")
			if tc.system == "Windows" {
				exe = filepath.Join(dir, "llama-server.exe")
			}
			if err := os.WriteFile(exe, []byte("stub"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, lib := range tc.libs {
				if err := os.WriteFile(filepath.Join(dir, lib), []byte("lib"), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			gotBackend, gotNGL := resolveFallbackBackendAndNGL(tc.selectedMode, exe, tc.system)
			if gotBackend != tc.wantBackend || gotNGL != tc.wantNGL {
				t.Fatalf("resolveFallbackBackendAndNGL(%q, %q) = (%q, %q), want (%q, %q)",
					tc.selectedMode, tc.system, gotBackend, gotNGL, tc.wantBackend, tc.wantNGL)
			}
			if err := adapters.CheckGPUOffload(gotBackend, &gotNGL); err != nil {
				t.Fatalf("CheckGPUOffload(%q, %q) rejected fallback config: %v", gotBackend, gotNGL, err)
			}
		})
	}
}
