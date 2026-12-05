package core

import (
	"inferyard/studio/internal/inferyard"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const qwen4MinLlamaBuild = 12969

var (
	llamaReportedBuildPattern  = regexp.MustCompile(`(?i)\bbuild\s+(\d{4,})\b`)
	embeddedSemverTokenPattern = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])v?(\d+\.\d+(?:\.\d+)?)(?:[^0-9]|$)`)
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

// IsQwen4GGUF reports GGUF models requiring llama.cpp b12969+ Qwen4 architecture support.
func IsQwen4GGUF(model ModelAsset) bool {
	if model.Format == "directory" || model.Format == "strata_pack" || model.Format == "ninfer" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(model.Architecture)), "qwen4") {
		return true
	}
	hay := strings.ToLower(model.Name + " " + model.Path)
	return strings.Contains(hay, "qwen4")
}

func llamaVersionSupportsQwen4(raw string) (supported bool, known bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false, false
	}
	if n, ok := parseBuildVersion(s); ok {
		return n >= qwen4MinLlamaBuild, true
	}
	if m := llamaReportedBuildPattern.FindStringSubmatch(s); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n >= qwen4MinLlamaBuild, true
		}
	}
	if sv, ok := parseSemverVersion(s); ok {
		return sv.major > 1 || (sv.major == 1 && sv.minor >= 2), true
	}
	if m := embeddedSemverTokenPattern.FindStringSubmatch(s); len(m) == 2 {
		if sv, ok := parseSemverVersion(m[1]); ok {
			return sv.major > 1 || (sv.major == 1 && sv.minor >= 2), true
		}
	}
	return false, false
}

// SupportsQwen4LlamaVersion reports whether any candidate version string proves llama.cpp b12969+ (or v1.2.0+).
func SupportsQwen4LlamaVersion(candidates ...string) bool {
	for _, cand := range candidates {
		if supported, known := llamaVersionSupportsQwen4(cand); known {
			return supported
		}
	}
	return false
}

// EngineWithVerifiedVersion enriches an engine with verified engine-check version metadata when its own version is unset.
func EngineWithVerifiedVersion(eng EngineAsset, el EngineEligibility) EngineAsset {
	if strings.TrimSpace(eng.Version) != "" || el.State != EngineCheckEligible {
		return eng
	}
	if v := strings.TrimSpace(el.Release); v != "" {
		eng.Version = v
	} else if v := strings.TrimSpace(el.Version); v != "" {
		eng.Version = v
	}
	return eng
}

// SupportsQwen4LlamaEngine reports whether a llama.cpp engine build supports Qwen4 GGUF models.
func SupportsQwen4LlamaEngine(eng EngineAsset) bool {
	if eng.Family != "" && eng.Family != "llama-cpp" {
		return false
	}
	return SupportsQwen4LlamaVersion(eng.Version, eng.Name, eng.Path)
}

// CompatibleStandaloneEngine reports whether a standalone service can serve the model on the engine.
func CompatibleStandaloneEngine(model ModelAsset, eng EngineAsset) bool {
	if IsPrismOnlyGGUF(model) {
		return model.Format == "gguf" && (eng.Family == "" || eng.Family == "llama-cpp") && !IsNonPrismLlamaEngine(eng)
	}
	if IsQwen4GGUF(model) {
		if eng.Family == inferyard.StrataFamily {
			return model.Format == "gguf" || model.Format == "strata"
		}
		return model.Format == "gguf" && SupportsQwen4LlamaEngine(eng)
	}
	switch eng.Family {
	case "lmstudio":
		return false
	case "", "llama-cpp":
		return model.Format == "gguf"
	case "strata":
		if model.Format == "strata" || model.Format == "strata_pack" {
			return true
		}
		if model.Format != "gguf" {
			return false
		}
		return model.Architecture == "" || model.Architecture == "qwen4exp" || slices.Contains(polystrataSupportedGGUFArchs, model.Architecture)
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
