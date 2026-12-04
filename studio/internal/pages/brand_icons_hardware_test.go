package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func TestResolveBrandOSIcon(t *testing.T) {
	cases := []struct {
		hint       string
		want       *ui.SVG
		monochrome bool
	}{
		{"darwin", svgBrandApple, true},
		{"macOS arm64", svgBrandApple, true},
		{"windows", svgBrandWindows, false},
		{"windows/amd64", svgBrandWindows, false},
		{"linux", svgBrandLinux, true},
		{"linux/amd64", svgBrandLinux, true},
		{"omarchy", svgBrandLinux, true},
		{"unknown", nil, false},
	}
	for _, tc := range cases {
		got, mono := resolveBrandOSIcon(tc.hint)
		if got != tc.want || mono != tc.monochrome {
			t.Errorf("resolveBrandOSIcon(%q) = (%v, %v), want (%v, %v)", tc.hint, got, mono, tc.want, tc.monochrome)
		}
	}
}

func TestResolveBrandHardwareIcon(t *testing.T) {
	cases := []struct {
		hint       string
		want       *ui.SVG
		monochrome bool
	}{
		{"NVIDIA GeForce RTX 4090", svgBrandNvidia, false},
		{"RTX 5090", svgBrandNvidia, false},
		{"Apple M4 Max", svgBrandApple, true},
		{"M2 Ultra", svgBrandApple, true},
		{"AMD Ryzen 9 7950X", svgBrandAMD, true},
		{"AMD Radeon RX 7900 XTX", svgBrandAMD, true},
		{"Intel(R) Core(TM) i9-14900K", svgBrandIntel, false},
		{"Intel Arc A770", svgBrandIntel, false},
		{"Vulkan GPU", svgBrandVulkan, false},
		{"Generic CPU", nil, false},
	}
	for _, tc := range cases {
		got, mono := resolveBrandHardwareIcon(tc.hint)
		if got != tc.want || mono != tc.monochrome {
			t.Errorf("resolveBrandHardwareIcon(%q) = (%v, %v), want (%v, %v)", tc.hint, got, mono, tc.want, tc.monochrome)
		}
	}
}

func TestResolveBrandBackendIcon(t *testing.T) {
	cases := []struct {
		backend    string
		want       *ui.SVG
		monochrome bool
	}{
		{"cuda", svgBrandNvidia, false},
		{"metal", svgBrandApple, true},
		{"hip", svgBrandAMD, true},
		{"rocm", svgBrandAMD, true},
		{"sycl", svgBrandIntel, false},
		{"vulkan", svgBrandVulkan, false},
		{"cpu", nil, false},
	}
	for _, tc := range cases {
		got, mono := resolveBrandBackendIcon(tc.backend)
		if got != tc.want || mono != tc.monochrome {
			t.Errorf("resolveBrandBackendIcon(%q) = (%v, %v), want (%v, %v)", tc.backend, got, mono, tc.want, tc.monochrome)
		}
	}
}

func TestDistinctNodeGPUHintSkipsDuplicateOSBrand(t *testing.T) {
	macM4 := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID:          core.LocalNodeID,
			OS:              "darwin",
			Platform:        "darwin/arm64",
			HardwareSummary: "Apple M4 · 16GB RAM",
		},
	}
	if got := distinctNodeGPUHint(macM4, macM4.Record.HardwareSummary); got != "" {
		t.Fatalf("distinctNodeGPUHint on Apple Silicon macOS = %q, want empty", got)
	}

	linuxNvidia := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID:          "node-omarchy",
			OS:              "linux",
			Platform:        "linux/amd64",
			HardwareSummary: "NVIDIA GeForce MX550 2GB · 39GB RAM",
		},
	}
	if got := distinctNodeGPUHint(linuxNvidia, linuxNvidia.Record.HardwareSummary); got == "" {
		t.Fatal("distinctNodeGPUHint on Linux NVIDIA returned empty, want NVIDIA hint")
	}

	macAMD := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID:          "node-intel-mac",
			OS:              "darwin",
			Platform:        "darwin/amd64",
			HardwareSummary: "AMD Radeon Pro 5500M · 32GB RAM",
		},
	}
	if got := distinctNodeGPUHint(macAMD, macAMD.Record.HardwareSummary); got == "" {
		t.Fatal("distinctNodeGPUHint on Intel Mac with AMD GPU returned empty, want AMD hint")
	}
}
