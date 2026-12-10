package platforms

import (
	"sync"

	"inferyard/internal/catalog"
)

const (
	DefaultRuntimeDiskBytes  int64 = 2 * GIB
	ResumeRuntimeDiskBytes   int64 = 256 * MIB
	GGUFWorkDiskBytes        int64 = 512 * MIB
	StrataMTPDiskBytes       int64 = 8_000_000_000
	MacPackHeadroomBytes     int64 = 6 * GIB
	GGUFHeadroomBytes        int64 = 2 * GIB
	fallbackEmptyCatalogSize int64 = 24 * GIB
)

var (
	starterPoolNames = map[string]bool{
		"polystrata_models": true,
		"mlx_models":        true,
		"ninfer_models":     true,
		"fallback_models":   true,
	}

	starterCatMu    sync.Mutex
	starterCatFP    string
	starterCatValue map[string]any
)

func strataPackBytes(entry map[string]any, system string, avx512 *bool) int64 {
	var size int64
	if system == "Darwin" {
		size = asInt64Default(entry["mac_pack_bytes"], 0)
	} else {
		size = asInt64Default(entry["arena_bytes"], 0)
	}
	if system != "Darwin" && avx512 != nil && *avx512 {
		if conv := asInt64Default(entry["avx512_conversion_bytes"], 0); conv > size {
			size = conv
		}
	}
	return size
}

// PolystrataModelDiskBytes matches polystrata_sizing.py:polystrata_model_disk_bytes.
func PolystrataModelDiskBytes(entry map[string]any, system string, hasGGUFPath bool, avx512 *bool) int64 {
	isPack := asString(entry["model_format"]) == "strata_pack"
	if hasGGUFPath {
		if isPack {
			return max(GGUFWorkDiskBytes, strataPackBytes(entry, system, avx512)+GGUFHeadroomBytes)
		}
		return GGUFWorkDiskBytes
	}
	if rawMin, exists := entry["min_disk_bytes"]; exists && rawMin != nil {
		return asInt64Default(rawMin, 0)
	}
	download := asInt64Default(entry["download_bytes"], 0)
	if isPack {
		headroom := StrataMTPDiskBytes
		if system == "Darwin" {
			headroom = MacPackHeadroomBytes
		}
		return download + strataPackBytes(entry, system, avx512) + headroom
	}
	draft := asInt64Default(asMap(entry["gguf_sources"])["draft_bytes"], 0)
	return download + draft + GGUFHeadroomBytes
}

// PolystrataTotalDiskBytes matches polystrata_sizing.py:polystrata_total_disk_bytes.
func PolystrataTotalDiskBytes(entry map[string]any, system string, hasGGUFPath bool, avx512 *bool, runtimeBytes int64) int64 {
	return PolystrataModelDiskBytes(entry, system, hasGGUFPath, avx512) + runtimeBytes
}

func resolveLegacyPool(art catalog.RawArtifact, engine string) string {
	if starterPoolNames[art.LegacyPool] {
		return art.LegacyPool
	}
	switch engine {
	case "strata", "strata-poly":
		return "polystrata_models"
	case "mlx-lm", "vllm", "omlx":
		return "mlx_models"
	case "ninfer":
		return "ninfer_models"
	default:
		return "fallback_models"
	}
}

func legacyBenchObj(ev catalog.RawEvidence) map[string]any {
	suite := ev.Suite
	if suite == "" {
		suite = "zh-core"
	}
	var passed, total, passRate, speedTPS, speedMetric, peakMem any
	if ev.Passed != nil {
		passed = int64(*ev.Passed)
	}
	if ev.Total != nil {
		total = int64(*ev.Total)
	}
	if ev.PassRate != nil {
		passRate = *ev.PassRate
	}
	if ev.SpeedTPS != nil {
		speedTPS = *ev.SpeedTPS
	}
	if ev.SpeedMetric != nil {
		speedMetric = *ev.SpeedMetric
	}
	if ev.PeakMemBytes != nil {
		peakMem = *ev.PeakMemBytes
	}
	return map[string]any{
		"suite":          suite,
		"bundle_version": ev.BundleVersion,
		"scorer_version": ev.ScorerVersion,
		"passed":         passed,
		"total":          total,
		"pass_rate":      passRate,
		"speed_tps":      speedTPS,
		"speed_metric":   speedMetric,
		"peak_mem_bytes": peakMem,
		"hardware_label": ev.HardwareLabel,
	}
}

func isDefaultGPUBackends(backends []string) bool {
	return len(backends) == 3 && backends[0] == "metal" && backends[1] == "cuda" && backends[2] == "hip"
}

func attachLegacyBenchmarks(entry map[string]any, evList []catalog.RawEvidence, pool string) {
	byBackend := map[string]any{}
	for _, ev := range evList {
		bench := legacyBenchObj(ev)
		for _, b := range ev.Backends {
			if _, exists := byBackend[b]; !exists {
				byBackend[b] = bench
			}
		}
		if len(ev.Backends) == 1 && ev.Backends[0] == "cpu" {
			if _, exists := entry["cpu_benchmark"]; !exists {
				entry["cpu_benchmark"] = bench
			}
		} else if _, exists := entry["benchmark"]; !exists {
			entry["benchmark"] = bench
			if pool == "fallback_models" && !isDefaultGPUBackends(ev.Backends) {
				entry["benchmark_backends"] = append([]string(nil), ev.Backends...)
			}
		}
	}
	if len(byBackend) > 0 {
		entry["benchmarks_by_backend"] = byBackend
	}
}

func projectLegacyEntry(art catalog.RawArtifact, evList []catalog.RawEvidence) (string, map[string]any) {
	var prof catalog.RawProfile
	if len(art.Profiles) > 0 {
		prof = art.Profiles[0]
	}
	engine := prof.Engine
	if engine == "" {
		engine = "llama-cpp"
	}
	pool := resolveLegacyPool(art, engine)
	modelFormat := art.Format
	if modelFormat == "" {
		modelFormat = "gguf"
	}
	entry := map[string]any{
		"id":             art.ID,
		"title":          art.Title.En,
		"model_format":   modelFormat,
		"download_bytes": art.DownloadBytes,
		"quality_rank":   int64(prof.QualityRank),
	}
	if pool == "polystrata_models" {
		ps := art.Sources.Polystrata
		family, size, core := "", art.Quantization, engine
		if ps != nil {
			family = ps.Family
			if ps.Size != "" {
				size = ps.Size
			}
			if ps.EngineCore != "" {
				core = ps.EngineCore
			}
		}
		entry["family"] = family
		entry["size"] = size
		entry["engine_core"] = core
		if prof.Platforms != nil {
			entry["platforms"] = cloneAny(prof.Platforms)
		}
		if prof.MinVRAMBytes != nil {
			entry["min_vram_bytes"] = *prof.MinVRAMBytes
		}
		if prof.PolystrataSizing != nil {
			sz := prof.PolystrataSizing
			if sz.ArenaBytes > 0 {
				entry["arena_bytes"] = sz.ArenaBytes
			}
			if sz.RAMNeededBytes > 0 {
				entry["ram_needed_bytes"] = sz.RAMNeededBytes
			}
			if sz.MacResidentBytes > 0 {
				entry["mac_resident_bytes"] = sz.MacResidentBytes
			}
			if sz.MacPackBytes > 0 {
				entry["mac_pack_bytes"] = sz.MacPackBytes
			}
			if sz.AVX512ConversionBytes > 0 {
				entry["avx512_conversion_bytes"] = sz.AVX512ConversionBytes
			}
			if sz.VRAMBesideGiB != nil {
				entry["vram_beside_gib"] = *sz.VRAMBesideGiB
			}
		}
		if ps != nil && ps.GGUFSources != nil {
			gs := map[string]any{
				"huggingface_repo": ps.GGUFSources.HuggingFaceRepo,
				"filename":         ps.GGUFSources.Filename,
			}
			if ps.GGUFSources.DraftBytes != nil {
				gs["draft_bytes"] = *ps.GGUFSources.DraftBytes
			}
			entry["gguf_sources"] = gs
		}
		return pool, entry
	}
	entry["engine"] = engine
	entry["min_ram_bytes"] = prof.MinRAMBytes
	entry["min_disk_bytes"] = prof.MinDiskBytes
	entry["recommended_context"] = prof.EffectiveRecommendedContext()
	if prof.MinVRAMBytes != nil {
		entry["min_vram_bytes"] = *prof.MinVRAMBytes
	}
	if prof.MaxVRAMBytes != nil {
		entry["max_vram_bytes"] = *prof.MaxVRAMBytes
	}
	if prof.Platforms != nil {
		entry["platforms"] = cloneAny(prof.Platforms)
	}
	if prof.RecommendedArgs != nil {
		entry["recommended_args"] = append([]string(nil), prof.RecommendedArgs...)
	}
	if prof.CPURecommendedArgs != nil {
		entry["cpu_recommended_args"] = append([]string(nil), prof.CPURecommendedArgs...)
	}
	if prof.RecommendedArgsBackends != nil {
		entry["recommended_args_backends"] = append([]string(nil), prof.RecommendedArgsBackends...)
	}
	attachLegacyBenchmarks(entry, evList, pool)
	return pool, entry
}

// LoadStarterCatalog loads and projects the unified model catalog into starter-catalog.v1.
func LoadStarterCatalog() (map[string]any, error) {
	fp := catalog.CachedBundleFingerprint()
	starterCatMu.Lock()
	if starterCatValue != nil && starterCatFP == fp {
		cached := starterCatValue
		starterCatMu.Unlock()
		return cached, nil
	}
	starterCatMu.Unlock()

	rawCat, evMap, _, err := catalog.LoadBestCatalog()
	if err != nil {
		return nil, err
	}
	pools := map[string][]map[string]any{
		"polystrata_models": {},
		"mlx_models":        {},
		"ninfer_models":     {},
		"fallback_models":   {},
	}
	for _, fam := range rawCat.Models {
		for _, art := range fam.Artifacts {
			pool, entry := projectLegacyEntry(art, evMap[art.ID])
			pools[pool] = append(pools[pool], entry)
		}
	}
	projected := map[string]any{
		"schema_version":    1,
		"definition":        "starter-catalog.v1",
		"polystrata_models": pools["polystrata_models"],
		"mlx_models":        pools["mlx_models"],
		"ninfer_models":     pools["ninfer_models"],
		"fallback_models":   pools["fallback_models"],
	}
	starterCatMu.Lock()
	starterCatFP = fp
	starterCatValue = projected
	starterCatMu.Unlock()
	return projected, nil
}
