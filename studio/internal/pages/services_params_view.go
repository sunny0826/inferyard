package pages

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) serviceParamsDrawer(c *ui.Context) {
	titleKey := "services.params.title.new"
	switch s.serviceParams.mode {
	case serviceParamsModePreset:
		titleKey = "services.params.title.preset"
	case serviceParamsModeRunning:
		titleKey = "services.params.title.running"
	}
	drawer(c, &s.serviceParams.open, drawerOptions{
		Title: tr(c, titleKey),
		Width: c.Theme().Space(142),
	}, func(_ ui.Element) {
		t := tokens(c)
		st := &s.serviceParams
		var req core.StandaloneStartRequest
		var valid, canStart bool
		startLabel := tr(c, "services.params.action.start")
		if st.mode == serviceParamsModeRunning {
			startLabel = tr(c, "services.params.action.save_restart")
		}

		if !s.remoteView() {
			s.verifyTaskEngines()
		}
		engineOpts := s.availableStandaloneEngineOptions()
		if st.mode == serviceParamsModePreset {
			if m, ok := s.findModelAsset(st.model); ok && m.Available {
				engineOpts = s.standaloneEngineOptions(m)
			}
		}

		ui.Scroll(c.Key("service-params-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				s.renderServiceParamsCascade(c, engineOpts)

				modelAsset, foundModel := s.findModelAsset(st.model)
				hasModel := foundModel && modelAsset.Available
				collapseReveal(c, "service-params-model-missing", st.mode != serviceParamsModeNew && st.model != "" && !hasModel, t.Density.Tight, func() {
					noticeBanner(c, noticeBannerOptions{
						Kind:    stateWarning,
						Size:    bannerCompact,
						Message: tr(c, "services.params.model_missing"),
					})
				})

				if key := st.engine + "\x00" + st.model; st.engine != "" && st.model != "" && key != st.lastLookupKey {
					s.applyPresetForSelection(st.model, st.engine)
				}

				var validationErr string
				req, validationErr = s.parseServiceParamsRequest(modelAsset, hasModel)

				collapseReveal(c, "service-params-preset-bar", hasModel && st.engine != "", t.Density.Tight, func() {
					s.renderServiceParamsPresetBar(c, req, validationErr == "")
				})

				prevTier := st.tier
				tierVal := st.tier
				isCustom := st.tier == serviceParamsTierCustom
				tierOpts := []components.NativeSelectOption[string]{
					{Value: serviceParamsTierBalanced, Label: tr(c, "services.params.tier.balanced")},
					{Value: serviceParamsTierMemory, Label: tr(c, "services.params.tier.memory")},
					{Value: serviceParamsTierThroughput, Label: tr(c, "services.params.tier.throughput")},
				}
				ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).MinHeight(badgeRowMinHeight(c)).Children(func() {
						ui.Text(c, tr(c, "services.params.tier.label")).FontSize(t.Type.Caption).FontWeight(500).TextColor(t.Color.FgSecondary).Shrink(0).SingleLine()
						if isCustom {
							inlineBadge(c, tr(c, "services.params.tier.custom"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
						}
					})
					segmentedControlNoClamp(c, "service-params-tier", tr(c, "services.params.tier.label"), &tierVal, tierOpts).AlignSelf(ui.Start)
				})
				if tierVal != prevTier && tierVal != serviceParamsTierCustom {
					s.applyServiceParamsTier(tierVal)
					req, validationErr = s.parseServiceParamsRequest(modelAsset, hasModel)
				}

				cols := 2
				if compactLayout(c) {
					cols = 1
				}
				ctxOpts := standaloneContextOptions(modelAsset)
				ctxHint := ""
				if hasModel && modelAsset.ContextLength != nil && *modelAsset.ContextLength > 0 {
					ctxHint = trf(c, "models.serve.drawer.context_limit", "limit", formatContextTokens(*modelAsset.ContextLength))
				}
				ui.Grid(c).Columns(cols).Gap(t.Density.Row).Children(func() {
					prevCtx := st.contextPreset
					selectFieldStableHint(c, tr(c, "services.params.context_label"), ctxHint, &st.contextPreset, ctxOpts)
					if st.contextPreset != prevCtx {
						st.tier = serviceParamsTierCustom
					}
					field(c, tr(c, "services.params.port_label"), &st.portText).
						Placeholder(tr(c, "services.params.port_placeholder")).
						Description(tr(c, "services.params.port_desc"))
				})
				collapseReveal(c, "service-params-custom-ctx", st.contextPreset == standaloneCustomContext, t.Density.Tight, func() {
					field(c, tr(c, "models.serve.drawer.context_custom_label"), &st.customContext)
				})

				ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
					labeledCheckboxRow(c, tr(c, "services.params.lan_label"), tr(c, "services.params.lan_desc"), &st.lanAccess)
					collapseReveal(c, "service-params-lan-warn", st.lanAccess, t.Density.Tight, func() {
						noticeBanner(c, noticeBannerOptions{
							Kind:    stateWarning,
							Size:    bannerCompact,
							Message: tr(c, "services.params.lan_warning"),
						})
					})
				})

				req, validationErr = s.parseServiceParamsRequest(modelAsset, hasModel)
				budgetCtx := req.ContextSize
				if budgetCtx <= 0 {
					budgetCtx = 8192
				}
				budget, weightsGB, kvGB := s.estimateLocalMemoryBudgetWithFactor(st.model, st.engine, budgetCtx, req.GPULayers, s.serviceParamsKVFactor())
				displayBudget := budget
				if !hasModel {
					displayBudget.Known = false
				}
				s.serviceMemoryBreakdownBar(c, displayBudget, weightsGB, kvGB)

				s.renderServiceEngineTuningSection(c)
				req, validationErr = s.parseServiceParamsRequest(modelAsset, hasModel)

				componentFoldKeyed(c, "service-params-advanced", tr(c, "services.params.advanced_fold"), func() {
					ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
						collapseReveal(c, "service-params-threads", s.engineSupportsLlamaFlags(st.engine), t.Density.Tight, func() {
							field(c, tr(c, "services.params.threads_label"), &st.threadsText).Description(tr(c, "services.params.threads_desc"))
						})
						field(c, tr(c, "services.params.extra_args_label"), &st.extraArgsText).
							Placeholder("--temp 0.6").
							Description(tr(c, "services.params.extra_args_desc"))
					})
				})

				req, validationErr = s.parseServiceParamsRequest(modelAsset, hasModel)
				s.renderServiceCommandPreviewBox(c, modelAsset, hasModel, req)

				conflicts := s.detectServiceExtraArgsConflicts(st.extraArgsText)
				collapseReveal(c, "service-params-conflicts", len(conflicts) > 0, t.Density.Tight, func() {
					noticeBanner(c, noticeBannerOptions{
						Kind:    stateWarning,
						Size:    bannerCompact,
						Message: trf(c, "services.params.conflict_warning", "fields", strings.Join(conflicts, " / ")),
					})
				})
				collapseReveal(c, "service-params-validation", validationErr != "", t.Density.Tight, func() {
					noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: validationErr})
				})
				memErr := ""
				if hasModel && !budget.Known {
					memErr = s.standaloneMemoryShortfall(modelAsset)
				}
				collapseReveal(c, "service-params-mem-err", memErr != "", t.Density.Tight, func() {
					noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Message: memErr})
				})
				collapseReveal(c, "service-params-save-err", st.saveError != "", t.Density.Tight, func() {
					noticeBanner(c, noticeBannerOptions{Kind: stateDanger, Size: bannerCompact, Message: st.saveError})
				})

				memEnough := !budget.Known || budget.Enough
				engAsset, hasEng := s.findEngineAsset(st.engine)
				compatPair := !hasModel || !hasEng || s.compatibleStandaloneEngine(modelAsset, engAsset)
				valid = validationErr == "" && hasModel && compatPair && st.model != "" && st.engine != "" && len(engineOpts) > 0 && hasSelectOption(engineOpts, st.engine)
				canStart = valid && memEnough && memErr == "" && !s.standalone.isPreparing(st.model) && s.activeCanLaunchService()
			})
		})

		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Shrink(0).Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if outlineButton(c, tr(c, "services.params.action.cancel")).Clicked() {
				st.open = false
			}
			if outlineButton(c, tr(c, "services.params.action.save_only")).Disabled(!valid).Clicked() {
				if s.saveServicePresetFromRequest(req) {
					st.open = false
				}
			}
			if primaryButton(c, startLabel).Disabled(!canStart).Clicked() {
				st.saveError = ""
				restartID := ""
				if st.mode == serviceParamsModeRunning {
					restartID = st.serviceID
				}
				s.launchOrRestartService(req, restartID)
			}
		})
	})
}

func (s *viewState) renderServiceParamsCascade(c *ui.Context, engineOpts []components.NativeSelectOption[string]) {
	t := tokens(c)
	st := &s.serviceParams
	outerR := t.Radius.Inset
	pad := t.Density.Stack
	family := s.serviceParamsEngineFamily(st.engine)
	formatHint := tr(c, serviceParamsFormatKeyForFamily(family))

	cascade := ui.Column(c.Key("service-params-cascade")).FillWidth().
		Padding(pad).Radius(outerR).Gap(t.Density.Row).
		Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
		Transition(sizeHeightTransition(c))
	if st.mode != serviceParamsModeRunning {
		cascade.MinHeight(140)
	}
	cascade.Children(func() {
		if st.mode == serviceParamsModeRunning {
			keyValueRowWithIcon(c, tr(c, "services.params.engine_label"), st.engine, false, func() {
				renderBrandEngineIcon(c, s.engineIconHint(st.engine), 15, t.Color.FgPrimary)
			})
			keyValueRowWithIcon(c, tr(c, "services.params.model_label"), st.model, false, func() {
				renderBrandModelIcon(c, s.modelIconHint(st.model), 15)
			})
			return
		}

		if len(engineOpts) == 0 {
			st.engine = ""
			if !s.remoteView() && s.checks.Checking > 0 {
				prettyText(c, trf(c, "dashboard.candidate.verifying_engines", "count", s.checks.Checking)).TextColor(c.Theme().TextMuted)
			} else if s.remoteView() || !s.engineVerifyPending {
				noticeBanner(c, noticeBannerOptions{
					Kind:    stateWarning,
					Size:    bannerCompact,
					Message: tr(c, "models.serve.drawer.no_engine"),
					Actions: func() {
						if sizedButton(c, components.ButtonOutline, sizeSM, tr(c, "services.params.go_engines")).Clicked() {
							st.open = false
							s.navigateTo("engines", "")
						}
					},
				})
			}
			return
		}

		if !hasSelectOption(engineOpts, st.engine) {
			st.engine = s.defaultServiceEngineChoice()
			if st.engine == "" {
				st.engine = engineOpts[0].Value
			}
		}
		prevEngine := st.engine
		s.engineSelectField(c, "service-params-engine-select", tr(c, "services.params.engine_label"), formatHint, &st.engine, engineOpts)
		if st.engine != prevEngine {
			family = s.serviceParamsEngineFamily(st.engine)
			formatHint = tr(c, serviceParamsFormatKeyForFamily(family))
		}

		if st.mode == serviceParamsModePreset {
			keyValueRowWithIcon(c, tr(c, "services.params.model_label"), st.model, false, func() {
				renderBrandModelIcon(c, s.modelIconHint(st.model), 15)
			})
			return
		}

		modelOpts := s.compatibleModelSelectOptions(st.engine)
		if len(modelOpts) == 0 {
			st.model = ""
			noticeBanner(c, noticeBannerOptions{
				Kind:    stateWarning,
				Size:    bannerCompact,
				Message: trf(c, "services.params.no_compat_models", "format", formatHint),
				Actions: func() {
					if sizedButton(c, components.ButtonOutline, sizeSM, tr(c, "services.params.go_models")).Clicked() {
						st.open = false
						s.navigateTo("models", "")
					}
				},
			})
			return
		}

		if !hasSelectOption(modelOpts, st.model) {
			st.model = s.defaultServiceModelForEngine(st.engine)
		}
		var modelHintParts []string
		if len(modelOpts) == 1 {
			modelHintParts = append(modelHintParts, tr(c, "services.params.compat_models_one"))
		} else {
			modelHintParts = append(modelHintParts, trf(c, "services.params.compat_models_many", "count", strconv.Itoa(len(modelOpts))))
		}
		if m, ok := s.findModelAsset(st.model); ok {
			if meta := formatModelCompactMeta(m); meta != "" {
				modelHintParts = append(modelHintParts, meta)
			}
		}
		s.modelSelectField(c, "service-params-model-select", tr(c, "services.params.model_label"), joinParts(modelHintParts), &st.model, modelOpts)
	})
}

func (s *viewState) renderServiceParamsPresetBar(c *ui.Context, req core.StandaloneStartRequest, valid bool) {
	t := tokens(c)
	st := &s.serviceParams
	presets := s.lookupServicePresets(st.model, st.engine)

	presetOpts := []components.NativeSelectOption[string]{
		{Value: "", Label: tr(c, "services.params.preset.default")},
	}
	for _, p := range presets {
		name := strings.TrimSpace(p.PresetName)
		if name == "" {
			continue
		}
		presetOpts = append(presetOpts, components.NativeSelectOption[string]{Value: name, Label: name})
	}
	if choice := strings.TrimSpace(st.presetChoice); choice != "" && !hasSelectOption(presetOpts, choice) {
		presetOpts = append(presetOpts, components.NativeSelectOption[string]{Value: choice, Label: choice})
		st.presetChoice = choice
	} else if !hasSelectOption(presetOpts, st.presetChoice) {
		st.presetChoice = ""
	}

	ui.Column(c.Key("service-params-presets")).FillWidth().Gap(t.Density.Tight).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.End).Gap(t.Density.Row).Children(func() {
			prevChoice := st.presetChoice
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				selectField(c, tr(c, "services.params.preset.label"), "", &st.presetChoice, presetOpts)
			})
			if st.presetChoice != prevChoice {
				if st.presetChoice == "" {
					if def, ok := s.lookupServicePreset(st.model, st.engine); ok && strings.TrimSpace(def.PresetName) == "" {
						s.populateServiceParamsFromPreset(def)
					} else {
						s.resetServiceParamsToDefault()
					}
				} else {
					for _, p := range presets {
						if strings.TrimSpace(p.PresetName) == st.presetChoice {
							s.populateServiceParamsFromPreset(p)
							st.presetChoice = strings.TrimSpace(p.PresetName)
							break
						}
					}
				}
			}
			studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
				if outlineIconButton(c, remixicon.Plus, tr(c, "services.params.preset.save_as")).Clicked() {
					st.savingNamedPreset = !st.savingNamedPreset
				}
				if outlineIconButton(c, remixicon.RotateCw, tr(c, "services.params.action.reset_defaults")).Clicked() {
					s.resetServiceParamsToDefault()
				}
			})
		})
		collapseReveal(c, "service-params-save-named", st.savingNamedPreset, t.Density.Tight, func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				box := studioTextBox(c, &st.namedPresetDraft).Grow(1).MinWidth(0).
					Label(tr(c, "services.params.preset.name_label")).
					Placeholder(tr(c, "services.params.preset.name_placeholder"))
				canSaveNamed := valid && strings.TrimSpace(st.namedPresetDraft) != ""
				saveNamed := func() {
					if s.saveServicePresetWithName(req, st.namedPresetDraft) {
						st.savingNamedPreset = false
						st.namedPresetDraft = ""
					}
				}
				if box.Submitted() && canSaveNamed {
					saveNamed()
				}
				if sizedButton(c, components.ButtonSecondary, sizeMD, tr(c, "services.params.preset.save_confirm")).
					Disabled(!canSaveNamed).Clicked() {
					saveNamed()
				}
			})
		})
	})
}
