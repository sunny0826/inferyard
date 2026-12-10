package platforms

import (
	"sort"
	"strings"
)

const (
	pcRAMTolerance        int64   = 3 * GIB / 2 // 1.5 GiB
	vramTierTolerance     int64   = 512 * MIB
	polyRAMBesideGB       float64 = 10.0
	polyRAMToleranceGB    float64 = 4.0
	gibToGB               float64 = 1.073741824
	macGPUShare           float64 = 0.75
	macResidentLeaveShare float64 = 0.30
	macBigRAMBytes        int64   = 64 * GIB
)

var ninferNameTags = []string{"rtx 20", "rtx 30", "rtx 40", "rtx 50", "gtx 16"}

func stringSliceContains(items []string, target string) bool {
	for _, s := range items {
		if s == target {
			return true
		}
	}
	return false
}

func platformSupportsBackend(platformsVal any, system, backend string) (hasPlatforms bool, supported bool) {
	switch p := platformsVal.(type) {
	case map[string][]string:
		return true, stringSliceContains(p[system], backend)
	case map[string]any:
		return true, stringSliceContains(asStringSlice(p[system]), backend)
	default:
		return false, true
	}
}

func selectBenchmark(model map[string]any, backend string) map[string]any {
	if byBackend := asMap(model["benchmarks_by_backend"]); byBackend != nil && backend != "" {
		return asMap(byBackend[backend])
	}
	if backend == "cpu" {
		return asMap(model["cpu_benchmark"])
	}
	if bb := asStringSlice(model["benchmark_backends"]); bb != nil && !stringSliceContains(bb, backend) {
		return nil
	}
	return asMap(model["benchmark"])
}

func attachOptionalEvidence(dst, model map[string]any, backend string) {
	if bench := selectBenchmark(model, backend); bench != nil {
		dst["benchmark"] = cloneMap(bench)
	}
	var rawArgs []string
	if backend == "cpu" {
		rawArgs = asStringSlice(model["cpu_recommended_args"])
	} else {
		ab := asStringSlice(model["recommended_args_backends"])
		if ab == nil || stringSliceContains(ab, backend) {
			rawArgs = asStringSlice(model["recommended_args"])
		}
	}
	if len(rawArgs) > 0 {
		dst["recommended_args"] = append([]string(nil), rawArgs...)
	}
}

func evaluateCatalogModels(
	models []map[string]any,
	system string,
	backend string,
	ramCapacity int64,
	diskFree int64,
	ramAvailable *int64,
	vram *int64,
	engineOverride string,
	familyOverride string,
	checkPlatforms bool,
	checkVRAM bool,
) ([]map[string]any, []string) {
	fitting := []map[string]any{}
	reasons := []string{}
	for _, model := range models {
		if checkPlatforms {
			if hasPlat, ok := platformSupportsBackend(model["platforms"], system, backend); hasPlat && !ok {
				continue
			}
		}
		var minVRAM int64
		hasMinVRAM := false
		if checkVRAM {
			if mv, ok := strictInt(model["min_vram_bytes"]); ok && mv > 0 {
				minVRAM = mv
				hasMinVRAM = true
			}
		}
		if hasMinVRAM && (vram == nil || *vram < max(int64(0), minVRAM-vramTierTolerance)) {
			reasons = append(reasons, "insufficient_vram")
			continue
		}
		if checkVRAM {
			if maxVRAM, ok := strictInt(model["max_vram_bytes"]); ok && maxVRAM > 0 && vram != nil && *vram > maxVRAM {
				continue
			}
		}
		minRAM := asInt64Default(model["min_ram_bytes"], 0)
		if ramCapacity < minRAM {
			reasons = append(reasons, "insufficient_ram")
			continue
		}
		minDisk := asInt64Default(model["min_disk_bytes"], 0)
		if diskFree < minDisk {
			reasons = append(reasons, "insufficient_disk")
			continue
		}
		fitLevel := FallbackFitLevel(ramCapacity, ramAvailable, minRAM, diskFree, minDisk)
		if hasMinVRAM && vram != nil && *vram < minVRAM+vramTierTolerance {
			fitLevel = "tight"
		}
		engine := engineOverride
		if engine == "" {
			engine = asString(model["engine"])
		}
		family := familyOverride
		if family == "" {
			family = engine
		}
		item := map[string]any{
			"engine":                   engine,
			"backend":                  backend,
			"model_id":                 model["id"],
			"model_title":              model["title"],
			"family":                   family,
			"size":                     nil,
			"engine_core":              nil,
			"model_format":             model["model_format"],
			"fit_level":                fitLevel,
			"recommended_context":      asInt64Default(model["recommended_context"], 8192),
			"estimated_download_bytes": asInt64Default(model["download_bytes"], 0),
			"estimated_ram_bytes":      minRAM,
			"quality_rank":             asInt64Default(model["quality_rank"], 0),
		}
		attachOptionalEvidence(item, model, backend)
		fitting = append(fitting, item)
	}
	sort.SliceStable(fitting, func(i, j int) bool {
		return asInt64Default(fitting[i]["quality_rank"], 0) > asInt64Default(fitting[j]["quality_rank"], 0)
	})
	return fitting, dedupeStrings(reasons)
}

func evaluateMLXModels(
	hardware map[string]any,
	cat map[string]any,
	ramCapacity int64,
	diskFree int64,
	ramAvailable *int64,
) ([]map[string]any, []string, map[string]any) {
	mlxGPU := AppleMetalGPUSummary(hardware)
	osVer := parseVersion(hardware["os_version"], 3)
	if mlxGPU == nil || osVer == nil || compareVersionTuple(osVer, MinMacOSMetal) < 0 {
		return nil, nil, nil
	}
	fitting, reasons := evaluateCatalogModels(
		asMapSlice(cat["mlx_models"]), asString(hardware["platform"]), "metal",
		ramCapacity, diskFree, ramAvailable, nil, "", "", false, false,
	)
	return fitting, reasons, mlxGPU
}

func evaluateNinferModels(
	hardware map[string]any,
	cat map[string]any,
	ramCapacity int64,
	diskFree int64,
	ramAvailable *int64,
) ([]map[string]any, []string, map[string]any) {
	if asString(hardware["platform"]) != "Windows" {
		return nil, nil, nil
	}
	var bestDev map[string]any
	var bestVRAM int64
	for _, dev := range asMapSlice(asMap(hardware["gpu"])["devices"]) {
		v := dev["vendor"]
		if v != nil && asString(v) != "nvidia" {
			continue
		}
		vram, ok := validBytes(dev["memory_total_bytes"])
		if !ok || vram == 0 {
			continue
		}
		capVer := parseVersion(dev["compute_capability"], 3)
		if capVer != nil && (len(capVer) < 2 || compareVersionTuple(capVer[:2], MinNVIDIACompute) < 0) {
			continue
		}
		if capVer == nil {
			low := strings.ToLower(asString(dev["name"]))
			matched := false
			for _, tag := range ninferNameTags {
				if strings.Contains(low, tag) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if vram > bestVRAM {
			bestVRAM = vram
			bestDev = dev
		}
	}
	if bestDev == nil {
		return nil, nil, nil
	}
	v := bestVRAM
	fitting, reasons := evaluateCatalogModels(
		asMapSlice(cat["ninfer_models"]), "Windows", "cuda",
		ramCapacity, diskFree, ramAvailable, &v, "ninfer", "ninfer", false, true,
	)
	return fitting, reasons, NVIDIAGPUSummary(bestDev, &v)
}

func effectiveDisk(hardware map[string]any) (*int64, []string) {
	if rawModelsDisk, exists := hardware["models_disk_free_bytes"]; exists {
		if n, ok := validBytes(rawModelsDisk); ok {
			return &n, []string{}
		}
		if reason := asString(asMap(hardware["missing"])["models_disk_free_bytes"]); reason != "" {
			return nil, []string{reason}
		}
		return nil, []string{}
	}
	if n, ok := validBytes(hardware["disk_free_bytes"]); ok {
		return &n, []string{}
	}
	return nil, []string{}
}

func macMetalBudgetBytes(ramTotal int64) int64 {
	ws := int64(float64(ramTotal) * macGPUShare)
	if ramTotal >= macBigRAMBytes {
		return min(ws, int64(float64(ramTotal)*(1.0-macResidentLeaveShare)))
	}
	return ws
}

func polyRAMNeedGB(model map[string]any, vramBytes *int64) float64 {
	var vramGiB float64
	if vramBytes != nil {
		vramGiB = float64(*vramBytes) / float64(GIB)
	}
	besideGiB := asFloat64Default(model["vram_beside_gib"], 12.0)
	arenaGB := float64(asInt64Default(model["arena_bytes"], 0)) / 1e9
	return arenaGB - min(arenaGB, max(0.0, vramGiB-besideGiB)*gibToGB) + polyRAMBesideGB
}

func estimatedRAMBytes(model map[string]any, backend string, vramBytes *int64) int64 {
	if backend == "metal" {
		return asInt64Default(model["mac_resident_bytes"], 0)
	}
	if asString(model["engine_core"]) == "strata" {
		return asInt64Default(model["ram_needed_bytes"], 0)
	}
	return int64(polyRAMNeedGB(model, vramBytes) * 1e9)
}

func recommendedContext(backend string, capacityBytes *int64) int64 {
	var capBytes int64
	if capacityBytes != nil {
		capBytes = *capacityBytes
	}
	if backend == "metal" {
		if capBytes < 96*GIB {
			return 32768
		}
		return 65536
	}
	if capBytes < 14*GIB-vramTierTolerance {
		return 32768
	}
	if capBytes < 20*GIB-vramTierTolerance {
		return 65536
	}
	return 131072
}

func fallbackAccelerator(hardware map[string]any) (string, map[string]any) {
	if metalGPU := AppleMetalGPUSummary(hardware); metalGPU != nil {
		return "metal", metalGPU
	}
	var bestDev map[string]any
	var bestVRAM int64
	for _, d := range asMapSlice(asMap(hardware["gpu"])["devices"]) {
		v := d["vendor"]
		if v != nil && asString(v) != "nvidia" {
			continue
		}
		vram, ok := validBytes(d["memory_total_bytes"])
		if !ok || vram == 0 {
			continue
		}
		if bestDev == nil || vram > bestVRAM {
			bestDev = d
			bestVRAM = vram
		}
	}
	if bestDev != nil {
		v := bestVRAM
		return "cuda", NVIDIAGPUSummary(bestDev, &v)
	}
	return "cpu", nil
}
