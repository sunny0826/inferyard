package pages

import (
	"strconv"
	"strings"

	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
)

const (
	serviceParamsTierBalanced   = core.RunParamsTierBalanced
	serviceParamsTierMemory     = core.RunParamsTierMemory
	serviceParamsTierThroughput = core.RunParamsTierThroughput
	serviceParamsTierCustom     = core.RunParamsTierCustom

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
		if hasEng && !core.CompatibleStandaloneEngine(m, eng) {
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

func drawerRunParams(st *serviceParamsDrawerState, userExtra []string) core.RunParams {
	fa := ""
	if st.flashAttn {
		fa = "on"
	}
	return core.RunParams{
		FlashAttn: fa, KVCacheType: st.kvCacheType, ParallelSlots: st.parallelSlots,
		GPUMemoryUtil: st.vllmMemUtil, TensorParallel: st.vllmTP, KVCacheDtype: st.vllmKVDtype, MaxNumSeqs: st.vllmMaxSeqs,
		MaxTokens: st.mlxMaxTokens, ExtraArgs: userExtra,
	}
}

func setDrawerTuning(st *serviceParamsDrawerState, p core.RunParams) {
	st.flashAttn = p.FlashAttn == "on"
	st.kvCacheType = p.KVCacheType
	if st.kvCacheType == "f16" {
		st.kvCacheType = ""
	}
	st.parallelSlots = p.ParallelSlots
	st.vllmMemUtil = p.GPUMemoryUtil
	st.vllmTP = p.TensorParallel
	st.vllmKVDtype = p.KVCacheDtype
	st.vllmMaxSeqs = p.MaxNumSeqs
	st.mlxMaxTokens = p.MaxTokens
}

func extractStructuredTuningFromExtraArgs(st *serviceParamsDrawerState, family string, extra []string) string {
	p := core.ParseDrawerRunParams(family, core.StandaloneStartRequest{ExtraArgs: extra})
	setDrawerTuning(st, p)
	kept := p.ExtraArgs
	if p.KVCacheType == "f16" {
		kept = append([]string{"-ctk", "f16", "-ctv", "f16"}, kept...)
	}
	return joinExtraArgs(kept)
}

func composeStructuredExtraArgs(st *serviceParamsDrawerState, family string, userExtra []string) []string {
	return drawerRunParams(st, userExtra).ComposeExtraArgs(family)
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
	return core.InferRunParamsTier(family, drawerRunParams(st, nil))
}

func (s *viewState) applyServiceParamsTier(tier string) {
	st := &s.serviceParams
	if tier != serviceParamsTierMemory && tier != serviceParamsTierThroughput {
		tier = serviceParamsTierBalanced
	}
	st.tier = tier
	family := s.serviceParamsEngineFamily(st.engine)
	st.extraArgsText = stripTierManagedExtraArgs(family, tier, st.extraArgsText)
	model, hasModel := s.findModelAsset(st.model)

	rec := int64(8192)
	if hasModel {
		rec = s.recommendedStandaloneContext(model)
	}
	ctx := s.clampTierContext(model, hasModel, max(rec, core.RunParamsTierMinContext(tier)))
	s.setServiceContextValue(model, hasModel, ctx)
	setDrawerTuning(st, drawerRunParams(st, nil).WithTier(family, tier))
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
