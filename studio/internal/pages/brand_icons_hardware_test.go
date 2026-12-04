package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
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
