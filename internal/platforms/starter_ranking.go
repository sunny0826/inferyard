package platforms

import "sort"

const (
	polyDiskComfortHeadroom     int64 = 10 * GIB
	fallbackDiskComfortHeadroom int64 = 2 * GIB
	pcRAMComfortHeadroom        int64 = 2 * GIB
	pcVRAMComfortHeadroom       int64 = 1 * GIB
)

// StarterAltPair pairs a candidate starter card with its presentation tier.
type StarterAltPair struct {
	Item map[string]any
	Tier string
}

// PolystrataFitLevel returns "tight" near hardware headroom limits, else "fits".
func PolystrataFitLevel(
	backend string,
	engineCore string,
	ramTotal int64,
	ramAvailable *int64,
	estRAM int64,
	diskFree int64,
	needDisk int64,
	metalBudget *int64,
	vram *int64,
	minVRAM int64,
	besideGiB float64,
	polyRAMNeedGB *float64,
) string {
	if diskFree-needDisk < polyDiskComfortHeadroom ||
		(ramAvailable != nil && *ramAvailable < int64(float64(estRAM)*0.6)) {
		return "tight"
	}
	if backend == "metal" {
		if metalBudget != nil && estRAM > int64(float64(*metalBudget)*0.85) {
			return "tight"
		}
		return "fits"
	}
	if vram != nil && *vram < minVRAM+pcVRAMComfortHeadroom {
		return "tight"
	}
	if engineCore == "strata-poly" {
		tight := (vram != nil && float64(*vram)/float64(GIB) < besideGiB+3.0) ||
			(polyRAMNeedGB != nil && float64(ramTotal)/float64(GIB) < *polyRAMNeedGB+2.0)
		if tight {
			return "tight"
		}
		return "fits"
	}
	if ramTotal < estRAM+pcRAMComfortHeadroom {
		return "tight"
	}
	return "fits"
}

// FallbackFitLevel returns "tight" when a non-PolyStrata model fits near RAM or disk limits.
func FallbackFitLevel(
	ramCapacity int64,
	ramAvailable *int64,
	minRAMBytes int64,
	diskFree int64,
	minDiskBytes int64,
) string {
	tight := ramCapacity < int64(float64(minRAMBytes)*1.25) ||
		(ramAvailable != nil && *ramAvailable < int64(float64(minRAMBytes)*0.6)) ||
		diskFree-minDiskBytes < fallbackDiskComfortHeadroom
	if tight {
		return "tight"
	}
	return "fits"
}

func firstMatching(candidates []map[string]any, predicates ...func(map[string]any) bool) map[string]any {
	for _, pred := range predicates {
		for _, item := range candidates {
			if pred(item) {
				return item
			}
		}
	}
	return nil
}

// SelectPolystrataAlternatives picks diverse PolyStrata alternatives matching starter_ranking.py.
func SelectPolystrataAlternatives(chosen map[string]any, remaining []map[string]any, limit int) []map[string]any {
	if len(remaining) == 0 || limit <= 0 {
		return []map[string]any{}
	}
	chosenFamily := asString(chosen["family"])
	chosenCore := asString(chosen["engine_core"])
	chosenDL := asInt64Default(chosen["estimated_download_bytes"], 0)
	picked := []map[string]any{}
	pickedIDs := map[string]bool{}
	pickedFamilies := map[string]bool{}
	if chosenFamily != "" {
		pickedFamilies[chosenFamily] = true
	}

	add := func(item map[string]any) {
		if item == nil || len(picked) >= limit {
			return
		}
		id := asString(item["model_id"])
		if pickedIDs[id] {
			return
		}
		picked = append(picked, item)
		pickedIDs[id] = true
		if fam := asString(item["family"]); fam != "" {
			pickedFamilies[fam] = true
		}
	}

	var preds []func(map[string]any) bool
	switch {
	case chosenCore == "strata":
		preds = []func(map[string]any) bool{
			func(x map[string]any) bool { return asString(x["engine_core"]) == "strata" && asString(x["family"]) != chosenFamily },
			func(x map[string]any) bool { return asString(x["engine_core"]) == "strata" },
			func(x map[string]any) bool { return asString(x["family"]) != chosenFamily },
		}
	case asString(chosen["fit_level"]) == "tight":
		preds = []func(map[string]any) bool{
			func(x map[string]any) bool { return asString(x["fit_level"]) == "fits" && asString(x["family"]) != chosenFamily },
			func(x map[string]any) bool { return asString(x["fit_level"]) == "fits" },
			func(x map[string]any) bool { return asString(x["family"]) != chosenFamily },
		}
	default:
		preds = []func(map[string]any) bool{
			func(x map[string]any) bool { return asString(x["family"]) != chosenFamily },
		}
	}
	first := firstMatching(remaining, preds...)
	if first == nil {
		first = remaining[0]
	}
	add(first)

	if len(picked) < limit {
		pool := []map[string]any{}
		for _, item := range remaining {
			if !pickedIDs[asString(item["model_id"])] {
				pool = append(pool, item)
			}
		}
		hasPoly := chosenCore == "strata-poly"
		for _, item := range picked {
			if asString(item["engine_core"]) == "strata-poly" {
				hasPoly = true
			}
		}
		var lightweight map[string]any
		if !hasPoly {
			lightweight = firstMatching(
				pool,
				func(x map[string]any) bool {
					return asString(x["engine_core"]) == "strata-poly" && !pickedFamilies[asString(x["family"])]
				},
				func(x map[string]any) bool { return asString(x["engine_core"]) == "strata-poly" },
			)
		} else {
			refDL := chosenDL
			for _, item := range picked {
				if dl := asInt64Default(item["estimated_download_bytes"], 0); dl < refDL {
					refDL = dl
				}
			}
			smaller := []map[string]any{}
			for _, item := range pool {
				if asInt64Default(item["estimated_download_bytes"], 0) < refDL {
					smaller = append(smaller, item)
				}
			}
			lightPool := filterUnseenFamily(smaller, pickedFamilies)
			if len(lightPool) == 0 {
				lightPool = smaller
			}
			if len(lightPool) == 0 {
				lightPool = filterUnseenFamily(pool, pickedFamilies)
			}
			lightweight = minLightweight(lightPool)
		}
		add(lightweight)
	}

	for _, item := range remaining {
		if len(picked) >= limit {
			break
		}
		add(item)
	}
	return picked
}

func filterUnseenFamily(items []map[string]any, pickedFamilies map[string]bool) []map[string]any {
	out := []map[string]any{}
	for _, item := range items {
		if !pickedFamilies[asString(item["family"])] {
			out = append(out, item)
		}
	}
	return out
}

func minLightweight(items []map[string]any) map[string]any {
	if len(items) == 0 {
		return nil
	}
	best := items[0]
	for _, cand := range items[1:] {
		if lessLightweight(cand, best) {
			best = cand
		}
	}
	return best
}

func lessLightweight(a, b map[string]any) bool {
	fitA, fitB := 1, 1
	if asString(a["fit_level"]) == "fits" {
		fitA = 0
	}
	if asString(b["fit_level"]) == "fits" {
		fitB = 0
	}
	if fitA != fitB {
		return fitA < fitB
	}
	dlA := asInt64Default(a["estimated_download_bytes"], 0)
	dlB := asInt64Default(b["estimated_download_bytes"], 0)
	if dlA != dlB {
		return dlA < dlB
	}
	return asInt64Default(a["quality_rank"], 0) > asInt64Default(b["quality_rank"], 0)
}

// AssignPolystrataTiers maps selected model_ids to presentation tiers.
func AssignPolystrataTiers(chosen map[string]any, polyAlts []map[string]any) map[string]string {
	tiers := map[string]string{asString(chosen["model_id"]): "best"}
	chosenDL := asInt64Default(chosen["estimated_download_bytes"], 0)
	if len(polyAlts) == 1 {
		only := polyAlts[0]
		onlyDL := asInt64Default(only["estimated_download_bytes"], 0)
		isLight := (asString(chosen["engine_core"]) == "strata" && asString(only["engine_core"]) == "strata-poly") ||
			(chosenDL > 0 && onlyDL <= int64(float64(chosenDL)*0.65))
		if isLight {
			tiers[asString(only["model_id"])] = "lightweight"
		} else {
			tiers[asString(only["model_id"])] = "balanced"
		}
		return tiers
	}
	for idx, item := range polyAlts {
		if idx == 1 {
			tiers[asString(item["model_id"])] = "lightweight"
		} else {
			tiers[asString(item["model_id"])] = "balanced"
		}
	}
	return tiers
}

// SelectBenchmarkStarterCards selects primary ("best") and up to 3 diverse alternatives.
func SelectBenchmarkStarterCards(
	system string,
	polyFits []map[string]any,
	mlxFits []map[string]any,
	ninferFits []map[string]any,
	fallbackFits []map[string]any,
	vramBytes *int64,
) (map[string]any, []StarterAltPair, map[string]string) {
	var chosen map[string]any
	if system == "Darwin" && len(mlxFits) > 0 {
		chosen = mlxFits[0]
	} else {
		all := make([]map[string]any, 0, len(polyFits)+len(mlxFits)+len(ninferFits)+len(fallbackFits))
		all = append(all, polyFits...)
		all = append(all, mlxFits...)
		all = append(all, ninferFits...)
		all = append(all, fallbackFits...)
		chosen = all[0]
		bestRank := asInt64Default(chosen["quality_rank"], 0)
		for _, item := range all[1:] {
			if r := asInt64Default(item["quality_rank"], 0); r > bestRank {
				chosen = item
				bestRank = r
			}
		}
	}

	polyTiers := map[string]string{}
	if asString(chosen["engine"]) == "polystrata" {
		extraEngines := []map[string]any{}
		for _, pool := range [][]map[string]any{mlxFits, ninferFits, fallbackFits} {
			if len(pool) > 0 {
				extraEngines = append(extraEngines, pool[0])
			}
		}
		lim := max(1, 3-min(2, len(extraEngines)))
		polyAlts := SelectPolystrataAlternatives(chosen, polyFits[1:], lim)
		polyTiers = AssignPolystrataTiers(chosen, polyAlts)
		alts := make([]StarterAltPair, 0, 3)
		for _, item := range polyAlts {
			alts = append(alts, StarterAltPair{Item: item, Tier: polyTiers[asString(item["model_id"])]})
		}
		slotsLeft := max(0, 3-len(alts))
		for idx := 0; idx < len(extraEngines) && idx < slotsLeft; idx++ {
			tier := "fallback"
			if idx == 0 {
				tier = "lightweight"
			}
			alts = append(alts, StarterAltPair{Item: extraEngines[idx], Tier: tier})
		}
		return chosen, alts, polyTiers
	}

	if len(polyFits) > 0 {
		end := min(3, len(polyFits))
		polyTiers = AssignPolystrataTiers(polyFits[0], polyFits[1:end])
	}

	chosenID := asString(chosen["model_id"])
	allOther := make([]map[string]any, 0, len(mlxFits)+len(ninferFits)+len(fallbackFits)+len(polyFits))
	for _, pool := range [][]map[string]any{mlxFits, ninferFits, fallbackFits, polyFits} {
		for _, item := range pool {
			if asString(item["model_id"]) != chosenID {
				allOther = append(allOther, item)
			}
		}
	}
	sort.SliceStable(allOther, func(i, j int) bool {
		return asInt64Default(allOther[i]["quality_rank"], 0) > asInt64Default(allOther[j]["quality_rank"], 0)
	})
	if len(allOther) == 0 {
		return chosen, []StarterAltPair{}, polyTiers
	}

	picked := []StarterAltPair{}
	pickedIDs := map[string]bool{chosenID: true}
	take := func(item map[string]any, tier string) {
		if item == nil || len(picked) >= 3 {
			return
		}
		id := asString(item["model_id"])
		if pickedIDs[id] {
			return
		}
		picked = append(picked, StarterAltPair{Item: item, Tier: tier})
		pickedIDs[id] = true
	}
	remainingOther := func() []map[string]any {
		out := []map[string]any{}
		for _, item := range allOther {
			if !pickedIDs[asString(item["model_id"])] {
				out = append(out, item)
			}
		}
		return out
	}

	take(allOther[0], "balanced")
	rem := remainingOther()
	if system == "Darwin" {
		altEng := firstMatching(rem, func(x map[string]any) bool {
			return asString(x["engine"]) != asString(chosen["engine"]) && asInt64Default(x["quality_rank"], 0) >= 85
		})
		if altEng == nil && len(rem) > 0 {
			altEng = rem[0]
		}
		take(altEng, "balanced")
	} else if len(rem) > 0 {
		take(rem[0], "balanced")
	}

	rem = remainingOther()
	chosenDL := asInt64Default(chosen["estimated_download_bytes"], 0)
	chosenRAM := asInt64Default(chosen["estimated_ram_bytes"], 0)
	lightPreds := []func(map[string]any) bool{}
	if len(ninferFits) > 0 {
		lightPreds = append(lightPreds, func(x map[string]any) bool {
			return asString(x["engine"]) == "ninfer" && (chosenDL <= 0 || asInt64Default(x["estimated_download_bytes"], 0) < chosenDL)
		})
	}
	if vramBytes != nil && *vramBytes > 0 && *vramBytes < 4*GIB {
		limitDL := int64(float64(*vramBytes) * 0.85)
		lightPreds = append(lightPreds, func(x map[string]any) bool {
			return asInt64Default(x["estimated_download_bytes"], 0) <= limitDL
		})
	}
	if chosenDL > 0 {
		maxLightDL := min(int64(float64(chosenDL)*0.6), 8*GIB)
		maxLightRAM := 12 * GIB
		if chosenRAM > 0 {
			maxLightRAM = min(int64(float64(chosenRAM)*0.5), 12*GIB)
		}
		lightPreds = append(lightPreds, func(x map[string]any) bool {
			return asInt64Default(x["estimated_download_bytes"], 0) <= maxLightDL &&
				asInt64Default(x["estimated_ram_bytes"], 0) <= maxLightRAM
		})
	}
	light := firstMatching(rem, lightPreds...)
	if light == nil && len(rem) > 0 {
		light = rem[0]
	}
	take(light, "lightweight")

	for _, item := range allOther {
		if len(picked) >= 3 {
			break
		}
		take(item, "fallback")
	}
	return chosen, picked, polyTiers
}
