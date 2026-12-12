package core

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"inferyard/studio/internal/inferyard"
)

// RankedModelEngines filters an already usable inventory. Measurements are
// per model and engine family, so they never override a track's pinned version.
func RankedModelEngines(model ModelAsset, engines []EngineAsset, evidence ModelEvidenceSummary) []EngineAsset {
	if !model.Available {
		return nil
	}
	var matches []EngineAsset
	for _, eng := range engines {
		if CompatibleStandaloneEngine(model, eng) {
			eng.Family = cmp.Or(eng.Family, "llama-cpp")
			matches = append(matches, eng)
		}
	}
	if len(matches) < 2 {
		return matches
	}
	preferred := preferredModelEngine(model)
	speeds := evidence.EngineSpeeds()
	slices.SortStableFunc(matches, func(a, b EngineAsset) int {
		if a.Family == b.Family {
			return compareModelEngineVersions(a, b)
		}
		if d := cmp.Compare(speeds[NormalizeEvidenceEngineKey(b.Family)].TokensPerSecond, speeds[NormalizeEvidenceEngineKey(a.Family)].TokensPerSecond); d != 0 {
			return d
		}
		if a.Family == preferred {
			return -1
		}
		if b.Family == preferred {
			return 1
		}
		return cmp.Compare(modelEnginePriority(model, a.Family), modelEnginePriority(model, b.Family))
	})
	return matches
}

func preferredModelEngine(model ModelAsset) string {
	if model.SourceURL == "" {
		return ""
	}
	if entry, ok := CatalogEntryByURL(model.SourceURL); ok && entry.Kind == CatalogModel && entry.Format == model.Format {
		return entry.Family
	}
	// A directory's source receipt stores its repository URL without /tree/<revision>.
	if model.Format == "directory" {
		repo, _, _ := strings.Cut(strings.TrimRight(model.SourceURL, "/"), "/tree/")
		for _, entry := range cachedCatalogSnapshot().entries {
			if entry.Kind == CatalogModel && entry.Format == "directory" &&
				(strings.HasPrefix(entry.URL, repo+"/tree/") || strings.HasPrefix(entry.MirrorURL, repo+"/tree/")) {
				return entry.Family
			}
		}
	}
	return ""
}

// EngineSpeeds returns the same per-family measurements for ranking and display.
func (evidence ModelEvidenceSummary) EngineSpeeds() map[string]EngineSpeedRecord {
	speeds := map[string]EngineSpeedRecord{}
	record := func(rec EngineSpeedRecord) {
		if tps := rec.TokensPerSecond; tps > 0 && !math.IsInf(tps, 0) {
			key := NormalizeEvidenceEngineKey(rec.Engine)
			if key != "" && tps > speeds[key].TokensPerSecond {
				speeds[key] = rec
			}
		}
	}
	if evidence.Best != nil {
		record(*evidence.Best)
	}
	for _, rec := range evidence.ByEngine {
		record(rec)
	}
	return speeds
}

func compareModelEngineVersions(a, b EngineAsset) int {
	if a.Family == "llama-cpp" {
		prismA, prismB := EngineVariantLabel(a) != "", EngineVariantLabel(b) != ""
		if prismA != prismB {
			if prismA {
				return 1
			}
			return -1
		}
	}
	return CompareEnginePreference(a, b, "", "")
}

func modelEnginePriority(model ModelAsset, family string) int {
	switch model.Format {
	case "gguf":
		if family == "llama-cpp" {
			return 0
		}
	case "directory":
		if family == "vllm" {
			return 2
		}
		if (model.QuantFormat == "mlx" && family == "mlx-lm") || (model.QuantFormat != "mlx" && family == "omlx") {
			return 0
		}
	case "strata_pack":
		if family == inferyard.PolystrataFamily {
			return 0
		}
	}
	return 1
}

// CatalogVariantEngineFamily names the engine that loads the acquired asset.
// Older catalog profiles also use "strata" for managed PolyStrata packs.
func CatalogVariantEngineFamily(v inferyard.ModelCatalogVariant) string {
	if v.PolystrataFamily != "" || v.Engine == "strata-poly" {
		return inferyard.PolystrataFamily
	}
	return v.Engine
}

// CatalogVariantModel translates catalog metadata to the input used by the
// launch compatibility checks. Managed PolyStrata downloads produce a pack
// even when the upstream weights are GGUF.
func CatalogVariantModel(fam inferyard.ModelCatalogFamily, v inferyard.ModelCatalogVariant) ModelAsset {
	model := ModelAsset{
		Name:   strings.Join([]string{v.ID, v.Title.En, v.Quantization}, " "),
		Format: v.Format, Architecture: strings.ToLower(fam.Architecture), Available: true,
	}
	switch {
	case v.Format == "strata_pack" || v.PolystrataFamily != "" || v.Engine == "strata-poly":
		model.Format, model.PackFamily = "strata_pack", CatalogVariantEngineFamily(v)
	case v.Format == "directory":
		model.QuantFormat = catalogDirectoryQuant(v)
	case v.Format == "gguf":
		model.Architecture = catalogGGUFArchitecture(model.Architecture)
	}
	return model
}

func catalogDirectoryQuant(v inferyard.ModelCatalogVariant) string {
	quant := strings.ToLower(v.Quantization)
	switch {
	case quant == "pytorch_bin":
		return "pytorch_bin"
	case quant == "hf_quant", strings.Contains(quant, "awq"), strings.Contains(quant, "gptq"):
		return "hf_quant"
	case v.Engine == "mlx-lm", v.Engine == "omlx", v.Publisher == "mlx-community", quant == "mlx":
		return "mlx"
	}
	return ""
}

// Family names in the curated catalog use display spelling. Scanned GGUFs
// identify their architecture with general.architecture instead.
func catalogGGUFArchitecture(arch string) string {
	switch arch {
	case "gemma4-moe":
		return "gemma4"
	case "qwen3.5-moe", "qwen3.6-moe":
		return "qwen35moe"
	case "lfm2-moe", "lfm2.5-moe":
		return "lfm2moe"
	case "flint-moe":
		return "flint"
	}
	return arch
}
