package platforms

import (
	"sort"
	"strings"
)

var blockedNullFields = []string{
	"engine", "backend", "model_id", "model_title", "family", "size", "engine_core", "model_format",
	"fit_level", "recommended_context", "estimated_download_bytes", "estimated_ram_bytes", "gpu",
}

func evaluatePolystrata(
	hardware map[string]any,
	cat map[string]any,
	accelerators []AcceleratorCandidate,
	ramTotal int64,
	diskFree int64,
	ramAvailable *int64,
) ([]map[string]any, []string) {
	system := asString(hardware["platform"])
	if _, hasModelsDisk := hardware["models_disk_free_bytes"]; hasModelsDisk {
		if runtimeDisk, ok := validBytes(hardware["disk_free_bytes"]); ok && runtimeDisk < DefaultRuntimeDiskBytes {
			return nil, []string{"insufficient_disk"}
		}
	}
	avx512 := asBoolPtr(asMap(hardware["cpu_features"])["avx512"])
	bestByModel := map[string]map[string]any{}
	modelOrder := []string{}
	rejects := []string{}

	for _, acc := range accelerators {
		var vramPtr *int64
		if v, ok := validBytes(acc.GPU["vram_bytes"]); ok {
			vCopy := v
			vramPtr = &vCopy
		}
		var metalBudgetPtr *int64
		if acc.Backend == "metal" {
			mb := macMetalBudgetBytes(ramTotal)
			metalBudgetPtr = &mb
		}
		for _, model := range asMapSlice(cat["polystrata_models"]) {
			if hasPlat, ok := platformSupportsBackend(model["platforms"], system, acc.Backend); !hasPlat || !ok {
				continue
			}
			minVRAM := asInt64Default(model["min_vram_bytes"], 0)
			besideGiB := asFloat64Default(model["vram_beside_gib"], 12.0)
			core := asString(model["engine_core"])
			if acc.Backend != "metal" {
				if vramPtr == nil || *vramPtr < max(int64(0), minVRAM-vramTierTolerance) ||
					(core == "strata-poly" && float64(*vramPtr)/float64(GIB) < besideGiB+2.0) {
					rejects = append(rejects, "insufficient_vram")
					continue
				}
			}
			estRAM := estimatedRAMBytes(model, acc.Backend, vramPtr)
			var polyNeedPtr *float64
			ramOK := false
			switch {
			case acc.Backend == "metal":
				ramOK = metalBudgetPtr != nil && estRAM <= *metalBudgetPtr
			case core == "strata-poly":
				pn := polyRAMNeedGB(model, vramPtr)
				polyNeedPtr = &pn
				ramOK = float64(ramTotal)/float64(GIB) >= pn-polyRAMToleranceGB
			default:
				ramOK = ramTotal >= max(int64(0), estRAM-pcRAMTolerance)
			}
			if !ramOK {
				rejects = append(rejects, "insufficient_ram")
				continue
			}
			needDisk := PolystrataTotalDiskBytes(model, system, false, avx512, DefaultRuntimeDiskBytes)
			if diskFree < needDisk {
				rejects = append(rejects, "insufficient_disk")
				continue
			}
			fitLevel := PolystrataFitLevel(
				acc.Backend, core, ramTotal, ramAvailable, estRAM, diskFree, needDisk,
				metalBudgetPtr, vramPtr, minVRAM, besideGiB, polyNeedPtr,
			)
			var capForCtx *int64
			if acc.Backend == "metal" {
				rt := ramTotal
				capForCtx = &rt
			} else {
				capForCtx = vramPtr
			}
			var vramSort int64
			if vramPtr != nil {
				vramSort = *vramPtr
			}
			backendPrio := int64(0)
			if acc.Backend == "cuda" {
				backendPrio = 1
			}
			cand := map[string]any{
				"engine":                   "polystrata",
				"backend":                  acc.Backend,
				"model_id":                 model["id"],
				"model_title":              model["title"],
				"family":                   model["family"],
				"size":                     model["size"],
				"engine_core":              model["engine_core"],
				"model_format":             model["model_format"],
				"fit_level":                fitLevel,
				"recommended_context":      recommendedContext(acc.Backend, capForCtx),
				"estimated_download_bytes": asInt64Default(model["download_bytes"], 0),
				"estimated_ram_bytes":      estRAM,
				"quality_rank":             asInt64Default(model["quality_rank"], 0),
				"_gpu":                     acc.GPU,
				"_vram_sort":               vramSort,
				"_backend_prio":            backendPrio,
			}
			id := asString(model["id"])
			prev, exists := bestByModel[id]
			if !exists {
				modelOrder = append(modelOrder, id)
				bestByModel[id] = cand
			} else {
				prevV := asInt64Default(prev["_vram_sort"], 0)
				prevP := asInt64Default(prev["_backend_prio"], 0)
				if vramSort > prevV || (vramSort == prevV && backendPrio > prevP) {
					bestByModel[id] = cand
				}
			}
		}
	}

	fitting := make([]map[string]any, 0, len(modelOrder))
	for _, id := range modelOrder {
		fitting = append(fitting, bestByModel[id])
	}
	sort.SliceStable(fitting, func(i, j int) bool {
		ri, rj := asInt64Default(fitting[i]["quality_rank"], 0), asInt64Default(fitting[j]["quality_rank"], 0)
		if ri != rj {
			return ri > rj
		}
		vi, vj := asInt64Default(fitting[i]["_vram_sort"], 0), asInt64Default(fitting[j]["_vram_sort"], 0)
		if vi != vj {
			return vi > vj
		}
		return asInt64Default(fitting[i]["_backend_prio"], 0) > asInt64Default(fitting[j]["_backend_prio"], 0)
	})
	return fitting, dedupeStrings(rejects)
}

func publicStarterItem(item map[string]any, tier string) map[string]any {
	out := make(map[string]any, len(item))
	for k, v := range item {
		if k == "quality_rank" || strings.HasPrefix(k, "_") {
			continue
		}
		out[k] = cloneAny(v)
	}
	if tier != "" {
		out["tier"] = tier
	}
	return out
}

func blockedStarterResult(reason string, diskFree *int64, notes []string) map[string]any {
	out := map[string]any{
		"definition":      StarterDefinition,
		"status":          "blocked",
		"reason":          reason,
		"notes":           dedupeStrings(notes),
		"alternatives":    []map[string]any{},
		"disk_free_bytes": nil,
	}
	if diskFree != nil {
		out["disk_free_bytes"] = *diskFree
	}
	for _, field := range blockedNullFields {
		out[field] = nil
	}
	return out
}

func starterRecommendationReason(chosen map[string]any, polyRejects []string) string {
	if asString(chosen["engine"]) == "polystrata" {
		return "polystrata_hardware_fit"
	}
	if asMap(chosen["benchmark"]) != nil {
		return "benchmark_hardware_fit"
	}
	for _, pair := range []struct{ reject, code string }{
		{"insufficient_disk", "fallback_llama_cpp_insufficient_disk_for_polystrata"},
		{"insufficient_ram", "fallback_llama_cpp_insufficient_ram_for_polystrata"},
		{"insufficient_vram", "fallback_llama_cpp_insufficient_vram_for_polystrata"},
	} {
		if stringSliceContains(polyRejects, pair.reject) {
			return pair.code
		}
	}
	return "fallback_llama_cpp_no_compatible_polystrata_gpu"
}

type starterPools struct {
	polyFits      []map[string]any
	polyRejects   []string
	mlxFits       []map[string]any
	mlxRejects    []string
	mlxGPU        map[string]any
	ninferFits    []map[string]any
	ninferRejects []string
	ninferGPU     map[string]any
	fallbackFits  []map[string]any
	fallbackRej   []string
	fbGPU         map[string]any
	fbVRAM        *int64
	notes         []string
}

func evaluateStarterPools(
	hardware map[string]any,
	cat map[string]any,
	ramTotal *int64,
	ramAvailable *int64,
	diskFree int64,
) starterPools {
	var ramCap int64
	if ramTotal != nil {
		ramCap = *ramTotal
	} else {
		ramCap = *ramAvailable
	}
	accs, poolNotes := CollectPolystrataAccelerators(hardware)
	var polyFits []map[string]any
	var polyRej []string
	if len(accs) > 0 && ramTotal != nil {
		polyFits, polyRej = evaluatePolystrata(hardware, cat, accs, *ramTotal, diskFree, ramAvailable)
	} else if len(accs) > 0 {
		poolNotes = append(poolNotes, "total_memory_unverified")
	}
	mlxFits, mlxRej, mlxGPU := evaluateMLXModels(hardware, cat, ramCap, diskFree, ramAvailable)
	ninferFits, ninferRej, ninferGPU := evaluateNinferModels(hardware, cat, ramCap, diskFree, ramAvailable)
	fbBackend, fbGPU := fallbackAccelerator(hardware)
	var fbVRAM *int64
	if fbGPU != nil {
		if v, ok := validBytes(fbGPU["vram_bytes"]); ok {
			vCopy := v
			fbVRAM = &vCopy
		}
	}
	fbFits, fbRej := evaluateCatalogModels(
		asMapSlice(cat["fallback_models"]), asString(hardware["platform"]), fbBackend,
		ramCap, diskFree, ramAvailable, fbVRAM, "", "llama-cpp", true, true,
	)
	return starterPools{
		polyFits: polyFits, polyRejects: polyRej,
		mlxFits: mlxFits, mlxRejects: mlxRej, mlxGPU: mlxGPU,
		ninferFits: ninferFits, ninferRejects: ninferRej, ninferGPU: ninferGPU,
		fallbackFits: fbFits, fallbackRej: fbRej,
		fbGPU: fbGPU, fbVRAM: fbVRAM, notes: poolNotes,
	}
}

func collectPolystrataNotes(hardware map[string]any, notes *[]string, xcodeCLTCheck func() bool) {
	if asString(hardware["platform"]) == "Darwin" && hardware["apple_silicon"] == true {
		clt := asBoolPtr(hardware["xcode_clt_installed"])
		if clt == nil && xcodeCLTCheck != nil {
			b := xcodeCLTCheck()
			clt = &b
		}
		if clt != nil && !*clt {
			*notes = append(*notes, "xcode_clt_missing")
		}
	}
	if avx2 := asBoolPtr(asMap(hardware["cpu_features"])["avx2"]); avx2 != nil && !*avx2 {
		*notes = append(*notes, "cpu_missing_avx2_experimental_build")
	}
	if asString(hardware["platform"]) == "Windows" {
		if pf, ok := validBytes(hardware["page_file_total_bytes"]); ok && pf < 16*GIB {
			*notes = append(*notes, "windows_page_file_low")
		}
	}
}

// RecommendStarter recommends a starter engine and model from observed hardware.
func RecommendStarter(hardware map[string]any, _ []map[string]any) map[string]any {
	return RecommendStarterWithOptions(hardware, nil, nil)
}

// RecommendStarterWithOptions allows injecting a custom starter catalog or Xcode CLT check.
func RecommendStarterWithOptions(
	hardware map[string]any,
	starterCatalog map[string]any,
	xcodeCLTCheck func() bool,
) map[string]any {
	cat := starterCatalog
	if cat == nil {
		loaded, err := LoadStarterCatalog()
		if err != nil {
			return blockedStarterResult("catalog_unavailable", nil, nil)
		}
		cat = loaded
	}
	diskFree, notes := effectiveDisk(hardware)
	var ramTotal, ramAvailable *int64
	if n, ok := validBytes(hardware["memory_total_bytes"]); ok {
		ramTotal = &n
	}
	if n, ok := validBytes(hardware["memory_available_bytes"]); ok {
		ramAvailable = &n
	}
	if diskFree == nil {
		return blockedStarterResult("disk_space_unavailable", nil, notes)
	}
	if ramTotal == nil && ramAvailable == nil {
		return blockedStarterResult("host_memory_unavailable", diskFree, notes)
	}

	pools := evaluateStarterPools(hardware, cat, ramTotal, ramAvailable, *diskFree)
	notes = append(notes, pools.notes...)
	if len(pools.polyFits) == 0 && len(pools.mlxFits) == 0 && len(pools.ninferFits) == 0 && len(pools.fallbackFits) == 0 {
		allRej := make([]string, 0, len(pools.polyRejects)+len(pools.mlxRejects)+len(pools.ninferRejects)+len(pools.fallbackRej))
		allRej = append(allRej, pools.polyRejects...)
		allRej = append(allRej, pools.mlxRejects...)
		allRej = append(allRej, pools.ninferRejects...)
		allRej = append(allRej, pools.fallbackRej...)
		reason := "insufficient_host_memory"
		if stringSliceContains(allRej, "insufficient_disk") {
			reason = "insufficient_disk_space"
		}
		return blockedStarterResult(reason, diskFree, notes)
	}

	chosen, altPairs, polyTiers := SelectBenchmarkStarterCards(
		asString(hardware["platform"]),
		pools.polyFits, pools.mlxFits, pools.ninferFits, pools.fallbackFits, pools.fbVRAM,
	)
	if asString(chosen["engine"]) == "polystrata" {
		collectPolystrataNotes(hardware, &notes, xcodeCLTCheck)
	}
	estRAM := asInt64Default(chosen["estimated_ram_bytes"], 0)
	if ramAvailable != nil && *ramAvailable < int64(float64(estRAM)*0.6) {
		notes = append(notes, "host_available_memory_tight")
	}

	var chosenGPU any
	if g := asMap(chosen["_gpu"]); g != nil {
		chosenGPU = cloneMap(g)
	} else {
		switch asString(chosen["engine"]) {
		case "mlx-lm", "vllm", "omlx":
			if pools.mlxGPU != nil {
				chosenGPU = cloneMap(pools.mlxGPU)
			}
		case "ninfer":
			if pools.ninferGPU != nil {
				chosenGPU = cloneMap(pools.ninferGPU)
			}
		default:
			if pools.fbGPU != nil {
				chosenGPU = cloneMap(pools.fbGPU)
			}
		}
	}

	alts := make([]map[string]any, 0, len(altPairs))
	for _, pair := range altPairs {
		alts = append(alts, publicStarterItem(pair.Item, pair.Tier))
	}

	result := publicStarterItem(chosen, "best")
	result["definition"] = StarterDefinition
	result["status"] = "recommended"
	result["disk_free_bytes"] = *diskFree
	result["reason"] = starterRecommendationReason(chosen, pools.polyRejects)
	result["gpu"] = chosenGPU
	result["notes"] = dedupeStrings(notes)
	result["alternatives"] = alts
	if len(pools.polyFits) > 0 {
		polyList := make([]map[string]any, 0, len(pools.polyFits))
		for _, item := range pools.polyFits {
			polyList = append(polyList, publicStarterItem(item, polyTiers[asString(item["model_id"])]))
		}
		result["polystrata_models"] = polyList
	}
	return result
}
