package pages

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

const (
	serviceParamsTierBalanced   = "balanced"
	serviceParamsTierMemory     = "memory"
	serviceParamsTierThroughput = "throughput"
	serviceParamsTierCustom     = "custom"

	gpuOffloadDefault = "default"
	gpuOffloadAll     = "all"
	gpuOffloadCPU     = "cpu"
	gpuOffloadCustom  = "custom"
)

func (s *viewState) serviceParamsEngineFamily(engineName string) string {
	target := strings.TrimSpace(engineName)
	if target == "" {
		return "llama-cpp"
	}
	for _, eng := range s.activeRegistry().Engines {
		if eng.Name == target {
			if fam := strings.TrimSpace(eng.Family); fam != "" {
				return fam
			}
			return "llama-cpp"
		}
	}
	lower := strings.ToLower(target)
	switch {
	case strings.Contains(lower, "vllm"):
		return "vllm"
	case strings.Contains(lower, "mlx"):
		return "mlx-lm"
	case strings.Contains(lower, "polystrata") || strings.Contains(lower, "strata"):
		return "polystrata"
	default:
		return "llama-cpp"
	}
}

func serviceParamsFormatKeyForFamily(family string) string {
	switch strings.TrimSpace(family) {
	case "mlx-lm":
		return "services.params.format.mlx"
	case "vllm":
		return "services.params.format.hf"
	case "polystrata":
		return "services.params.format.polystrata"
	default:
		return "services.params.format.gguf"
	}
}

func (s *viewState) isStandaloneEngineUsable(eng core.EngineAsset) bool {
	if eng.Family == "lmstudio" {
		return false
	}
	if s.remoteView() {
		return true
	}
	return s.eligibility(eng.Name).State == core.EngineCheckEligible
}

// availableStandaloneEngineOptions lists all usable standalone engines regardless of model selection
// so choosing Engine first never hides installed engines due to a previously selected model format.
func (s *viewState) availableStandaloneEngineOptions() []components.NativeSelectOption[string] {
	var opts []components.NativeSelectOption[string]
	for _, eng := range s.activeRegistry().Engines {
		if !s.isStandaloneEngineUsable(eng) {
			continue
		}
		opts = append(opts, components.NativeSelectOption[string]{
			Value: eng.Name,
			Label: eng.Name,
		})
	}
	return opts
}

// compatibleModelsForStandaloneEngine filters available models compatible with engineName.
func (s *viewState) compatibleModelsForStandaloneEngine(engineName string) []core.ModelAsset {
	reg := s.activeRegistry()
	eng, hasEng := s.findEngineAsset(engineName)
	var out []core.ModelAsset
	for _, m := range reg.Models {
		if !m.Available {
			continue
		}
		if hasEng && !compatibleStandaloneEngine(m, eng) {
			continue
		}
		out = append(out, m)
	}
	return out
}

func (s *viewState) compatibleModelSelectOptions(engineName string) []components.NativeSelectOption[string] {
	models := s.compatibleModelsForStandaloneEngine(engineName)
	opts := make([]components.NativeSelectOption[string], 0, len(models))
	for _, m := range models {
		opts = append(opts, components.NativeSelectOption[string]{
			Value: m.Name,
			Label: modelLabel(m),
		})
	}
	return opts
}

func (s *viewState) defaultServiceEngineChoice() string {
	opts := s.availableStandaloneEngineOptions()
	if len(opts) == 0 {
		return ""
	}
	if s.engine != "" && hasSelectOption(opts, s.engine) {
		if len(s.compatibleModelsForStandaloneEngine(s.engine)) > 0 {
			return s.engine
		}
	}
	for _, opt := range opts {
		if len(s.compatibleModelsForStandaloneEngine(opt.Value)) > 0 {
			return opt.Value
		}
	}
	if s.engine != "" && hasSelectOption(opts, s.engine) {
		return s.engine
	}
	return opts[0].Value
}

func (s *viewState) defaultServiceModelForEngine(engineName string) string {
	compat := s.compatibleModelsForStandaloneEngine(engineName)
	if len(compat) == 0 {
		return ""
	}
	if s.model != "" {
		for _, m := range compat {
			if m.Name == s.model {
				return m.Name
			}
		}
	}
	return compat[0].Name
}

func gpuOffloadPresetFromText(raw string) string {
	switch strings.TrimSpace(raw) {
	case "":
		return gpuOffloadDefault
	case "-1":
		return gpuOffloadAll
	case "0":
		return gpuOffloadCPU
	default:
		return gpuOffloadCustom
	}
}

func extractStructuredTuningFromExtraArgs(st *serviceParamsDrawerState, family string, extra []string) string {
	st.kvCacheType = ""
	st.flashAttn = false
	st.parallelSlots = ""
	st.vllmMemUtil = ""
	st.vllmTP = ""
	st.vllmKVDtype = ""
	st.vllmMaxSeqs = ""
	st.mlxMaxTokens = ""

	var remaining []string
	readVal := func(i *int, tok string, prefixes ...string) (string, bool) {
		for _, p := range prefixes {
			if tok == p && *i+1 < len(extra) {
				*i++
				return extra[*i], true
			}
			if strings.HasPrefix(tok, p+"=") {
				return strings.TrimPrefix(tok, p+"="), true
			}
		}
		return "", false
	}

	var ctk, ctv string
	for i := 0; i < len(extra); i++ {
		tok := extra[i]
		switch family {
		case "", "llama-cpp":
			if tok == "-fa" || tok == "--flash-attn" {
				if i+1 < len(extra) && (extra[i+1] == "on" || extra[i+1] == "off" || extra[i+1] == "auto" || extra[i+1] == "1" || extra[i+1] == "0") {
					i++
					st.flashAttn = extra[i] == "on" || extra[i] == "1" || extra[i] == "auto"
				} else {
					st.flashAttn = true
				}
				continue
			}
			if v, ok := readVal(&i, tok, "-fa", "--flash-attn"); ok {
				st.flashAttn = v == "on" || v == "1" || v == "auto" || v == "true"
				continue
			}
			if v, ok := readVal(&i, tok, "-ctk", "--cache-type-k"); ok && (v == "q8_0" || v == "q4_0" || v == "f16") {
				ctk = v
				continue
			}
			if v, ok := readVal(&i, tok, "-ctv", "--cache-type-v"); ok && (v == "q8_0" || v == "q4_0" || v == "f16") {
				ctv = v
				continue
			}
			if v, ok := readVal(&i, tok, "-np", "--parallel"); ok && (v == "1" || v == "2" || v == "4") {
				st.parallelSlots = v
				continue
			}
		case "vllm":
			if v, ok := readVal(&i, tok, "--gpu-memory-utilization"); ok && (v == "0.85" || v == "0.90" || v == "0.95") {
				st.vllmMemUtil = v
				continue
			}
			if v, ok := readVal(&i, tok, "--tensor-parallel-size", "-tp"); ok && (v == "1" || v == "2" || v == "4") {
				st.vllmTP = v
				continue
			}
			if v, ok := readVal(&i, tok, "--kv-cache-dtype"); ok && (v == "auto" || v == "fp8") {
				st.vllmKVDtype = v
				continue
			}
			if v, ok := readVal(&i, tok, "--max-num-seqs"); ok && (v == "16" || v == "64" || v == "256") {
				st.vllmMaxSeqs = v
				continue
			}
		case "mlx-lm":
			if v, ok := readVal(&i, tok, "--max-tokens"); ok && (v == "4096" || v == "8192" || v == "16384") {
				st.mlxMaxTokens = v
				continue
			}
		}
		remaining = append(remaining, tok)
	}
	if family == "" || family == "llama-cpp" {
		if ctk != "" && (ctv == "" || ctv == ctk) {
			if ctk != "f16" {
				st.kvCacheType = ctk
			}
		} else {
			if ctk != "" {
				remaining = append(remaining, "-ctk", ctk)
			}
			if ctv != "" {
				remaining = append(remaining, "-ctv", ctv)
			}
		}
	}
	return joinExtraArgs(remaining)
}

func composeStructuredExtraArgs(st *serviceParamsDrawerState, family string, userExtra []string) []string {
	var out []string
	switch family {
	case "", "llama-cpp":
		if st.flashAttn {
			out = append(out, "-fa", "on")
		}
		if st.kvCacheType == "q8_0" || st.kvCacheType == "q4_0" {
			out = append(out, "-ctk", st.kvCacheType, "-ctv", st.kvCacheType)
		}
		if st.parallelSlots != "" && st.parallelSlots != "1" {
			out = append(out, "-np", st.parallelSlots)
		}
	case "vllm":
		if st.vllmMemUtil != "" {
			out = append(out, "--gpu-memory-utilization", st.vllmMemUtil)
		}
		if st.vllmTP != "" && st.vllmTP != "1" {
			out = append(out, "--tensor-parallel-size", st.vllmTP)
		}
		if st.vllmKVDtype == "fp8" {
			out = append(out, "--kv-cache-dtype", "fp8")
		}
		if st.vllmMaxSeqs != "" {
			out = append(out, "--max-num-seqs", st.vllmMaxSeqs)
		}
	case "mlx-lm":
		if st.mlxMaxTokens != "" {
			out = append(out, "--max-tokens", st.mlxMaxTokens)
		}
	}
	out = append(out, userExtra...)
	return out
}

func (s *viewState) clampTierContext(model core.ModelAsset, hasModel bool, target int64) int64 {
	if hasModel && model.ContextLength != nil && *model.ContextLength > 0 && target > *model.ContextLength {
		target = *model.ContextLength
	}
	if target <= 0 {
		return 8192
	}
	return target
}

func (s *viewState) setServiceContextValue(model core.ModelAsset, hasModel bool, ctxVal int64) {
	st := &s.serviceParams
	st.contextPreset = standaloneCustomContext
	for _, v := range standaloneContextPresets {
		if v == ctxVal && (!hasModel || model.ContextLength == nil || *model.ContextLength <= 0 || v <= *model.ContextLength) {
			st.contextPreset = strconv.FormatInt(v, 10)
			break
		}
	}
	st.customContext = strconv.FormatInt(ctxVal, 10)
}

func (s *viewState) applyServiceParamsTier(tier string) {
	st := &s.serviceParams
	st.tier = tier
	st.presetChoice = ""
	family := s.serviceParamsEngineFamily(st.engine)
	model, hasModel := s.findModelAsset(st.model)

	rec := int64(8192)
	if hasModel {
		rec = s.recommendedStandaloneContext(model)
	}

	switch tier {
	case serviceParamsTierMemory:
		ctx := s.clampTierContext(model, hasModel, max(rec, int64(32768)))
		s.setServiceContextValue(model, hasModel, ctx)
		switch family {
		case "", "llama-cpp":
			st.flashAttn = true
			st.kvCacheType = "q8_0"
			st.parallelSlots = ""
		case "vllm":
			st.vllmMemUtil = "0.85"
			st.vllmKVDtype = "fp8"
			st.vllmMaxSeqs = "16"
		case "mlx-lm":
			st.mlxMaxTokens = "4096"
		}
	case serviceParamsTierThroughput:
		ctx := s.clampTierContext(model, hasModel, max(rec, int64(16384)))
		s.setServiceContextValue(model, hasModel, ctx)
		switch family {
		case "", "llama-cpp":
			st.flashAttn = true
			st.kvCacheType = "q8_0"
			st.parallelSlots = "4"
		case "vllm":
			st.vllmMemUtil = "0.95"
			st.vllmKVDtype = "fp8"
			st.vllmMaxSeqs = "256"
		case "mlx-lm":
			st.mlxMaxTokens = "8192"
		}
	default:
		st.tier = serviceParamsTierBalanced
		ctx := s.clampTierContext(model, hasModel, rec)
		s.setServiceContextValue(model, hasModel, ctx)
		switch family {
		case "", "llama-cpp":
			st.flashAttn = false
			st.kvCacheType = ""
			st.parallelSlots = ""
		case "vllm":
			st.vllmMemUtil = "0.90"
			st.vllmKVDtype = ""
			st.vllmMaxSeqs = "64"
		case "mlx-lm":
			st.mlxMaxTokens = ""
		}
	}
}

func (s *viewState) resetServiceParamsToDefault() {
	st := &s.serviceParams
	st.portText = ""
	st.lanAccess = false
	st.gpuLayersText = ""
	st.gpuOffloadMode = gpuOffloadDefault
	st.threadsText = ""
	st.extraArgsText = ""
	st.presetChoice = ""
	st.savingNamedPreset = false
	st.namedPresetDraft = ""
	st.saveError = ""
	s.applyServiceParamsTier(serviceParamsTierBalanced)
}

func (s *viewState) serviceParamsKVFactor() float64 {
	st := &s.serviceParams
	family := s.serviceParamsEngineFamily(st.engine)
	factor := 1.0
	switch family {
	case "", "llama-cpp":
		switch st.kvCacheType {
		case "q8_0":
			factor = 0.55
		case "q4_0":
			factor = 0.32
		}
		if st.parallelSlots == "2" {
			factor *= 1.25
		} else if st.parallelSlots == "4" {
			factor *= 1.65
		}
	case "vllm":
		if st.vllmKVDtype == "fp8" {
			factor = 0.55
		}
	}
	return factor
}

func estimateModelWeightsAndKVGB(sizeBytes, contextSize int64, kvFactor float64) (weightsGB, kvGB, totalGB float64, ok bool) {
	if sizeBytes <= 0 {
		return 0, 0, 0, false
	}
	if contextSize <= 0 {
		contextSize = 4096
	}
	if kvFactor <= 0 {
		kvFactor = 1.0
	}
	modelGB := float64(sizeBytes) / uiBytesPerGiB
	weights := roundUIMemoryGB(modelGB * 1.15)
	kvBase := modelGB * 0.08
	if kvBase < 0.25 {
		kvBase = 0.25
	}
	kv := roundUIMemoryGB((float64(contextSize) / 8192.0) * kvBase * kvFactor)
	total := roundUIMemoryGB(math.Max(0.1, weights+kv))
	return weights, kv, total, true
}

func formatModelCompactMeta(m core.ModelAsset) string {
	var parts []string
	if memBytes := m.EffectiveMemoryBytes(); memBytes != nil && *memBytes > 0 {
		parts = append(parts, fmt.Sprintf("%.1f GiB", float64(*memBytes)/uiBytesPerGiB))
	}
	if m.ContextLength != nil && *m.ContextLength > 0 {
		parts = append(parts, l10n.TRf("models.serve.drawer.context_limit", "limit", formatContextTokens(*m.ContextLength)))
	}
	return strings.Join(parts, " · ")
}
