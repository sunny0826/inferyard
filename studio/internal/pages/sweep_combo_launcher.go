package pages

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

const (
	sweepModeCombo  = "combo"
	sweepModeParams = "params"
)

type sweepComboLauncher struct {
	engines, models   map[string]bool
	context, promoteK string
	values            map[string]map[core.RunParamField]map[string]bool
	custom            map[string]map[core.RunParamField]string
	plan              *core.SweepComboPlan
	planErr           *core.ApiError
	planKey           string
}

func (l *sweepComboLauncher) init() {
	if l.engines == nil {
		l.engines, l.models = map[string]bool{}, map[string]bool{}
		l.values, l.custom = map[string]map[core.RunParamField]map[string]bool{}, map[string]map[core.RunParamField]string{}
	}
}

func (l *sweepComboLauncher) familyState(family string) (map[core.RunParamField]map[string]bool, map[core.RunParamField]string) {
	l.init()
	if l.values[family] == nil {
		l.values[family], l.custom[family] = map[core.RunParamField]map[string]bool{}, map[core.RunParamField]string{}
	}
	return l.values[family], l.custom[family]
}

func sweepFamilyLabel(family string) string {
	if family == "vllm" {
		return "vLLM"
	}
	return starterEngineLabel(family)
}

func (s *viewState) sweepComboEngineAssets() []core.EngineAsset {
	var out []core.EngineAsset
	for _, eng := range s.activeRegistry().Engines {
		if s.isStandaloneEngineUsable(eng) {
			eng.Family = s.serviceParamsEngineFamily(eng.Name)
			out = append(out, eng)
		}
	}
	return out
}

func (s *viewState) sweepComboModelAssets() []core.ModelAsset {
	var out []core.ModelAsset
	for _, m := range s.activeRegistry().Models {
		if m.Available {
			out = append(out, m)
		}
	}
	return out
}

func parseSweepOptionalInt(raw string, lo, hi int64) (int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	return n, err == nil && n >= lo && n <= hi
}

func (s *viewState) sweepComboRequest() (core.SweepComboRequest, []core.EngineAsset, []core.ModelAsset, string) {
	l := &s.sweepState().combo
	l.init()
	var req core.SweepComboRequest
	var engines []core.EngineAsset
	var models []core.ModelAsset
	var families []string
	for _, eng := range s.sweepComboEngineAssets() {
		if l.engines[eng.Name] {
			engines = append(engines, eng)
			req.Engines = append(req.Engines, eng.Name)
			if !slices.Contains(families, eng.Family) && len(core.SweepAxesForFamily(eng.Family)) > 0 {
				families = append(families, eng.Family)
			}
		}
	}
	for _, m := range s.sweepComboModelAssets() {
		if l.models[m.Name] {
			models = append(models, m)
			req.Models = append(req.Models, m.Name)
		}
	}
	if len(engines) == 0 || len(models) == 0 {
		return req, engines, models, l10n.TR("sweep.combo.block.pick")
	}
	ctx, ok := parseSweepOptionalInt(l.context, 1, 1<<24)
	if !ok {
		return req, engines, models, l10n.TR("sweep.block.base_context")
	}
	k, ok := parseSweepOptionalInt(l.promoteK, 1, core.SweepMaxItems)
	if !ok {
		return req, engines, models, l10n.TR("sweep.combo.block.promote_k")
	}
	req.ContextSize, req.PromoteK = ctx, int(k)
	for _, family := range families {
		values, custom := l.familyState(family)
		axes, axisErr := collectSweepAxes(family, values, custom, core.ModelAsset{}, false)
		if axisErr != "" {
			return req, engines, models, axisErr
		}
		if len(axes) > 0 {
			req.Round2Axes = append(req.Round2Axes, core.SweepFamilyAxes{Family: family, Axes: axes})
		}
	}
	return req, engines, models, ""
}

func (s *viewState) refreshSweepComboPlan() {
	l := &s.sweepState().combo
	req, engines, models, reason := s.sweepComboRequest()
	if reason != "" {
		l.planKey, l.plan, l.planErr = "", nil, nil
		return
	}
	capturedAt, snapshot, services := s.sweepEnvKey()
	raw, _ := json.Marshal([]any{s.activeNodeID(), req, capturedAt, snapshot, services})
	if string(raw) == l.planKey {
		return
	}
	l.planKey = string(raw)
	if s.service == nil {
		norm, e := core.NormalizeSweepComboRequest(req)
		if e != nil {
			l.plan, l.planErr = nil, e
			return
		}
		plan := core.BuildSweepCombos(norm, engines, models)
		l.plan, l.planErr = &plan, core.FinishSweepComboPlan(norm, &plan)
		return
	}
	plan, e := s.service.PlanSweepCombosOn(s.activeNodeID(), req)
	l.plan, l.planErr = &plan, e
}

func (s *viewState) sweepComboBlockReason() string {
	l := s.sweepState()
	if reason := s.sweepNodeBlockReason(); reason != "" {
		return reason
	}
	if s.busy {
		return l10n.TR("speed.block.busy")
	}
	if _, _, _, reason := s.sweepComboRequest(); reason != "" {
		return reason
	}
	switch {
	case l.combo.planErr != nil:
		return human(l.combo.planErr.Code)
	case l.combo.plan == nil:
		return l10n.TR("sweep.combo.block.pick")
	}
	if _, ok := parseSweepSpeedFloor(l.speedFloor); !ok {
		return l10n.TR("sweep.block.speed_floor")
	}
	return ""
}

type sweepComboPreviewCache struct {
	plan *core.SweepComboPlan
}

func (s *viewState) sweepModeSwitch(c *ui.Context) bool {
	if s.speed == nil || !s.speed.sweep {
		return false
	}
	l := s.sweepState()
	t := tokens(c)
	ui.Column(c.Key("sweep-mode-wrap")).FillWidth().Gap(0).Children(func() {
		ui.Row(c.Key("sweep-mode-bar")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, tr(c, "sweep.mode.label")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
				segmentedControl(c, tr(c, "sweep.mode.label"), &l.mode, []components.NativeSelectOption[string]{
					{Value: sweepModeCombo, Label: tr(c, "sweep.mode.combo")},
					{Value: sweepModeParams, Label: tr(c, "sweep.mode.params")},
				})
			})
			ui.Box(c).Grow(1)
			s.renderSweepBundlePill(c)
		})
		modeIdx := 0
		if l.mode != sweepModeCombo {
			modeIdx = 1
		}
		host := ui.Column(c.Key("sweep-mode-panels")).FillWidth().Transition(sizeHeightTransition(c))
		swap := beginViewSwap(host, fmt.Sprint(modeIdx), modeIdx, true)
		host.Children(func() {
			if l.mode == sweepModeCombo {
				panel := ui.Column(c.Key("sweep-mode-panel-0")).FillWidth().
					Gap(t.Density.CardGap).Padding(t.Density.CardGap, 0, 0, 0)
				swap.enter(c, panel)
				panel.Children(func() {
					s.sweepComboSelection(c)
				})
			}
		})
	})
	return l.mode == sweepModeCombo
}

func (s *viewState) sweepComboSelection(c *ui.Context) {
	l := s.sweepState()
	cl := &l.combo
	cl.init()
	t := tokens(c)
	engines := s.sweepComboEngineAssets()
	models := s.sweepComboModelAssets()

	pickedEngines := 0
	for _, eng := range engines {
		if cl.engines[eng.Name] {
			pickedEngines++
		}
	}
	pickedModels := 0
	for _, m := range models {
		if cl.models[m.Name] {
			pickedModels++
		}
	}

	pickCols := 2
	if compactLayout(c) {
		pickCols = 1
	}
	ui.Grid(c.Key("sweep-combo-pick-grid")).FillWidth().Columns(pickCols).Gap(t.Density.Stack).Children(func() {
		engCard := ui.Column(c.Key("sweep-combo-engines")).FillWidth().MinWidth(0).
			Radius(t.Radius.Inset).Background(t.Color.Sunken.Alpha(.45)).Border(1, t.Color.BorderSubtle).Clip().
			Role(ui.RoleGroup).Label(tr(c, "sweep.combo.engines"))
		engSearch := ui.Local(engCard, "combo-eng-search", func() selectSearchState { return selectSearchState{} })
		engCard.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack).Background(t.Color.Surface.Alpha(.65)).Children(func() {
				components.Icon(c, remixicon.Server).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
				ui.Text(c, tr(c, "sweep.combo.engines")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
				inlineBadge(c, fmt.Sprintf("%d / %d", pickedEngines, len(engines)), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
			})
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			multiSelectFilterToolbar(c, "combo-eng-bar", tr(c, "sweep.combo.engines"), &engSearch.query, len(engines), pickedEngines == len(engines), pickedEngines == 0,
				func() {
					for _, e := range engines {
						if selectQueryMatches(engSearch.query, e.Name) {
							cl.engines[e.Name] = true
						}
					}
				},
				func() { clear(cl.engines) },
			)
			matchedEng := 0
			components.ScrollView(c, components.ScrollViewOptions{}).FillWidth().MaxHeight(196).Children(func() {
				ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row).Children(func() {
					for _, eng := range engines {
						backend := s.engineComputeBackend(eng)
						a11y := computeBackendChoiceLabel(eng.Name, backend)
						if !selectQueryMatches(engSearch.query, eng.Name, a11y) {
							continue
						}
						matchedEng++
						checked := cl.engines[eng.Name]
						engCopy := eng
						sweepAssetCheckRow(c, "combo-eng-"+engCopy.Name, a11y, engCopy.Name, &checked,
							func() { engineIconBox(c, s.engineIconHint(engCopy.Name), 22, t.Radius.SM) },
							func() { computeBackendBadge(c, backend) },
						)
						cl.engines[eng.Name] = checked
					}
					if matchedEng == 0 {
						studioSelectNoMatch(c, engSearch.query, len(engines))
					}
				})
			})
		})

		mdlCard := ui.Column(c.Key("sweep-combo-models")).FillWidth().MinWidth(0).
			Radius(t.Radius.Inset).Background(t.Color.Sunken.Alpha(.45)).Border(1, t.Color.BorderSubtle).Clip().
			Role(ui.RoleGroup).Label(tr(c, "sweep.combo.models"))
		mdlSearch := ui.Local(mdlCard, "combo-mdl-search", func() selectSearchState { return selectSearchState{} })
		mdlCard.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack).Background(t.Color.Surface.Alpha(.65)).Children(func() {
				components.Icon(c, remixicon.Box).Size(14, 14).TextColor(t.Color.FgSecondary).Shrink(0)
				ui.Text(c, tr(c, "sweep.combo.models")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
				inlineBadge(c, fmt.Sprintf("%d / %d", pickedModels, len(models)), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
			})
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			multiSelectFilterToolbar(c, "combo-mdl-bar", tr(c, "sweep.combo.models"), &mdlSearch.query, len(models), pickedModels == len(models), pickedModels == 0,
				func() {
					for _, m := range models {
						if selectQueryMatches(mdlSearch.query, m.Name, modelLabel(m)) {
							cl.models[m.Name] = true
						}
					}
				},
				func() { clear(cl.models) },
			)
			matchedMdl := 0
			components.ScrollView(c, components.ScrollViewOptions{}).FillWidth().MaxHeight(196).Children(func() {
				ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row).Children(func() {
					for _, m := range models {
						if !selectQueryMatches(mdlSearch.query, m.Name, modelLabel(m)) {
							continue
						}
						matchedMdl++
						checked := cl.models[m.Name]
						mCopy := m
						fmtTag := core.ModelFormatLabel(mCopy.Format)
						sweepAssetCheckRow(c, "combo-mdl-"+mCopy.Name, modelLabel(mCopy), mCopy.Name, &checked,
							func() { modelIconBox(c, s.modelIconHint(mCopy.Name), 22, t.Radius.SM) },
							func() {
								if fmtTag != "" {
									inlineBadge(c, fmtTag, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
								}
							},
						)
						cl.models[m.Name] = checked
					}
					if matchedMdl == 0 {
						studioSelectNoMatch(c, mdlSearch.query, len(models))
					}
				})
			})
		})
	})

	cols := 3
	if compactLayout(c) {
		cols = 1
	}
	round1Box := ui.Column(c.Key("sweep-combo-round1-settings")).FillWidth().
		Radius(t.Radius.Inset).Background(t.Color.Sunken.Alpha(.45)).Border(1, t.Color.BorderSubtle).
		Padding(t.Density.Stack).Gap(t.Density.Stack)
	previewCache := ui.Local(round1Box, "sweep-combo-preview-cache", func() sweepComboPreviewCache {
		return sweepComboPreviewCache{}
	})
	round1Box.Children(func() {
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Stack).Children(func() {
			monoField(c, tr(c, "sweep.combo.context"), "", strconv.Itoa(core.SweepDefaultComboContext), "", &cl.context)
			monoField(c, tr(c, "sweep.combo.promote_k"), "", strconv.Itoa(core.SweepDefaultPromoteK), "", &cl.promoteK)
			monoField(c, tr(c, "sweep.speed_floor.label"), "", "20", "", &l.speedFloor)
		})
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		s.reasoningModeView(c)
	})

	var familyOrder, activeFamilies []string
	for _, eng := range engines {
		if len(core.SweepAxesForFamily(eng.Family)) == 0 {
			continue
		}
		if !slices.Contains(familyOrder, eng.Family) {
			familyOrder = append(familyOrder, eng.Family)
		}
		if cl.engines[eng.Name] && !slices.Contains(activeFamilies, eng.Family) {
			activeFamilies = append(activeFamilies, eng.Family)
		}
	}
	for _, family := range familyOrder {
		fam := family
		collapseReveal(c, "sweep-combo-r2-"+fam, slices.Contains(activeFamilies, fam), 0, func() {
			values, custom := cl.familyState(fam)
			renderSweepAxisSection(
				c,
				"combo-"+fam+"-",
				trf(c, "sweep.combo.round2_family", "family", sweepFamilyLabel(fam)),
				func() { engineIconBox(c, fam, 20, t.Radius.SM) },
				fam,
				values,
				custom,
				core.ModelAsset{},
				false,
			)
		})
	}
	s.refreshSweepComboPlan()
	s.sweepComboPreview(c, previewCache, pickedEngines > 0 && pickedModels > 0)
	s.sweepStartRow(c)
}

func (s *viewState) sweepComboPreview(c *ui.Context, cache *sweepComboPreviewCache, hasPicks bool) {
	cl := &s.sweepState().combo
	t := tokens(c)
	var plan *core.SweepComboPlan
	stale := false
	if cl.plan != nil && cl.planErr == nil && len(cl.plan.Items) > 0 {
		plan = cl.plan
		if cache != nil {
			cache.plan = plan
		}
	} else if cl.planErr == nil && hasPicks && cache != nil && cache.plan != nil && len(cache.plan.Items) > 0 {
		plan = cache.plan
		stale = true
	} else if cache != nil && !hasPicks {
		cache.plan = nil
	}
	collapseReveal(c, "sweep-combo-preview-reveal", plan != nil && len(plan.Items) > 0, 0, func() {
		pending := 0
		for _, it := range plan.Items {
			if it.Status == core.SweepItemPending {
				pending++
			}
		}
		summary := trf(c, "sweep.combo.preview.summary", "total", len(plan.Items), "pending", pending,
			"excluded", len(plan.Items)-pending, "round2", plan.Round2Max)
		render := func() {
			renderSweepPlanPreview(c, "sweep-combo-preview", summary, len(plan.Items), func(i int) {
				it := plan.Items[i]
				excluded := it.Status == core.SweepItemExcluded
				detail := ""
				if excluded {
					detail = sweepExcludeLabelFor(c, it.Reason)
					if it.EstimatedGB != nil && it.AvailableGB != nil {
						est, avail := formatSweepMemoryPair(*it.EstimatedGB, *it.AvailableGB)
						detail += " · " + trf(c, "sweep.preview.memory", "estimated", est, "available", avail)
					}
				}
				textColor := t.Color.FgPrimary
				if excluded {
					textColor = t.Color.FgTertiary
				}
				ui.Row(c.Key(fmt.Sprintf("sweep-combo-row-%d", it.Index))).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
					Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.SM).Children(func() {
					ui.Box(c).Width(28).Shrink(0).Children(func() {
						ui.Text(c, fmt.Sprintf("#%d", it.Index+1)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
					})
					engineIconBox(c, s.engineIconHint(it.Request.Engine), 18, t.Radius.SM)
					ui.Text(c, it.Request.Engine+" · "+it.Request.Model).FontSize(t.Type.Caption).TextColor(textColor).Grow(1).MinWidth(0)
					if excluded {
						inlineBadge(c, detail, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
					} else {
						inlineBadge(c, tr(c, "sweep.item.status.pending"), stateActive, badgeOptions{Size: sizeSM, Style: badgeDot})
					}
				})
			})
		}
		if stale {
			ui.Box(c).FillWidth().Opacity(0.55).Children(render)
			return
		}
		render()
	})
}

func (s *viewState) startSweepCombo(floor float64, confirmed []string, stopRunning bool) {
	req, _, _, reason := s.sweepComboRequest()
	cl := &s.sweepState().combo
	if reason != "" || cl.plan == nil || cl.planErr != nil {
		return
	}
	if s.preview != nil {
		norm, _ := core.NormalizeSweepComboRequest(req)
		items := make([]core.SweepItem, len(cl.plan.Items))
		running := false
		for i, pi := range cl.plan.Items {
			items[i] = core.SweepItem{SweepPlanItem: pi, Round: 1}
			if !running && pi.Status == core.SweepItemPending {
				items[i].Status, running = core.SweepItemRunning, true
			}
		}
		if !running {
			return
		}
		s.openPreviewSweep(core.SweepRecord{SchemaVersion: 1, ID: "previewcombo0001", NodeID: core.LocalNodeID, State: core.SweepStateRunning,
			CreatedAt: "2026-11-30T10:30:00Z", UpdatedAt: "2026-11-30T10:30:05Z", Bundle: core.SweepBundle, ReasoningMode: s.effectiveReasoningMode(),
			SpeedFloorTPS: floor, Base: items[0].Request, Items: items, Mode: core.SweepModeCombo,
			Combo: &core.SweepCombo{Engines: norm.Engines, Models: norm.Models, ContextSize: norm.ContextSize, PromoteK: norm.PromoteK,
				TieQuestions: core.SweepTieQuestions, Round2Axes: norm.Round2Axes}})
		return
	}
	s.submitSweep(core.SweepStartRequest{Combo: &req, ReasoningMode: s.effectiveReasoningMode(), SpeedFloorTPS: floor,
		StopRunningServices: stopRunning, ConfirmedStopServices: confirmed})
}
