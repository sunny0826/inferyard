package pages

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func resolveBrandOSIcon(osHint string) (svg *ui.SVG, monochrome bool) {
	lower := strings.ToLower(strings.TrimSpace(osHint))
	switch {
	case hasAnySubstring(lower, "darwin", "macos", "mac os", "osx", "apple"):
		return svgBrandApple, true
	case hasAnySubstring(lower, "windows", "win32", "win64") || hasBrandToken(lower, "win"):
		return svgBrandWindows, false
	case hasAnySubstring(lower, "linux", "ubuntu", "debian", "arch", "fedora", "centos", "rhel", "alpine", "nixos", "omarchy", "manjaro", "suse"):
		return svgBrandLinux, true
	default:
		return nil, false
	}
}

func renderBrandOSIcon(c *ui.Context, osHint string, size float32, tint ui.Color) {
	svg, monochrome := resolveBrandOSIcon(osHint)
	switch {
	case svg == nil:
		components.Icon(c, remixicon.Monitor).Size(size, size).Shrink(0).TextColor(tint)
	case monochrome:
		ui.Icon(c, svg).Size(size, size).Shrink(0).TextColor(tint)
	default:
		ui.Image(c, svg).Size(size, size).Shrink(0)
	}
}

func resolveBrandHardwareIcon(hwHint string) (svg *ui.SVG, monochrome bool) {
	lower := strings.ToLower(strings.TrimSpace(hwHint))
	switch {
	case hasAnySubstring(lower, "nvidia", "geforce", "rtx", "gtx", "quadro", "tesla", "cuda", "hopper", "ada lovelace", "blackwell", "ampere", "turing", "gb10", "h100", "h200", "a100", "l40"):
		return svgBrandNvidia, false
	case hasAnySubstring(lower, "apple", "metal", "darwin", "macos") ||
		hasAnySubstring(lower, "m1 ", "m2 ", "m3 ", "m4 ", "m5 ") ||
		hasBrandToken(lower, "m1") || hasBrandToken(lower, "m2") || hasBrandToken(lower, "m3") || hasBrandToken(lower, "m4") || hasBrandToken(lower, "m5"):
		return svgBrandApple, true
	case hasAnySubstring(lower, "amd", "radeon", "ryzen", "epyc", "threadripper", "instinct", "rocm", "rdna", "cdna") || hasBrandToken(lower, "hip"):
		return svgBrandAMD, true
	case hasAnySubstring(lower, "intel", "xeon", "pentium", "celeron", "sycl", "oneapi", "iris", "uhd graphics", "core(tm)", "core ultra") ||
		hasBrandToken(lower, "arc") || hasBrandToken(lower, "core"):
		return svgBrandIntel, false
	case hasAnySubstring(lower, "vulkan"):
		return svgBrandVulkan, false
	default:
		return nil, false
	}
}

func renderBrandHardwareIcon(c *ui.Context, hwHint string, size float32, fallback func() *ui.SVG, tint ui.Color) {
	svg, monochrome := resolveBrandHardwareIcon(hwHint)
	switch {
	case svg == nil:
		components.Icon(c, fallback).Size(size, size).Shrink(0).TextColor(tint)
	case monochrome:
		ui.Icon(c, svg).Size(size, size).Shrink(0).TextColor(tint)
	default:
		ui.Image(c, svg).Size(size, size).Shrink(0)
	}
}

func resolveBrandBackendIcon(backend string) (svg *ui.SVG, monochrome bool) {
	switch core.NormalizeComputeBackend(backend) {
	case "cuda":
		return svgBrandNvidia, false
	case "metal":
		return svgBrandApple, true
	case "hip":
		return svgBrandAMD, true
	case "sycl":
		return svgBrandIntel, false
	case "vulkan":
		return svgBrandVulkan, false
	default:
		return nil, false
	}
}

func renderBrandBackendIcon(c *ui.Context, backend string, size float32, tint ui.Color) bool {
	svg, monochrome := resolveBrandBackendIcon(backend)
	if svg == nil {
		return false
	}
	if monochrome {
		ui.Icon(c, svg).Size(size, size).Shrink(0).TextColor(tint)
		return true
	}
	ui.Image(c, svg).Size(size, size).Shrink(0)
	return true
}

func hardwarePrimaryBrandHint(hw deviceObject) string {
	if hw == nil {
		return ""
	}
	if hw.flag("apple_silicon") {
		return "apple"
	}
	if gpu := hw.object("gpu"); gpu != nil {
		for _, item := range gpu.list("devices") {
			v := deviceItem(item)
			if name := strings.TrimSpace(v.valueWithMissing("name", "")); name != "" {
				if svg, _ := resolveBrandHardwareIcon(name); svg != nil {
					return name
				}
			}
		}
	}
	if cpu := strings.TrimSpace(hw.valueWithMissing("cpu_model", "")); cpu != "" {
		return cpu
	}
	return strings.TrimSpace(hw.valueWithMissing("architecture", ""))
}

func nodeOSHint(node core.NodeSnapshot) string {
	hint := strings.TrimSpace(node.Record.OS + " " + node.Record.Platform)
	if hint != "" {
		return hint
	}
	if node.Record.NodeID == "" || node.Record.NodeID == core.LocalNodeID {
		return runtime.GOOS
	}
	return ""
}

func nodeGPUHint(node core.NodeSnapshot, hwLabel string) string {
	if len(node.DeviceSnapshot.Snapshot) > 0 {
		if snap, err := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot); err == nil {
			if hint := hardwarePrimaryBrandHint(snap.object("hardware")); hint != "" {
				return hint
			}
		}
	}
	if s := strings.TrimSpace(node.Record.HardwareSummary); s != "" {
		if svg, _ := resolveBrandHardwareIcon(s); svg != nil {
			return s
		}
	}
	return strings.TrimSpace(hwLabel)
}

// distinctNodeGPUHint returns the hardware brand hint only when its icon differs
// from the node's OS brand icon (avoiding duplicate Apple logos on Apple Silicon).
func distinctNodeGPUHint(node core.NodeSnapshot, hwLabel string) string {
	gpuHint := nodeGPUHint(node, hwLabel)
	gpuSVG, _ := resolveBrandHardwareIcon(gpuHint)
	if gpuSVG == nil {
		return ""
	}
	if osSVG, _ := resolveBrandOSIcon(nodeOSHint(node)); osSVG != nil && gpuSVG == osSVG {
		return ""
	}
	return gpuHint
}
