package platforms

import "sort"

var recommendationLimitations = []string{
	"memory_estimates_require_live_preflight",
	"runtime_backend_and_model_compatibility_require_verification",
	"accelerator_execution_requires_verified_backend_and_service_binding",
}

// Recommend selects an explicit local execution mode for discovered GGUF models, matching device_preflight.py:recommend.
func Recommend(hardware map[string]any, models []map[string]any, modelLoaded bool) map[string]any {
	var availPtr *int64
	if a, ok := validBytes(hardware["memory_available_bytes"]); ok {
		availPtr = &a
	}
	devices := asMapSlice(asMap(hardware["gpu"])["devices"])
	var metal map[string]any
	if asString(hardware["platform"]) == "Darwin" && hardware["apple_silicon"] == true {
		for _, d := range devices {
			if d["metal_supported"] == true {
				metal = d
				break
			}
		}
	}

	gpus := []map[string]any{}
	for _, g := range devices {
		v := g["vendor"]
		if v != nil && asString(v) != "nvidia" {
			continue
		}
		if _, ok := strictInt(g["memory_free_bytes"]); !ok {
			continue
		}
		if _, ok := strictInt(g["memory_total_bytes"]); !ok {
			continue
		}
		if _, hasIdx := g["index"]; !hasIdx {
			continue
		}
		gpus = append(gpus, g)
	}
	sort.SliceStable(gpus, func(i, j int) bool {
		return asInt64Default(gpus[i]["memory_free_bytes"], 0) > asInt64Default(gpus[j]["memory_free_bytes"], 0)
	})

	logicalCPUs := asInt64Default(hardware["logical_cpus"], 0)
	if logicalCPUs <= 0 {
		logicalCPUs = 2
	}
	threads := min(int64(8), max(int64(1), logicalCPUs/2))

	candidates := []map[string]any{}
	for _, model := range models {
		if asString(model["status"]) != "available" || model["chat_template_available"] == false {
			continue
		}
		size := asInt64Default(model["size_bytes"], 0)
		gpuEstimate := int64(float64(size)*1.2) + GPUReserve
		startup := size + GIB
		var availVal int64
		if availPtr != nil {
			availVal = *availPtr
		}
		reserve := max(GIB, min(8*GIB, availVal-startup-GIB/2))
		needed := startup + reserve
		if modelLoaded {
			needed = reserve
		}
		hostFits := availPtr != nil && *availPtr >= needed

		var gpu map[string]any
		freeNeed := gpuEstimate
		if modelLoaded {
			freeNeed = GIB / 2
		}
		for _, g := range gpus {
			if asInt64Default(g["memory_total_bytes"], 0) >= gpuEstimate &&
				asInt64Default(g["memory_free_bytes"], 0) >= freeNeed {
				gpu = g
				break
			}
		}

		mode := "blocked"
		switch {
		case metal != nil && hostFits:
			mode = "metal"
		case gpu != nil && hostFits:
			mode = "cuda"
		case hostFits:
			mode = "cpu"
		}
		modeReason := "insufficient_host_memory"
		switch mode {
		case "metal":
			modeReason = "unified_memory_fit_estimate"
		case "cuda":
			modeReason = "gpu_and_memory_fit_estimate"
		case "cpu":
			modeReason = "host_memory_fit_estimate"
		default:
			if availPtr == nil {
				modeReason = "host_memory_unavailable"
			}
		}

		var gpuIdx, gpuName, estGPUMem any
		if mode == "cuda" {
			gpuIdx = gpu["index"]
			gpuName = gpu["name"]
		} else if mode == "metal" {
			gpuName = metal["name"]
		}
		if mode != "metal" {
			estGPUMem = gpuEstimate
		}
		ctxLen := asInt64Default(model["context_length"], 0)
		if ctxLen <= 0 {
			ctxLen = 4096
		}
		candidates = append(candidates, map[string]any{
			"model_path":                 model["path"],
			"model_name":                 model["name"],
			"mode":                       mode,
			"gpu_index":                  gpuIdx,
			"gpu_name":                   gpuName,
			"estimated_gpu_memory_bytes": estGPUMem,
			"min_available_memory_bytes": reserve,
			"min_disk_bytes":             5 * GIB,
			"context_size":               min(int64(8192), ctxLen),
			"threads":                    threads,
			"reason":                     modeReason,
		})
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		mi, mj := asString(candidates[i]["mode"]), asString(candidates[j]["mode"])
		accelI := mi != "cuda" && mi != "metal"
		accelJ := mj != "cuda" && mj != "metal"
		if accelI != accelJ {
			return !accelI
		}
		blkI, blkJ := mi == "blocked", mj == "blocked"
		if blkI != blkJ {
			return !blkI
		}
		return asString(candidates[i]["model_path"]) < asString(candidates[j]["model_path"])
	})

	var selected map[string]any
	for _, c := range candidates {
		if asString(c["mode"]) != "blocked" {
			selected = c
			break
		}
	}

	hasAvailableModel := false
	for _, m := range models {
		if asString(m["status"]) == "available" {
			hasAvailableModel = true
			break
		}
	}
	var reason any
	switch {
	case len(models) == 0:
		reason = "no_local_model"
	case !hasAvailableModel:
		reason = "invalid_or_unreadable_gguf"
	case len(candidates) == 0:
		reason = "chat_template_unavailable"
	case availPtr == nil:
		reason = "host_memory_unavailable"
	case selected == nil:
		reason = "insufficient_host_memory"
	}

	if len(candidates) > 0 {
		diskFree, hasDisk := validBytes(hardware["disk_free_bytes"])
		if !hasDisk {
			reason = "output_disk_unavailable"
			selected = nil
		} else if diskFree < 5*GIB {
			reason = "insufficient_output_disk"
			selected = nil
		}
	}

	status := "blocked"
	var selectedAny any
	if selected != nil {
		status = "recommended"
		selectedAny = selected
	}
	return map[string]any{
		"status":      status,
		"selected":    selectedAny,
		"reason":      reason,
		"candidates":  candidates,
		"limitations": append([]string(nil), recommendationLimitations...),
	}
}
