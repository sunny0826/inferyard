package platforms

import (
	"sort"
	"strings"
)

const MinNVIDIADriverMajor = 580

var (
	MinNVIDIACompute = []int{7, 5}
	MinMacOSMetal    = []int{15, 0}

	SupportedAMDArch = map[string]bool{
		"gfx1030": true,
		"gfx1100": true,
		"gfx1101": true,
		"gfx1151": true,
		"gfx1200": true,
		"gfx1201": true,
	}
)

// AcceleratorCandidate pairs a backend name ("metal", "cuda", "hip") with its summary map.
type AcceleratorCandidate struct {
	Backend string
	GPU     map[string]any
}

// NVIDIAGPUSummary matches polystrata_accelerators.py:nvidia_gpu_summary.
func NVIDIAGPUSummary(dev map[string]any, vram *int64) map[string]any {
	var vramAny any
	if vram != nil {
		vramAny = *vram
	}
	out := map[string]any{
		"vendor":     "nvidia",
		"name":       dev["name"],
		"vram_bytes": vramAny,
	}
	for _, k := range []string{"driver_version", "compute_capability"} {
		if s := strings.TrimSpace(asString(dev[k])); s != "" {
			out[k] = s
		}
	}
	return out
}

// AppleMetalGPUSummary matches polystrata_accelerators.py:apple_metal_gpu_summary.
func AppleMetalGPUSummary(hardware map[string]any) map[string]any {
	if asString(hardware["platform"]) != "Darwin" || hardware["apple_silicon"] != true {
		return nil
	}
	devices := asMapSlice(asMap(hardware["gpu"])["devices"])
	var metalDev map[string]any
	for _, d := range devices {
		if d["metal_supported"] == true {
			metalDev = d
			break
		}
	}
	if metalDev == nil {
		return nil
	}
	var unified any
	if n, ok := validBytes(hardware["memory_total_bytes"]); ok {
		unified = n
	}
	return map[string]any{
		"vendor":               "apple",
		"name":                 metalDev["name"],
		"vram_bytes":           nil,
		"unified_memory_bytes": unified,
	}
}

func polystrataNVIDIACandidate(dev map[string]any, vram int64, hasVRAM bool) (*AcceleratorCandidate, int64, string) {
	capVer := parseVersion(dev["compute_capability"], 3)
	drvVer := parseVersion(dev["driver_version"], 3)
	if !hasVRAM || vram == 0 {
		return nil, 0, "nvidia_vram_unverified"
	}
	if capVer == nil {
		return nil, 0, "nvidia_compute_capability_unverified"
	}
	if len(capVer) < 2 || compareVersionTuple(capVer[:2], MinNVIDIACompute) < 0 {
		return nil, 0, "nvidia_compute_capability_unsupported"
	}
	if drvVer == nil {
		return nil, 0, "nvidia_driver_version_unverified"
	}
	if drvVer[0] < MinNVIDIADriverMajor {
		return nil, 0, "nvidia_driver_too_old"
	}
	v := vram
	return &AcceleratorCandidate{Backend: "cuda", GPU: NVIDIAGPUSummary(dev, &v)}, vram, ""
}

func polystrataDeviceCandidate(dev map[string]any) (*AcceleratorCandidate, int64, string) {
	vendor := dev["vendor"]
	vram, hasVRAM := validBytes(dev["memory_total_bytes"])
	if vendor == nil || asString(vendor) == "nvidia" {
		return polystrataNVIDIACandidate(dev, vram, hasVRAM)
	}
	if asString(vendor) != "amd" {
		return nil, 0, ""
	}
	arch := asString(dev["arch_family"])
	if !hasVRAM || vram == 0 {
		return nil, 0, "amd_vram_unverified"
	}
	if !SupportedAMDArch[arch] {
		return nil, 0, "amd_arch_unsupported"
	}
	summary := map[string]any{
		"vendor":      "amd",
		"name":        dev["name"],
		"vram_bytes":  vram,
		"arch_family": arch,
	}
	return &AcceleratorCandidate{Backend: "hip", GPU: summary}, vram, ""
}

func darwinPolystrataAccelerators(hardware map[string]any) ([]AcceleratorCandidate, []string) {
	if hardware["apple_silicon"] != true {
		return nil, []string{"apple_silicon_required"}
	}
	gpu := AppleMetalGPUSummary(hardware)
	if gpu == nil {
		return nil, []string{"metal_not_supported"}
	}
	osVer := parseVersion(hardware["os_version"], 3)
	if osVer == nil {
		return nil, []string{"macos_version_unverified"}
	}
	if compareVersionTuple(osVer, MinMacOSMetal) < 0 {
		return nil, []string{"macos_version_below_15"}
	}
	return []AcceleratorCandidate{{Backend: "metal", GPU: gpu}}, nil
}

// CollectPolystrataAccelerators returns eligible PolyStrata accelerators and diagnostic notes.
func CollectPolystrataAccelerators(hardware map[string]any) ([]AcceleratorCandidate, []string) {
	system := asString(hardware["platform"])
	if system == "Darwin" {
		return darwinPolystrataAccelerators(hardware)
	}
	if system != "Linux" && system != "Windows" {
		return nil, []string{"unsupported_platform"}
	}
	devices := asMapSlice(asMap(hardware["gpu"])["devices"])
	type bestEntry struct {
		backend string
		vram    int64
		summary map[string]any
	}
	bestByBackend := map[string]bestEntry{}
	order := []string{}
	notes := []string{}
	for _, dev := range devices {
		cand, vram, note := polystrataDeviceCandidate(dev)
		if note != "" {
			notes = append(notes, note)
		}
		if cand == nil {
			continue
		}
		prev, exists := bestByBackend[cand.Backend]
		if !exists {
			order = append(order, cand.Backend)
		}
		if !exists || vram > prev.vram {
			bestByBackend[cand.Backend] = bestEntry{backend: cand.Backend, vram: vram, summary: cand.GPU}
		}
	}
	if len(bestByBackend) == 0 {
		return nil, dedupeStrings(notes)
	}
	entries := make([]bestEntry, 0, len(order))
	for _, b := range order {
		entries = append(entries, bestByBackend[b])
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].vram != entries[j].vram {
			return entries[i].vram > entries[j].vram
		}
		pi := 0
		if entries[i].backend == "cuda" {
			pi = 1
		}
		pj := 0
		if entries[j].backend == "cuda" {
			pj = 1
		}
		return pi > pj
	})
	out := make([]AcceleratorCandidate, len(entries))
	for i, e := range entries {
		out[i] = AcceleratorCandidate{Backend: e.backend, GPU: e.summary}
	}
	return out, nil
}
