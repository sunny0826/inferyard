package pages

import (
	"strconv"
	"strings"

	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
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

// extractStructuredTuningFromExtraArgs losslessly lifts only exact dropdown-representable flags
// into structured controls; any unrecognized or asymmetric flag/value pair stays untouched in extraArgsText.
func extractStructuredTuningFromExtraArgs(st *serviceParamsDrawerState, family string, extra []string) string {
	st.kvCacheType = ""
	st.flashAttn = false
	st.parallelSlots = ""
	st.vllmMemUtil = ""
	st.vllmTP = ""
	st.vllmKVDtype = ""
	st.vllmMaxSeqs = ""
	st.mlxMaxTokens = ""

	peekVal := func(idx int, tok string, prefixes ...string) (val string, nextIdx int, ok bool) {
		for _, p := range prefixes {
			if tok == p && idx+1 < len(extra) {
				return extra[idx+1], idx + 1, true
			}
			if strings.HasPrefix(tok, p+"=") {
				return strings.TrimPrefix(tok, p+"="), idx, true
			}
		}
		return "", idx, false
	}

	type kvSpan struct {
		start, end int
		val        string
	}
	var ctkSpans, ctvSpans []kvSpan
	consumed := make([]bool, len(extra))

	for i := 0; i < len(extra); i++ {
		tok := extra[i]
		switch family {
		case "", "llama-cpp":
			if tok == "-fa" || tok == "--flash-attn" {
				if i+1 >= len(extra) || strings.HasPrefix(extra[i+1], "-") {
					st.flashAttn = true
					consumed[i] = true
					continue
				}
				if extra[i+1] == "on" {
					st.flashAttn = true
					consumed[i], consumed[i+1] = true, true
					i++
					continue
				}
				// Leave -fa auto / -fa off / custom values untouched.
				i++
				continue
			}
			if v, nextI, ok := peekVal(i, tok, "-fa", "--flash-attn"); ok {
				if v == "on" {
					st.flashAttn = true
					for k := i; k <= nextI; k++ {
						consumed[k] = true
					}
				}
				i = nextI
				continue
			}
			if v, nextI, ok := peekVal(i, tok, "-ctk", "--cache-type-k"); ok {
				ctkSpans = append(ctkSpans, kvSpan{start: i, end: nextI, val: v})
				i = nextI
				continue
			}
			if v, nextI, ok := peekVal(i, tok, "-ctv", "--cache-type-v"); ok {
				ctvSpans = append(ctvSpans, kvSpan{start: i, end: nextI, val: v})
				i = nextI
				continue
			}
			if v, nextI, ok := peekVal(i, tok, "-np", "--parallel"); ok && (v == "2" || v == "4") {
				st.parallelSlots = v
				for k := i; k <= nextI; k++ {
					consumed[k] = true
				}
				i = nextI
				continue
			}
		case "vllm":
			if v, nextI, ok := peekVal(i, tok, "--gpu-memory-utilization"); ok && (v == "0.85" || v == "0.90" || v == "0.95") {
				st.vllmMemUtil = v
				for k := i; k <= nextI; k++ {
					consumed[k] = true
				}
				i = nextI
				continue
			}
			if v, nextI, ok := peekVal(i, tok, "--tensor-parallel-size", "-tp"); ok && (v == "2" || v == "4") {
				st.vllmTP = v
				for k := i; k <= nextI; k++ {
					consumed[k] = true
				}
				i = nextI
				continue
			}
			if v, nextI, ok := peekVal(i, tok, "--kv-cache-dtype"); ok && v == "fp8" {
				st.vllmKVDtype = v
				for k := i; k <= nextI; k++ {
					consumed[k] = true
				}
				i = nextI
				continue
			}
			if v, nextI, ok := peekVal(i, tok, "--max-num-seqs"); ok && (v == "16" || v == "64" || v == "256") {
				st.vllmMaxSeqs = v
				for k := i; k <= nextI; k++ {
					consumed[k] = true
				}
				i = nextI
				continue
			}
		case "mlx-lm":
			if v, nextI, ok := peekVal(i, tok, "--max-tokens"); ok && (v == "4096" || v == "8192" || v == "16384") {
				st.mlxMaxTokens = v
				for k := i; k <= nextI; k++ {
					consumed[k] = true
				}
				i = nextI
				continue
			}
		}
	}

	if (family == "" || family == "llama-cpp") && len(ctkSpans) == 1 && len(ctvSpans) == 1 && ctkSpans[0].val == ctvSpans[0].val {
		v := ctkSpans[0].val
		if v == "q8_0" || v == "q4_0" || v == "f16" {
			if v != "f16" {
				st.kvCacheType = v
			}
			for k := ctkSpans[0].start; k <= ctkSpans[0].end; k++ {
				consumed[k] = true
			}
			for k := ctvSpans[0].start; k <= ctvSpans[0].end; k++ {
				consumed[k] = true
			}
		}
	}

	var remaining []string
	for i, tok := range extra {
		if !consumed[i] {
			remaining = append(remaining, tok)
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

func inferServiceParamsTier(st *serviceParamsDrawerState, family string) string {
	if strings.TrimSpace(st.extraArgsText) != "" {
		return serviceParamsTierCustom
	}
	switch family {
	case "vllm":
		if st.vllmTP != "" {
			return serviceParamsTierCustom
		}
		switch {
		case st.vllmMemUtil == "0.95" && st.vllmKVDtype == "fp8" && st.vllmMaxSeqs == "256":
			return serviceParamsTierThroughput
		case st.vllmMemUtil == "0.85" && st.vllmKVDtype == "fp8" && st.vllmMaxSeqs == "16":
			return serviceParamsTierMemory
		case st.vllmMemUtil == "" && st.vllmKVDtype == "" && st.vllmMaxSeqs == "":
			return serviceParamsTierBalanced
		default:
			return serviceParamsTierCustom
		}
	case "mlx-lm":
		switch st.mlxMaxTokens {
		case "":
			return serviceParamsTierBalanced
		case "4096":
			return serviceParamsTierMemory
		case "8192":
			return serviceParamsTierThroughput
		default:
			return serviceParamsTierCustom
		}
	default:
		switch {
		case st.flashAttn && st.kvCacheType == "q8_0" && st.parallelSlots == "4":
			return serviceParamsTierThroughput
		case st.flashAttn && st.kvCacheType == "q8_0" && st.parallelSlots == "":
			return serviceParamsTierMemory
		case !st.flashAttn && st.kvCacheType == "" && st.parallelSlots == "":
			return serviceParamsTierBalanced
		default:
			return serviceParamsTierCustom
		}
	}
}

func (s *viewState) applyServiceParamsTier(tier string) {
	st := &s.serviceParams
	st.tier = tier
	family := s.serviceParamsEngineFamily(st.engine)
	st.extraArgsText = stripTierManagedExtraArgs(family, tier, st.extraArgsText)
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
		st.flashAttn = false
		st.kvCacheType = ""
		st.parallelSlots = ""
		st.vllmMemUtil = ""
		st.vllmTP = ""
		st.vllmKVDtype = ""
		st.vllmMaxSeqs = ""
		st.mlxMaxTokens = ""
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
	st.savingNamedPreset = false
	st.namedPresetDraft = ""
	st.saveError = ""
	if st.mode != serviceParamsModePreset {
		st.presetChoice = ""
	}
	s.applyServiceParamsTier(serviceParamsTierBalanced)
}

func (s *viewState) serviceParamsKVFactor() float64 {
	st := &s.serviceParams
	family := s.serviceParamsEngineFamily(st.engine)
	userExtra, _ := splitExtraArgs(st.extraArgsText)
	return core.ExtraArgsKVFactor(family, composeStructuredExtraArgs(st, family, userExtra))
}
