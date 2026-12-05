package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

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
		switch family {
		case "vllm":
			sectionTitleKey = "services.params.tuning.vllm_title"
		case "mlx-lm":
			sectionTitleKey = "services.params.tuning.mlx_title"
		}

		ui.Column(c.Key("service-engine-tuning-card")).FillWidth().
			Padding(t.Density.Stack).Radius(t.Radius.Inset).Gap(t.Density.Row).
			Border(1, t.Color.BorderSubtle).Transition(sizeHeightTransition(c)).Children(func() {
			ui.Text(c, tr(c, sectionTitleKey)).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary)

			switch family {
			case "vllm":
				ui.Grid(c).Columns(cols).Gap(t.Density.Row).Children(func() {
					prevMem, prevTP, prevKV, prevSeq := st.vllmMemUtil, st.vllmTP, st.vllmKVDtype, st.vllmMaxSeqs
					selectField(c, tr(c, "services.params.vllm_mem_label"), "", &st.vllmMemUtil, []components.NativeSelectOption[string]{
						{Value: "", Label: tr(c, "services.params.opt.engine_default")},
						{Value: "0.85", Label: "85%"},
						{Value: "0.90", Label: "90%"},
						{Value: "0.95", Label: "95%"},
					})
					selectField(c, tr(c, "services.params.vllm_tp_label"), "", &st.vllmTP, []components.NativeSelectOption[string]{
						{Value: "", Label: tr(c, "services.params.vllm_tp_1")},
						{Value: "2", Label: tr(c, "services.params.vllm_tp_2")},
						{Value: "4", Label: tr(c, "services.params.vllm_tp_4")},
					})
					selectField(c, tr(c, "services.params.kv_cache_label"), "", &st.vllmKVDtype, []components.NativeSelectOption[string]{
						{Value: "", Label: tr(c, "services.params.opt.engine_default")},
						{Value: "fp8", Label: tr(c, "services.params.kv_fp8")},
					})
					selectField(c, tr(c, "services.params.parallel_label"), "", &st.vllmMaxSeqs, []components.NativeSelectOption[string]{
						{Value: "", Label: tr(c, "services.params.opt.engine_default")},
						{Value: "16", Label: "16"},
						{Value: "64", Label: "64"},
						{Value: "256", Label: "256"},
					})
					if st.vllmMemUtil != prevMem || st.vllmTP != prevTP || st.vllmKVDtype != prevKV || st.vllmMaxSeqs != prevSeq {
						st.tier = serviceParamsTierCustom
					}
				})
			case "mlx-lm":
				prevTok := st.mlxMaxTokens
				selectField(c, tr(c, "services.params.mlx_max_tokens_label"), "", &st.mlxMaxTokens, []components.NativeSelectOption[string]{
					{Value: "", Label: tr(c, "services.params.opt.engine_default")},
					{Value: "4096", Label: "4K (4,096)"},
					{Value: "8192", Label: "8K (8,192)"},
					{Value: "16384", Label: "16K (16,384)"},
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
				ui.Grid(c).Columns(cols).Gap(t.Density.Row).Children(func() {
					prevKV, prevPar := st.kvCacheType, st.parallelSlots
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
					selectField(c, tr(c, "services.params.parallel_label"), "", &st.parallelSlots, []components.NativeSelectOption[string]{
						{Value: "", Label: tr(c, "services.params.parallel_1")},
						{Value: "2", Label: "2"},
						{Value: "4", Label: tr(c, "services.params.parallel_4")},
					})
					prevFA := st.flashAttn
					labeledSwitchRow(c, tr(c, "services.params.flash_attn_label"), tr(c, "services.params.flash_attn_desc"), tr(c, "services.params.flash_attn_label"), &st.flashAttn)
					if st.kvCacheType != prevKV || st.parallelSlots != prevPar || st.flashAttn != prevFA {
						st.tier = serviceParamsTierCustom
					}
				})
				if offloadMode != prevOffload {
					st.gpuOffloadMode = offloadMode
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
	outerR := t.Radius.Control
	pad := t.Density.Row

	ui.Column(c.Key("service-params-cmd-preview")).FillWidth().
		Padding(pad).Radius(outerR).Gap(t.Density.Tight).
		Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Text(c, tr(c, "services.params.cmd_preview_label")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0)
			if iconButton(c, remixicon.Copy, tr(c, "services.params.cmd_copy"), components.IconButtonCompact).Clicked() {
				if s.preview != nil {
					s.enqueueStatusToast(tr(c, "services.usage.toast.copied_preview"))
				} else {
					c.WriteClipboardThen(cmdLine, func(err error) {
						if err != nil {
							s.enqueueErrorToast(l10n.TR("services.usage.toast.copy_failed"))
							return
						}
						s.enqueueStatusToast(l10n.TR("services.usage.toast.copied"))
					})
				}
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
