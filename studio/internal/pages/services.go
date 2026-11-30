package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/inferyard"
)

func (s *viewState) servicesView(c *ui.Context) {
	t := tokens(c)
	isRemote := s.remoteView()
	node := s.activeNode()
	needsSetup := !isRemote && s.environmentMissing()
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Hairline).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				s.header(c, tr(c, "services.page.title"))
				if isRemote {
					statusText, statusKind := s.nodeStatusBadge(c, node)
					inlineBadge(c, s.nodeName(c, node), stateNeutral, badgeOptions{Size: sizeSM})
					inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
				}
			})
			ui.Text(c, s.servicesSummaryLine(c)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		})
		if needsSetup {
			return
		}
		canOpenLauncher, blockedTipKey := s.activeLauncherStatus()
		blockedTip := ""
		if blockedTipKey != "" {
			blockedTip = tr(c, blockedTipKey)
		}
		startModelBtn := withDisabledTooltip(c, blockedTip, func() ui.Element {
			return primaryActionButton(c, tr(c, "services.page.action.start_model"), false).
				Disabled(!canOpenLauncher || (!isRemote && s.serveProbing) || s.busy)
		})
		if startModelBtn.Clicked() {
			s.openServiceParamsDrawerForNew()
		}
	})

	if isRemote && !node.Online {
		s.libraryRemoteOfflineStrip(c, node)
	}

	if needsSetup {
		s.setupGuide(c)
		return
	}

	s.renderExitedServiceCard(c)

	section(c, tr(c, "services.section.managed"), func() {
		s.managedServiceSection(c)
	})

	if s.hasVisibleRecentServices() {
		section(c, tr(c, "services.section.recent"), func() {
			s.recentServicesSection(c)
		})
	}

	if !isRemote {
		ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				heading(c, tr(c, "services.section.discovered"), 3).Grow(1).MinWidth(0)
				refreshIconButton(c, tr(c, "engine.discovery.refresh"), s.discovering).Disabled(s.discovering || s.busy).OnClick(s.refreshDiscovery)
			})
			s.discoveredServicesSection(c)
		})
	}
}

func (s *viewState) servicesSummaryLine(c *ui.Context) string {
	var parts []string
	isRemote := s.remoteView()
	active := s.activeManagedServices()
	preparing := s.pendingStandalonePreparations()
	switch {
	case len(active) > 1:
		parts = append(parts, trf(c, "services.page.summary_running_count", "count", len(active)))
	case len(active) == 1:
		parts = append(parts, tr(c, "services.page.summary_running"))
	case len(preparing) > 0:
		parts = append(parts, tr(c, "sidebar.status.service_starting"))
	case !isRemote && (s.hasOrphanService("") || s.engineState.State == "orphaned"):
		parts = append(parts, tr(c, "services.page.summary_orphaned"))
	case !isRemote && s.engineState.State == "failed":
		parts = append(parts, tr(c, "services.page.summary_failed"))
	default:
		parts = append(parts, tr(c, "services.page.summary_idle"))
	}
	if mem := s.currentMemorySummary(); mem.Known {
		parts = append(parts, trf(c, "services.page.summary_memory_budget",
			"used", fmt.Sprintf("%.1f", mem.UsedGB),
			"remaining", fmt.Sprintf("%.1f", mem.RemainingGB),
		))
	} else if snapshot, err := parseDeviceSnapshot(s.activeDevice().Snapshot); snapshot != nil && err == nil {
		hw := snapshot.object("hardware")
		total := deviceBytesFor(c, hw["memory_total_bytes"])
		avail := deviceBytesFor(c, hw["memory_available_bytes"])
		missing := tr(c, "device.missing")
		if total != missing && avail != missing {
			parts = append(parts, trf(c, "services.page.summary_memory", "available", avail, "total", total))
		}
	}
	return joinParts(parts)
}

func (s *viewState) managedServiceSection(c *ui.Context) {
	services := s.effectiveManagedServices()
	preparing := s.pendingStandalonePreparations()
	if len(services) > 0 || len(preparing) > 0 {
		multi := len(services)+len(preparing) > 1
		for idx, svc := range services {
			if svc.State == "orphaned" {
				s.renderOrphanedServiceCard(c, svc)
			} else {
				s.renderRunningServiceCard(c, svc, idx, multi)
			}
		}
		for _, prep := range preparing {
			s.renderPreparingServiceCard(c, prep)
		}
		return
	}
	if !s.remoteView() && s.engineState.State == "failed" {
		s.renderFailedManagedCard(c)
		return
	}
	s.renderIdleManagedCard(c)
}

func (s *viewState) renderRunningServiceCard(c *ui.Context, state core.EngineState, idx int, multi bool) {
	t := tokens(c)
	outerR := t.Radius.Surface
	pad := t.Card.Padding
	innerR := concentricRadius(outerR, pad)

	svcKey := serviceKey(state)
	expanded := s.isServiceExpanded(svcKey, idx)
	modelName := s.serviceModelTitle(c, state)
	engineTitle := serviceEngineTitle(state)
	ctxStr := formatContextTokens(state.ContextSize)
	if ctxStr == "" && !multi && !s.remoteView() && s.startup.ContextSize > 0 {
		ctxStr = formatContextTokens(s.startup.ContextSize)
	}

	displayURL, hasEndpoint := serviceEndpointDisplay(state)
	usageURL, hasUsageURL := serviceLocalURL(state)
	if s.remoteView() {
		if tunnel := s.tunnelForService(s.activeNodeID(), state.ServiceID); tunnel != nil {
			usageURL, hasUsageURL = tunnel.LocalURL, true
		} else {
			hasUsageURL = false
		}
	}
	drawerActive := (s.serviceParams.open && s.serviceParams.mode == serviceParamsModeRunning &&
		(s.serviceParams.serviceID == state.ServiceID || (state.ServiceID == "" && s.serviceParams.model == modelName))) ||
		(s.serviceUsage.open && hasUsageURL && normalizeOpenAIBaseURL(usageURL) == s.serviceUsage.baseURL)

	cardBox := applyMaterial(c, ui.Column(c.Key("managed-service-card-"+svcKey)).FillWidth().Padding(pad).Gap(t.Density.Row), materialCard).Radius(outerR)
	if drawerActive {
		cardBox.Border(1.5, t.Color.Accent)
	}
	cardBox.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			toggleRow := ui.Row(c.Key("toggle-"+svcKey)).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(2, 4).Radius(t.Radius.XS).
				Role(ui.RoleButton).Focusable().Label(modelName)
			if toggleRow.Pressed() {
				toggleRow.Background(t.Color.SurfacePressed)
			} else if toggleRow.Hovered() {
				toggleRow.Background(t.Color.SurfaceHover)
			}
			if toggleRow.Clicked() {
				s.toggleServiceExpanded(svcKey, idx)
			}
			toggleRow.Children(func() {
				chevronBox(c, expanded)
				modelIconBox(c, s.modelIconHint(modelName)+" "+state.Model, 28, innerR)
				ui.Text(c, modelName).Bold().FontSize(t.Type.CardTitle).MinWidth(0).SingleLine()
				if engineTitle != "" {
					enginePillWithHint(c, engineTitle, state.Family+" "+state.Adapter+" "+s.engineIconHint(engineTitle)+" "+state.Executable)
				}
				if ctxStr != "" {
					inlineBadge(c, ctxStr, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
				}
				inlineBadge(c, stateLabelFor(contextLocale(c), state.State), engineStateKind(state.State), badgeOptions{Size: sizeSM, Style: badgeDot})
				if state.Adopted {
					inlineBadge(c, tr(c, "services.card.badge.adopted"), stateInfo, badgeOptions{Size: sizeSM})
				}
				if state.LANAccess {
					inlineBadge(c, tr(c, "services.card.badge.lan"), stateWarning, badgeOptions{Size: sizeSM})
				}
			})
			if hasEndpoint {
				shortAddr := strings.TrimPrefix(strings.TrimPrefix(displayURL, "http://"), "https://")
				pillLabel := shortAddr
				if state.LANAccess {
					pillLabel = trf(c, "services.card.lan_listen", "addr", shortAddr)
				}
				copyPill := ui.Row(c).AlignSelf(ui.Center).AlignItems(ui.Center).MinHeight(24).Gap(5).
					Padding(4, 9).Radius(innerR).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
					Role(ui.RoleButton).Focusable().Label(tr(c, "services.card.copy_endpoint"))
				studioTooltip(c, copyPill, tr(c, "services.card.copy_endpoint"))
				if copyPill.Pressed() {
					copyPill.Background(t.Color.SurfacePressed).Border(1, t.Color.BorderStrong)
				} else if copyPill.Hovered() {
					copyPill.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderDefault)
				}
				if copyPill.Clicked() {
					s.copyServiceEndpoint(c, state)
				}
				copyPill.Children(func() {
					ui.Text(c, pillLabel).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
					components.Icon(c, reicon.Copy).Size(12, 12).TextColor(t.Color.FgTertiary)
				})
			}
		})

		if !expanded {
			return
		}

		cols := 4
		if compactLayout(c) {
			cols = 2
		}
		memVal := serviceMemoryDisplay(c, state)
		bestSpeed, _ := s.bestSpeedForService(state)
		execSub := displayName(state.Executable)
		if execSub == engineTitle {
			execSub = ""
		}
		var portCtxParts []string
		if state.Port > 0 {
			portCtxParts = append(portCtxParts, trf(c, "services.recent.port_fixed", "port", fmt.Sprintf("%d", state.Port)))
		}
		if ctxStr != "" {
			portCtxParts = append(portCtxParts, ctxStr)
		}
		portCtxVal := nonEmptyOrMissing(c, joinParts(portCtxParts))
		pidSub := ""
		if state.Pid > 0 {
			pidSub = fmt.Sprintf("PID %d", state.Pid)
		}
		sourceSub := tr(c, "services.card.source.managed")
		if s.remoteView() {
			sourceSub = s.nodeName(c, s.activeNode())
		} else if state.Adopted {
			sourceSub = tr(c, "services.card.source.adopted")
		}
		ui.Grid(c).Columns(cols).Gap(t.Density.Row).Children(func() {
			var openBest func()
			if bestSpeed != nil && bestSpeed.ReportRef != "" {
				ref := bestSpeed.ReportRef
				openBest = func() { s.openReport(ref) }
			}
			serviceModelSpeedTile(c, innerR, tr(c, "services.card.metric.model"), modelName, engineTitle, bestSpeed, openBest)
			serviceMetricTile(c, innerR, tr(c, "services.card.metric.memory"), memVal, execSub, true)
			serviceMetricTile(c, innerR, tr(c, "services.card.metric.port_context"), portCtxVal, pidSub, true)
			serviceMetricTile(c, innerR, tr(c, "services.card.metric.status"), stateLabelFor(contextLocale(c), state.State), sourceSub, false)
		})

		if state.State == "starting" || state.State == "stopping" {
			progressBar(c, -1, tr(c, "engine.status.transitioning"))
		}

		s.renderServiceCardActionsAndTunnel(c, state, modelName, engineTitle, multi)
	})
}

func (s *viewState) renderOrphanedServiceCard(c *ui.Context, state core.EngineState) {
	t := tokens(c)
	svcKey := serviceKey(state)
	noticeBanner(c, noticeBannerOptions{
		Kind:    stateWarning,
		Icon:    reicon.CircleAlert,
		Title:   tr(c, "services.orphan.title"),
		Message: tr(c, "engine.service.orphan_notice"),
		Details: func() {
			ui.Column(c.Key("orphan-details-" + svcKey)).FillWidth().Gap(t.Density.Tight).Children(func() {
				if state.ModelName != "" {
					keyValueRow(c, tr(c, "services.card.metric.model"), state.ModelName, false)
				} else if state.Candidate != "" {
					keyValueRow(c, tr(c, "engine.service.candidate_label"), displayName(state.Candidate), false)
				}
				if state.Pid > 0 {
					keyValueRow(c, "PID", fmt.Sprintf("%d", state.Pid), true)
				}
				if ep, ok := serviceEndpointDisplay(state); ok {
					keyValueRow(c, tr(c, "engine.service.endpoint_label"), ep, false)
				}
			})
		},
		Actions: func() {
			if state.ServiceID != "" {
				if s.destructiveDialog(c, destructiveOption{
					kind: destructiveStopOrphan, id: state.ServiceID,
					label: tr(c, "engine.orphan.stop"), confirmLabel: tr(c, "engine.orphan.stop_confirm"),
					prompt: tr(c, "engine.orphan.stop_prompt"), disabled: s.busy || s.running() != nil,
				}) {
					s.stopOrphanServiceByID(state.ServiceID)
				}
				if orphanRecordRecoverable(state) {
					if s.destructiveDialog(c, destructiveOption{
						kind: destructiveDiscardOrphan, id: state.ServiceID,
						label: tr(c, "engine.orphan.discard"), confirmLabel: tr(c, "engine.orphan.discard_confirm"),
						prompt: tr(c, "engine.orphan.discard_prompt"), disabled: s.busy || s.running() != nil,
					}) {
						s.discardOrphanServiceByID(state.ServiceID)
					}
				}
				return
			}
			s.stopOrphanButton(c)
		},
	})
}

func (s *viewState) renderFailedManagedCard(c *ui.Context) {
	state := s.engineState
	noticeBanner(c, noticeBannerOptions{
		Kind:  stateDanger,
		Icon:  reicon.CircleAlert,
		Title: tr(c, "services.failed.title"),
		Details: func() {
			errorView(c, state.Error)
		},
		Actions: func() {
			if s.canStartManagedEngine() {
				if primaryIconButton(c, reicon.RotateCw, tr(c, "services.card.action.retry")).Clicked() {
					s.startManagedEngine()
				}
			}
			if state.LogPath != "" {
				if outlineIconButton(c, reicon.FileText, tr(c, "services.card.action.log")).Clicked() {
					s.openEngineCardLog(state.LogPath)
				}
			}
		},
	})
}

func (s *viewState) renderIdleManagedCard(c *ui.Context) {
	t := tokens(c)
	emptyGuideCard(c, emptyGuideOptions{
		Icon:        reicon.Server,
		Title:       tr(c, "services.empty.title"),
		Description: tr(c, "services.empty.desc"),
		Surface:     emptySunken,
		Action: func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if s.remoteView() {
					if primaryActionButton(c, tr(c, "services.page.action.start_model"), false).
						Disabled(!s.activeNodeOnline() || s.busy).Clicked() {
						s.openServiceParamsDrawerForNew()
					}
				} else if s.canStartManagedEngine() {
					if primaryActionButton(c, tr(c, "services.card.action.start"), s.actionBusy("start-engine")).Disabled(s.busy).Clicked() {
						s.startManagedEngine()
					}
				}
				if button(c, tr(c, "services.empty.go_library")).Clicked() {
					s.navigateTo("library", "")
				}
				if button(c, tr(c, "services.empty.go_benchmarks")).Clicked() {
					s.navigateTo("benchmarks", "")
				}
			})
		},
	})
}

func (s *viewState) discoveredServicesSection(c *ui.Context) {
	t := tokens(c)
	errorView(c, s.discoveryError)
	compatible := 0
	for _, service := range s.discovery.Services {
		for _, endpoint := range service.Endpoints {
			if endpoint.Models != nil && !s.managedEndpoint(service, endpoint) {
				compatible++
				s.renderDiscoveredServiceCard(c, service, endpoint)
			}
		}
	}
	if compatible == 0 && s.discoveryError == nil && !s.discovering {
		message := tr(c, "engine.discovery.not_loaded")
		if s.discoveryLoaded {
			message = tr(c, "engine.discovery.none_found")
			if s.managedServiceActive() {
				message = tr(c, "engine.discovery.none_other_found")
			}
		}
		ui.Text(c, message).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
	}
}

func (s *viewState) renderDiscoveredServiceCard(c *ui.Context, service inferyard.DiscoveredService, endpoint inferyard.DiscoveredEndpoint) {
	t := tokens(c)
	name := displayName(service.ProcessName)
	validURL, hasValidURL := validLoopbackURL(endpoint.URL)
	cardEl, innerR := compactCard(c, ui.Column(c.Key(fmt.Sprintf("disc-svc-%d-%s", service.PID, endpoint.URL))).FillWidth().Gap(t.Density.Row), t.Density.Stack)
	if s.serviceUsage.open && hasValidURL && normalizeOpenAIBaseURL(validURL) == s.serviceUsage.baseURL {
		cardEl.Border(1.5, t.Color.Accent)
	}
	cardEl.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			engineIconBox(c, name, 30, innerR)
			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Hairline).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					ui.Text(c, name).Bold().FontSize(t.Type.Section).SingleLine()
					inlineBadge(c, tr(c, "services.discovered.external_badge"), stateNeutral, badgeOptions{Size: sizeSM})
					inlineBadge(c, trf(c, "services.discovered.models_count", "count", len(endpoint.Models)), stateInfo, badgeOptions{Size: sizeSM})
				})
				ui.Text(c, fmt.Sprintf("PID %d · %s", service.PID, endpoint.URL)).
					FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
			})
			studioTooltipGroup(c, ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row), func() {
				if hasValidURL {
					if outlineIconButton(c, reicon.Copy, tr(c, "services.discovered.copy_url")).Clicked() {
						s.copyEngineEndpoint(c, validURL)
					}
					if outlineIconButton(c, reicon.Code, tr(c, "services.discovered.usage")).Clicked() {
						targetModel := name
						if len(endpoint.Models) > 0 && strings.TrimSpace(endpoint.Models[0]) != "" {
							targetModel = endpoint.Models[0]
						}
						s.openServiceUsageDrawer(validURL, targetModel, name)
					}
				}
				if outlineIconButton(c, reicon.Gauge, tr(c, "services.discovered.benchmark")).Disabled(s.probingReuse || s.busy).Clicked() {
					s.startBenchmarkForDiscoveredService(service, endpoint)
				}
			})
		})
		if endpoint.AmbiguousListener {
			warningBanner(c, tr(c, "engine.discovery.ambiguous_listener"))
		}
		if len(endpoint.Models) > 0 {
			componentFold(c, trf(c, "engine.discovery.model_catalog_count", "count", fmt.Sprintf("%d", len(endpoint.Models))), func() {
				for _, model := range endpoint.Models {
					ui.Text(c, displayName(model)).FontSize(t.Type.Caption)
				}
			})
		}
	})
}
