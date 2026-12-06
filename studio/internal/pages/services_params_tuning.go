package pages

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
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
	case strings.Contains(lower, "polystrata"):
		return "polystrata"
	case strings.Contains(lower, "strata"):
		return "strata"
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
	case "strata":
		return "services.params.format.strata"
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
		if hasEng && !s.compatibleStandaloneEngine(m, eng) {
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
	return joinExtraArgs(p.ExtraArgs)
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

func (s *viewState) renderServiceEngineTuningSection(c *ui.Context) {
	t := tokens(c)
	st := &s.serviceParams
	family := s.serviceParamsEngineFamily(st.engine)
	collapseReveal(c, "service-engine-tuning", !inferyard.IsStrataServerFamily(family), t.Density.Row, func() {
		cols := 2
		if compactLayout(c) {
			cols = 1
		}
		sectionTitleKey := "services.params.tuning.llama_title"
		if family == "vllm" {
			sectionTitleKey = "services.params.tuning.vllm_title"
		} else if family == "mlx-lm" {
			sectionTitleKey = "services.params.tuning.mlx_title"
		}
		ui.Column(c.Key("service-engine-tuning-card")).FillWidth().
			Padding(t.Density.Stack).Radius(t.Radius.Inset).Gap(t.Density.Row).
			Border(1, t.Color.BorderSubtle).Transition(sizeHeightTransition(c)).Children(func() {
			balancedText(c, tr(c, sectionTitleKey)).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary)
			switch family {
			case "vllm":
				ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
					prevMem, prevTP, prevKV, prevSeq := st.vllmMemUtil, st.vllmTP, st.vllmKVDtype, st.vllmMaxSeqs
					defOpt := tr(c, "services.params.opt.engine_default")
					segmentedField(c, tr(c, "services.params.vllm_mem_label"), "", &st.vllmMemUtil, []components.NativeSelectOption[string]{
						{Value: "", Label: defOpt}, {Value: "0.85", Label: "85%"}, {Value: "0.90", Label: "90%"}, {Value: "0.95", Label: "95%"},
					})
					segmentedField(c, tr(c, "services.params.vllm_tp_label"), "", &st.vllmTP, []components.NativeSelectOption[string]{
						{Value: "", Label: tr(c, "services.params.vllm_tp_1")}, {Value: "2", Label: tr(c, "services.params.vllm_tp_2")}, {Value: "4", Label: tr(c, "services.params.vllm_tp_4")},
					})
					segmentedField(c, tr(c, "services.params.kv_cache_label"), "", &st.vllmKVDtype, []components.NativeSelectOption[string]{
						{Value: "", Label: defOpt}, {Value: "fp8", Label: tr(c, "services.params.kv_fp8")},
					})
					segmentedField(c, tr(c, "common.max_concurrency"), "", &st.vllmMaxSeqs, []components.NativeSelectOption[string]{
						{Value: "", Label: defOpt}, {Value: "16", Label: "16"}, {Value: "64", Label: "64"}, {Value: "256", Label: "256"},
					})
					if st.vllmMemUtil != prevMem || st.vllmTP != prevTP || st.vllmKVDtype != prevKV || st.vllmMaxSeqs != prevSeq {
						st.tier = serviceParamsTierCustom
					}
				})
			case "mlx-lm":
				prevTok := st.mlxMaxTokens
				segmentedField(c, tr(c, "services.params.mlx_max_tokens_label"), "", &st.mlxMaxTokens, []components.NativeSelectOption[string]{
					{Value: "", Label: tr(c, "services.params.opt.engine_default")}, {Value: "4096", Label: "4K"}, {Value: "8192", Label: "8K"}, {Value: "16384", Label: "16K"},
				})
				if st.mlxMaxTokens != prevTok {
					st.tier = serviceParamsTierCustom
				}
			default:
				prevOffload := gpuOffloadPresetFromText(st.gpuLayersText)
				if st.gpuOffloadMode == gpuOffloadCustom && prevOffload == gpuOffloadDefault {
					prevOffload = gpuOffloadCustom
				}
				offloadMode := prevOffload
				prevKV, prevPar, prevFA := st.kvCacheType, st.parallelSlots, st.flashAttn
				ui.Grid(c).Columns(cols).Gap(t.Density.Row).Children(func() {
					f16Value := ""
					if st.kvCacheType == "f16" {
						f16Value = "f16"
					}
					selectField(c, tr(c, "services.params.kv_cache_label"), "", &st.kvCacheType, []components.NativeSelectOption[string]{
						{Value: f16Value, Label: tr(c, "services.params.kv_f16")},
						{Value: "q8_0", Label: tr(c, "services.params.kv_q8")},
						{Value: "q4_0", Label: tr(c, "services.params.kv_q4")},
					})
					selectField(c, tr(c, "services.params.gpu_layers_label"), "", &offloadMode, []components.NativeSelectOption[string]{
						{Value: gpuOffloadDefault, Label: tr(c, "services.params.opt.engine_default")},
						{Value: gpuOffloadAll, Label: tr(c, "services.params.gpu_all")},
						{Value: gpuOffloadCPU, Label: tr(c, "services.params.gpu_cpu")},
						{Value: gpuOffloadCustom, Label: tr(c, "services.params.gpu_custom")},
					})
					selectField(c, tr(c, "common.max_concurrency"), "", &st.parallelSlots, []components.NativeSelectOption[string]{
						{Value: "", Label: tr(c, "services.params.parallel_1")},
						{Value: "2", Label: "2"},
						{Value: "4", Label: tr(c, "services.params.parallel_4")},
					})
				})
				labeledCheckboxRow(c, tr(c, "common.flash_attn"), tr(c, "services.params.flash_attn_desc"), &st.flashAttn)
				if st.kvCacheType != prevKV || st.parallelSlots != prevPar || st.flashAttn != prevFA {
					st.tier = serviceParamsTierCustom
				}
				if offloadMode != prevOffload {
					st.tier, st.gpuOffloadMode = serviceParamsTierCustom, offloadMode
					switch offloadMode {
					case gpuOffloadDefault:
						st.gpuLayersText = ""
					case gpuOffloadAll:
						st.gpuLayersText = "-1"
					case gpuOffloadCPU:
						st.gpuLayersText = "0"
					case gpuOffloadCustom:
						if st.gpuLayersText == "" || st.gpuLayersText == "-1" || st.gpuLayersText == "0" {
							st.gpuLayersText = "32"
						}
					}
				}
				collapseReveal(c, "service-params-gpu-custom", offloadMode == gpuOffloadCustom, t.Density.Tight, func() {
					field(c, tr(c, "services.params.gpu_custom_layers_label"), &st.gpuLayersText).Description(tr(c, "services.params.gpu_layers_desc"))
				})
			}
		})
	})
}

func (s *viewState) renderServiceCommandPreviewBox(c *ui.Context, modelAsset core.ModelAsset, hasModel bool, req core.StandaloneStartRequest) {
	t := tokens(c)
	cmdLine := s.buildServiceParamsCommandPreview(modelAsset, hasModel, req)
	ui.Column(c.Key("service-params-cmd-preview")).FillWidth().
		Padding(t.Density.Row).Radius(t.Radius.Control).Gap(t.Density.Tight).
		Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			balancedText(c, tr(c, "services.params.cmd_preview_label")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0)
			if iconButton(c, remixicon.Copy, tr(c, "services.params.cmd_copy"), components.IconButtonCompact).Clicked() {
				s.copyUsageText(c, cmdLine)
			}
		})
		ui.Scroll(c.Key("service-params-cmd-scroll")).FillWidth().MinHeight(64).MaxHeight(104).
			Transition(sizeHeightTransition(c)).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				cmdEl := ui.Text(c, cmdLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Selectable()
				studioTooltipIfTruncated(c, cmdEl, cmdLine, cmdLine, t.Type.Caption, false)
			})
		})
	})
}
