package core

import (
	"slices"
	"strings"
)

var polystrataSupportedGGUFArchs = []string{
	"qwen35moe",
	"gemma4",
	"lfm2moe",
	"flint",
	"glm5-next",
	"glm5next",
	"deepseek4",
	"kolibri1",
	"clover_moe",
}

// IsPrismOnlyGGUF reports GGUF quantizations only PrismML llama.cpp builds can load.
func IsPrismOnlyGGUF(model ModelAsset) bool {
	if model.Format == "directory" || model.Format == "strata_pack" || model.Format == "ninfer" {
		return false
	}
	hay := strings.ToLower(model.Name + " " + model.Path)
	return strings.Contains(hay, "ptq1_0") || strings.Contains(hay, "pq2_0")
}

func IsNonPrismLlamaEngine(eng EngineAsset) bool {
	if strings.EqualFold(eng.Distribution, "PrismML") {
		return false
	}
	if strings.EqualFold(eng.Distribution, "ggml-org") {
		return true
	}
	hay := strings.ToLower(eng.Name + " " + eng.Path + " " + eng.Version)
	if strings.Contains(hay, "prism") {
		return false
	}
	return eng.Kind == "local_installation" || strings.TrimSpace(eng.Version) != ""
}

// CompatibleStandaloneEngine reports whether a standalone service can serve the model on the engine.
func CompatibleStandaloneEngine(model ModelAsset, eng EngineAsset) bool {
	if IsPrismOnlyGGUF(model) {
		return model.Format == "gguf" && (eng.Family == "" || eng.Family == "llama-cpp") && !IsNonPrismLlamaEngine(eng)
	}
	switch eng.Family {
	case "lmstudio":
		return false
	case "", "llama-cpp":
		return model.Format == "gguf"
	case "polystrata":
		if model.Format == "strata_pack" {
			return true
		}
		if model.Format != "gguf" {
			return false
		}
		return model.Architecture == "" || slices.Contains(polystrataSupportedGGUFArchs, model.Architecture)
	case "mlx-lm", "vllm":
		return model.Format == "directory"
	case "ninfer":
		return model.Format == "ninfer"
	default:
		return false
	}
}
