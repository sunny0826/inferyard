package pages

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

type extConnCheckDialogState struct {
	open         bool
	autoStart    bool
	serviceID    string
	modelName    string
	engineName   string
	endpoint     string
	contextSize  int64
	gpuLayers    *int
	probe        core.ExternalConnProbe
	memoryBudget core.ServiceMemoryBudget
	hasBudget    bool
}

func (s *viewState) runExtConnProbe(
	override func() core.ExternalConnProbe,
	previewFn func(previewExclusivityMode) core.ExternalConnProbe,
	liveFn func() core.ExternalConnProbe,
	fallback core.ExternalConnProbe,
	finish func(core.ExternalConnProbe),
) {
	if override != nil {
		finish(override())
		return
	}
	if s.preview != nil {
		if pm, ok := s.preview.(previewExclusivityMode); ok {
			finish(previewFn(pm))
		} else {
			finish(fallback)
		}
		return
	}
	if s.service == nil {
		finish(fallback)
		return
	}
	if s.win == nil {
		finish(liveFn())
		return
	}
	s.probingReuse = true
	s.probeReuseSeq++
	seq, originNode := s.probeReuseSeq, s.activeNodeID()
	go func() {
		probe := liveFn()
		s.runOnUI(func() {
			if seq != s.probeReuseSeq || s.activeNodeID() != originNode {
				return
			}
			s.probingReuse = false
			finish(probe)
		})
	}()
}

func (s *viewState) startBenchmarkForManagedService(svc core.EngineState) {
	if s.probingReuse || s.busy {
		return
	}
	modelName := strings.TrimSpace(svc.ModelName)
	if modelName == "" {
		modelName = displayName(svc.Model)
	}
	engineName := strings.TrimSpace(svc.EngineName)
	if engineName == "" && svc.Family != "" {
		match, count := "", 0
		for _, eng := range s.activeRegistry().Engines {
			if eng.Family == svc.Family {
				match = eng.Name
				count++
			}
		}
		if count == 1 {
			engineName = match
		}
	}
	serviceID := strings.TrimSpace(svc.ServiceID)
	finish := func(probe core.ExternalConnProbe) {
		s.handleExtConnProbeResult(serviceID, modelName, engineName, strings.TrimSpace(svc.Endpoint), svc.ContextSize, svc.GPULayers, probe)
	}
	fallback := core.ExternalConnProbe{Status: core.ExclusivityUnknown, Port: svc.Port}
	if s.remoteView() {
		finish(fallback)
		return
	}
	var override func() core.ExternalConnProbe
	if s.probeServiceConnFunc != nil {
		override = func() core.ExternalConnProbe { return s.probeServiceConnFunc(s.ctx, serviceID) }
	}
	s.runExtConnProbe(
		override,
		func(pm previewExclusivityMode) core.ExternalConnProbe { return pm.probeServiceConnections(svc) },
		func() core.ExternalConnProbe { return s.service.ProbeServiceConnections(s.ctx, serviceID) },
		fallback,
		finish,
	)
}

func (s *viewState) startBenchmarkForDiscoveredService(service inferyard.DiscoveredService, endpoint inferyard.DiscoveredEndpoint) {
	if s.probingReuse || s.busy {
		return
	}
	modelName := ""
	if len(endpoint.Models) > 0 {
		modelName = strings.TrimSpace(endpoint.Models[0])
	}
	if modelName == "" {
		modelName = s.model
	}
	epURL := strings.TrimSpace(endpoint.URL)
	finish := func(probe core.ExternalConnProbe) {
		s.handleExtConnProbeResult("", modelName, "", epURL, 0, nil, probe)
	}
	var override func() core.ExternalConnProbe
	if s.probeEndpointConnFunc != nil {
		override = func() core.ExternalConnProbe { return s.probeEndpointConnFunc(s.ctx, epURL) }
	}
	serverPID := int(service.PID)
	s.runExtConnProbe(
		override,
		func(pm previewExclusivityMode) core.ExternalConnProbe { return pm.probeEndpointConnections(epURL) },
		func() core.ExternalConnProbe {
			if serverPID > 0 {
				return s.service.ProbeEndpointConnections(s.ctx, epURL, serverPID)
			}
			return s.service.ProbeEndpointConnections(s.ctx, epURL)
		},
		core.ExternalConnProbe{Status: core.ExclusivityUnknown},
		finish,
	)
}

func (s *viewState) clearPendingExclusivity() {
	s.pendingExclusivity = ""
	s.pendingExclusivityModel = ""
	s.pendingExclusivityEngine = ""
	s.pendingExclusivityMode = ""
}

func (s *viewState) pendingExclusivityMatchesTarget() bool {
	if s.pendingExclusivityMode == "" {
		return false
	}
	if s.pendingExclusivityModel != "" && strings.TrimSpace(s.model) != strings.TrimSpace(s.pendingExclusivityModel) {
		return false
	}
	if s.pendingExclusivityEngine != "" && strings.TrimSpace(s.engine) != strings.TrimSpace(s.pendingExclusivityEngine) {
		return false
	}
	return true
}

func (s *viewState) applyServiceBenchmarkTarget(modelName, engineName string) {
	unmatchedModel := false
	resolvedModel := ""
	if modelName != "" {
		if m, ok := s.findModelAsset(modelName); ok && m.Available {
			resolvedModel = m.Name
		} else {
			unmatchedModel = true
		}
	}
	resolvedEngine := ""
	if engineName != "" {
		for _, eng := range s.activeRegistry().Engines {
			if eng.Name == engineName && s.isBenchmarkEngineUsable(eng.Name) {
				resolvedEngine = eng.Name
				break
			}
		}
	} else if !unmatchedModel && resolvedModel != "" {
		resolvedEngine = s.resolveCompatibleEngineForModel(resolvedModel)
	}
	if s.speed != nil {
		s.speed.selected, s.speed.sweep = false, false
	}
	if !s.roundWorkActive() && s.running() == nil {
		s.clearBenchmark()
		if s.speed != nil {
			s.speed.current, s.speed.opened = nil, nil
		}
		s.task.stage = "prepare_candidate"
		s.resumeSource = nil
		s.detailMu.Lock()
		s.requestedDetail = ""
		s.detailMu.Unlock()
		s.failure = nil
	}
	s.engine = resolvedEngine
	if resolvedEngine == "" {
		s.model = ""
	} else if resolvedModel != "" {
		if m, ok := s.findModelAsset(resolvedModel); ok && m.Available && s.compatibleModel(m) {
			s.model = resolvedModel
		} else {
			s.model = ""
		}
	} else if modelName != "" {
		s.model = ""
	} else if s.model != "" {
		if m, ok := s.findModelAsset(s.model); !ok || !m.Available || !s.compatibleModel(m) {
			s.model = ""
		}
	}
	s.skipAutoModelAdopt = unmatchedModel
}

func (s *viewState) handleExtConnProbeResult(serviceID, modelName, engineName, endpoint string, ctxSize int64, gpuLayers *int, probe core.ExternalConnProbe) {
	if probe.Status != core.ExclusivityExternal {
		s.clearPendingExclusivity()
		s.applyServiceBenchmarkTarget(modelName, engineName)
		if serviceID != "" {
			s.pendingExclusivityMode = "reuse"
			s.pendingExclusivityModel = strings.TrimSpace(modelName)
			s.pendingExclusivityEngine = strings.TrimSpace(engineName)
		}
		s.openBenchmarksFlow()
		return
	}
	budget := s.checkMemoryBudget(modelName, "", ctxSize, gpuLayers)
	s.extCheckDialog = extConnCheckDialogState{
		open:         true,
		serviceID:    serviceID,
		modelName:    modelName,
		engineName:   engineName,
		endpoint:     endpoint,
		contextSize:  ctxSize,
		gpuLayers:    gpuLayers,
		probe:        probe,
		memoryBudget: budget,
		hasBudget:    budget.Known,
	}
}

func (s *viewState) extConnCheckDialog(c *ui.Context) {
	if !s.extCheckDialog.open {
		studioDialog(c, &s.extCheckDialog.open, components.DialogOptions{Label: tr(c, "services.ext_check.title")}, nil)
		return
	}
	t := tokens(c)
	d := s.extCheckDialog
	title := tr(c, "services.ext_check.title")
	canDedicated := !d.hasBudget || d.memoryBudget.Enough

	studioDialog(c.Key("ext-conn-check-dialog"), &s.extCheckDialog.open, components.DialogOptions{Label: title}, func(panel ui.Element) {
		panel.Role(ui.RoleAlertDialog).Width(c.Theme().Space(135)).MaxWidthPercent(92).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				heading(c, title, 2)
				prettyText(c, trf(c, "services.ext_check.desc", "port", strconv.Itoa(d.probe.Port))).TextColor(t.Color.FgSecondary)

				if len(d.probe.Clients) > 0 {
					applyMaterial(c, ui.Scroll(c).FillWidth().MaxHeight(160), materialSunken).Children(func() {
						ui.Column(c).FillWidth().Padding(t.Density.Row, t.Density.Stack).Gap(t.Density.Hairline).Children(func() {
							balancedText(c, tr(c, "services.ext_check.clients_label")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary)
							for _, client := range d.probe.Clients {
								ui.Text(c, client).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
							}
						})
					})
				}

				if d.hasBudget {
					if canDedicated {
						prettyText(c, trf(c, "services.ext_check.memory_enough",
							"remaining", fmt.Sprintf("%.1f", d.memoryBudget.RemainingGB),
							"est", fmt.Sprintf("%.1f", d.memoryBudget.EstimatedGB),
						)).TextColor(t.Color.FgSecondary)
					} else {
						compactNotice(c, stateWarning, trf(c, "services.ext_check.memory_insufficient",
							"remaining", fmt.Sprintf("%.1f", d.memoryBudget.RemainingGB),
							"est", fmt.Sprintf("%.1f", d.memoryBudget.EstimatedGB),
						))
					}
				}

				applyBenchmarkTarget := func(mode, exclusivity string) {
					if !d.autoStart {
						s.applyServiceBenchmarkTarget(d.modelName, d.engineName)
					}
					s.pendingExclusivityMode = mode
					s.pendingExclusivity = exclusivity
					s.pendingExclusivityModel = strings.TrimSpace(d.modelName)
					s.pendingExclusivityEngine = strings.TrimSpace(d.engineName)
					if d.autoStart {
						s.startBenchmark()
						return
					}
					s.openBenchmarksFlow()
				}

				cardDivider(c)
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					if button(c, tr(c, "common.cancel")).Clicked() {
						s.extCheckDialog.open = false
					}
					if outlineButton(c, tr(c, "services.ext_check.action.benchmark_anyway")).Clicked() {
						s.extCheckDialog.open = false
						applyBenchmarkTarget("reuse", core.ExclusivityExternal)
					}
					if canDedicated {
						if primaryButton(c, tr(c, "services.ext_check.action.dedicated_instance")).Clicked() {
							s.extCheckDialog.open = false
							applyBenchmarkTarget("isolated", "")
						}
					}
				})
			})
		})
	})
}
