package pages

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
	"inferyard/studio/internal/inferyard"
)

// Keep the advertised engine, the size preview and the launch preset tied to
// the very same version. Scanned metadata takes precedence over catalog hints.
type catalogLaunch struct {
	model            core.ModelAsset
	engine           core.EngineAsset
	opt              starterOption
	installed, ready bool
	missingSource    bool
	fit              inferyard.ModelCatalogFit
	evidence         *inferyard.ModelCatalogEvidence
}

func (s *viewState) catalogLaunchFor(fam inferyard.ModelCatalogFamily, v inferyard.ModelCatalogVariant) catalogLaunch {
	entry := core.CatalogEntryFromVariant(fam, v, "en")
	opt := starterOptionFromVariant(v, "en")
	m, installed := s.matchFilteredCatalogModel(entry, opt)
	if !installed {
		m = core.CatalogVariantModel(fam, v)
	}
	filter := modelCatalogUIState{engineFilter: opt.Engine}
	if s.catalogEngineFilterActive() {
		filter.engineName = s.modelCatalog.engineName
	}
	engines := s.catalogFilterEngines(&filter)
	if installed && !s.catalogEngineFilterActive() {
		if candidate, found := s.findEngineAsset(s.defaultServiceEngineForModel(m.Name)); found {
			engines = []core.EngineAsset{s.engineAssetForCompat(candidate)}
		}
	}
	eng, ok := catalogVariantEngine(m, opt.Engine, v.Fit.Backend, engines)
	ready := ok && eng.Name != "" && s.isStandaloneEngineUsable(eng)
	if !ok {
		eng = core.EngineAsset{Family: opt.Engine}
	}
	if ready {
		v = catalogVariantForEngine(v, eng)
		opt = starterOptionFromVariant(v, "en")
	}
	opt.RecommendedContext = s.starterContext(opt, m)
	plan := catalogLaunch{model: m, engine: eng, opt: opt, installed: installed, ready: ready, fit: v.Fit, evidence: v.Evidence}
	if !installed && s.remoteView() {
		plan.missingSource = remoteCatalogModelRequest(entry, s.nodes.remoteModelSource).SourceURL == ""
	}
	plan.fit = s.catalogLaunchFit(plan, v, entry)
	return plan
}

func (plan catalogLaunch) canRecommend() bool {
	return !plan.missingSource && plan.fit.Level != "incompatible"
}

func (plan catalogLaunch) canLaunch() bool {
	return plan.installed && plan.ready && plan.fit.Level != "incompatible"
}

func (s *viewState) catalogLaunchFit(plan catalogLaunch, v inferyard.ModelCatalogVariant, entry core.CatalogEntry) inferyard.ModelCatalogFit {
	m, eng, opt, installed := plan.model, plan.engine, plan.opt, plan.installed
	// The pack profile already estimates resident host memory, including overhead.
	if !installed && (v.Fit.Level == "hybrid" || isPolystrataCatalogEntry(entry)) {
		budget := s.memorySummaryForPool(s.localHardwareMemoryBudget(true))
		if !budget.Known {
			return v.Fit
		}
		budget.EstimatedGB = float64(v.Fit.MemUsedBytes) / uiBytesPerGiB
		budget.Enough = budget.EstimatedGB <= budget.RemainingGB
		return budgetedCatalogFit(v.Fit, budget)
	}
	mem := m.EffectiveMemoryBytes()
	if mem == nil || *mem <= 0 {
		mem = &v.DownloadBytes
	}
	var modelName string
	if installed {
		modelName = m.Name
	}
	budget, _, _ := s.modelMemoryBudget(mem, modelName, eng.Name, opt.RecommendedContext, nil, core.ExtraArgsKVFactor(opt.Engine, opt.RecommendedArgs))
	return budgetedCatalogFit(v.Fit, budget)
}

func budgetedCatalogFit(fit inferyard.ModelCatalogFit, budget core.ServiceMemoryBudget) inferyard.ModelCatalogFit {
	if budget.EstimatedGB > 0 && fit.Level != "incompatible" {
		fit.MemUsedBytes = int64(budget.EstimatedGB * uiBytesPerGiB)
		if budget.Known {
			fit.MemCapBytes = int64(budget.RemainingGB * uiBytesPerGiB)
		}
		if fit.MemCapBytes > 0 {
			fit.MemRatio = float64(fit.MemUsedBytes) / float64(fit.MemCapBytes)
		}
		if budget.Known && !budget.Enough {
			fit.Level, fit.ReasonCode = "incompatible", "launch_memory"
		} else if fit.MemRatio >= .85 && fit.Level != "hybrid" {
			fit.Level, fit.ReasonCode = "tight", "tight_memory"
		}
	}
	return fit
}

func (plan catalogLaunch) engineLabel() string {
	if plan.engine.Name == "" {
		return starterEngineLabel(plan.opt.Engine)
	}
	return strings.Join(nonEmptyStrings(modelEngineLabel(plan.engine), core.EngineDisplayVersion(plan.engine)), " ")
}

func (s *viewState) catalogLocalSpeed(plan catalogLaunch) float64 {
	if !plan.installed || !plan.ready {
		return 0
	}
	return s.modelEngineEvidence(plan.model).EngineSpeeds()[core.NormalizeEvidenceEngineKey(plan.engine.Family)].TokensPerSecond
}

func catalogLaunchReason(c *ui.Context, plan catalogLaunch) string {
	fit := plan.fit
	if fit.ReasonCode == "launch_memory" {
		return tr(c, "services.params.memory.over_budget")
	}
	var parts []string
	if plan.ready {
		parts = append(parts, tr(c, "models.catalog.spot.engine_ready"))
	} else if ev := plan.evidence; ev != nil && ev.HardwareLabel != "" {
		parts = append(parts, trf(c, "models.catalog.spot.test_device", "hardware", ev.HardwareLabel))
	}
	parts = append(parts, catalogBudgetReason(c, plan))
	return cmp.Or(strings.Join(nonEmptyStrings(parts...), " "), tr(c, "models.catalog.spot.primary_why"))
}

func catalogBudgetReason(c *ui.Context, plan catalogLaunch) string {
	fit := plan.fit
	if fit.MemCapBytes >= fit.MemUsedBytes && fit.MemUsedBytes > 0 && fit.Level != "hybrid" {
		return trf(c, "models.catalog.spot.headroom", "context", starterContextShort(plan.opt.RecommendedContext), "free", fmt.Sprintf("%.1f", float64(fit.MemCapBytes-fit.MemUsedBytes)/uiBytesPerGiB))
	} else if fit.ReasonCode != "" {
		return catalogFitReasonText(c, fit)
	}
	return ""
}

func (s *viewState) renderCatalogNextAction(c *ui.Context, fam inferyard.ModelCatalogFamily, v inferyard.ModelCatalogVariant, opts unifiedCatalogOpts, plan catalogLaunch) {
	if !plan.installed {
		s.renderCatalogVariantCTA(c, fam, v, opts, false)
		return
	}
	if !plan.ready {
		ch := s.modelEngineChoices(plan.model, s.modelEngineInventory(s.activeRegistry().Engines))
		for _, build := range ch.install {
			if build.Family == plan.opt.Engine && (!s.catalogEngineFilterActive() || s.modelCatalog.engineName == "") {
				s.renderModelEngineInstall(c, plan.model, build, ch.releases[build.Name], true)
				return
			}
		}
		label := tr(c, pick(ch.checking, "engine.badge.checking", "models.catalog.spot.check_engine"))
		button(c, label).Disabled(ch.checking).OnClick(func() { s.navigateTo("engines", "") })
		return
	}
	if _, running := s.findRunningServiceByModelEngine(plan.model.Name, plan.engine.Name); running {
		primaryButton(c, tr(c, "overview.rec.action.view_service")).OnClick(func() { s.navigateTo("services", "") })
		return
	}
	label := trf(c, "models.card.launch", "engine", modelEngineLabel(plan.engine))
	sizedIconLabelButton(c, components.ButtonPrimary, sizeMD, buttonIconLeading, remixicon.Play, label).
		Disabled(s.busy || !s.activeNodeOnline()).OnClick(func() {
		s.launchStarterPair(plan.opt, plan.model, plan.engine, true)
	})
}

func renderCatalogSteps(c *ui.Context, plan catalogLaunch) {
	t := tokens(c)
	hCenter(c, t.Density.Tight, func() {
		step := func(text string, done, active bool) {
			color := pick(active, stateScale(c, stateInfo).Fg, t.Color.FgSecondary)
			if done {
				components.Icon(c, remixicon.Check).Size(13, 13).TextColor(t.Color.Success.Solid)
			}
			ui.Text(c, text).FontSize(t.Type.Caption).FontWeight(pick(active, 600, 400)).TextColor(color).SingleLine().Shrink(0)
		}
		arrow := func() { components.Icon(c, remixicon.ChevronRight).Size(13, 13).TextColor(t.Color.FgTertiary) }
		step(tr(c, "models.catalog.spot.download"), plan.installed, !plan.installed)
		if !plan.ready {
			arrow()
			step(trf(c, "models.card.install_engine", "engine", starterEngineLabel(plan.opt.Engine)), false, plan.installed)
		}
		arrow()
		step(tr(c, "models.catalog.spot.confirm"), false, plan.installed && plan.ready)
	}).Shrink(0).MaxWidthPercent(100)
}
