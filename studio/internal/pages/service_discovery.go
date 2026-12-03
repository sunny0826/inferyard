package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
)

func (s *viewState) refreshDiscovery() {
	if s.simulate(previewRefreshDiscovery) {
		return
	}
	if s.discovering {
		return
	}
	s.engineState = s.service.Engine()
	s.discovering = true
	cliKey := s.discoveryCLI
	go func() {
		result, e := s.service.Discover(s.ctx)
		if s.ctx.Err() != nil {
			return
		}
		s.win.Update(func() {
			if cliKey != s.discoveryCLI {
				s.discovering = false
				s.refreshDiscovery()
				return
			}
			s.discovery, s.discoveryError = result, e
			s.discovering, s.discoveryLoaded = false, true
		})
	}()
}

func (s *viewState) managedServiceActive() bool {
	return len(s.activeManagedServices()) > 0
}

func (s *viewState) managedEndpoint(service inferyard.DiscoveredService, endpoint inferyard.DiscoveredEndpoint) bool {
	if endpoint.AmbiguousListener {
		return false
	}
	for _, st := range s.activeManagedServices() {
		if st.Pid <= 0 || service.PID != st.Pid {
			continue
		}
		if st.Endpoint != "" && endpoint.URL == st.Endpoint {
			return true
		}
		if localURL, ok := serviceLocalURL(st); ok && endpoint.URL == localURL {
			return true
		}
	}
	return false
}

func (s *viewState) managedServiceView(c *ui.Context) {
	state := s.engineState
	switch {
	case s.managedServiceActive():
		heading(c, tr(c, "engine.service.managed_heading"), 3)
		ui.Text(c, trf(c, "engine.service.state_line", "state", stateLabel(state.State)))
	case state.State == "orphaned":
		heading(c, tr(c, "engine.service.orphan_heading"), 3)
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateWarning,
			Size:    bannerCompact,
			Message: tr(c, "engine.service.orphan_notice"),
		})
	default:
		ui.Text(c, tr(c, "engine.service.none_managed")).TextColor(tokens(c).Color.FgSecondary)
		return
	}
	keyValueRow(c, tr(c, "engine.origin.label"), engineOriginLabel(state.Origin), false)
	if state.Origin == core.EngineOriginStandalone {
		if state.Model != "" {
			keyValueRow(c, tr(c, "engine.info.model"), displayName(state.Model), false)
		}
		if ctxStr := formatContextTokens(state.ContextSize); ctxStr != "" {
			keyValueRow(c, tr(c, "engine.info.context"), ctxStr, true)
		}
	} else if state.Candidate != "" {
		keyValueRow(c, tr(c, "engine.service.candidate_label"), displayName(state.Candidate), false)
	}
	if state.Pid > 0 {
		keyValueRow(c, "PID", fmt.Sprintf("%d", state.Pid), true)
	}
	if state.Endpoint != "" {
		keyValueRow(c, tr(c, "engine.service.endpoint_label"), loopbackEndpoint(state.Endpoint), false)
	}
	if s.managedServiceActive() {
		studioTooltipGroup(c, ui.Row(c).Wrap().AlignItems(ui.Center).Gap(tokens(c).Density.Row), func() {
			if _, ok := validLoopbackURL(state.Endpoint); ok {
				outlineIconButton(c, remixicon.Copy, tr(c, "engine.action.copy_endpoint")).OnClick(func() {
					s.copyEngineEndpoint(c, state.Endpoint)
				})
			}
			if _, canOpen, _ := engineWebUIInfo(state); canOpen {
				outlineIconButton(c, remixicon.ExternalLink, tr(c, "engine.action.open_webui")).OnClick(func() {
					s.openEngineWebUI(c, state.Endpoint)
				})
			}
			if state.LogPath != "" {
				outlineIconButton(c, remixicon.FileText, tr(c, "engine.action.open_log")).OnClick(func() {
					s.openEngineCardLog(state.LogPath)
				})
			}
			runActive := s.roundWorkActive()
			dangerIconButton(c, remixicon.Square, tr(c, "models.serve.action.stop")).Disabled(state.State == "stopping" || runActive || s.busy).OnClick(s.stopStandaloneService)
		})
	}
}

func (s *viewState) discoveryView(c *ui.Context, bindable bool) {
	if bindable {
		heading(c, tr(c, "engine.discovery.heading"), 3)
	}
	s.discoveryBody(c, bindable)
}

func (s *viewState) discoveryBody(c *ui.Context, bindable bool) {
	s.managedServiceView(c)
	t := tokens(c)
	refreshBtn := func() {
		refreshIconButton(c, tr(c, "engine.discovery.refresh"), s.discovering).Disabled(s.discovering || s.busy).OnClick(s.refreshDiscovery)
	}
	errorView(c, s.discoveryError)
	compatible := 0
	for _, service := range s.discovery.Services {
		for _, endpoint := range service.Endpoints {
			if endpoint.Models != nil && !s.managedEndpoint(service, endpoint) {
				compatible++
			}
		}
	}
	if compatible > 0 {
		studioTooltipGroup(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			ui.Box(c).Grow(1)
			refreshBtn()
		})
		componentFold(c, tr(c, "engine.discovery.compatible_fold"), func() {
			for _, service := range s.discovery.Services {
				for _, endpoint := range service.Endpoints {
					if endpoint.Models != nil && !s.managedEndpoint(service, endpoint) {
						s.compatibleEndpointView(c, service, endpoint, bindable)
					}
				}
			}
		})
	} else {
		studioTooltipGroup(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			slot := ui.Box(c).Grow(1).MinWidth(0).MinHeight(captionLineHeight(c))
			if s.discoveryError == nil {
				message := tr(c, "engine.discovery.not_loaded")
				if s.discoveryLoaded {
					message = tr(c, "engine.discovery.none_found")
					if s.managedServiceActive() {
						message = tr(c, "engine.discovery.none_other_found")
					}
				}
				slot.Children(func() {
					if !s.discovering {
						ui.Text(c, message).TextColor(t.Color.FgSecondary)
					}
				})
			}
			refreshBtn()
		})
	}
}

func (s *viewState) compatibleEndpointView(c *ui.Context, service inferyard.DiscoveredService, endpoint inferyard.DiscoveredEndpoint, bindable bool) {
	ui.Column(c.Key(fmt.Sprintf("service-%d-%s", service.PID, endpoint.URL))).Gap(tokens(c).Density.Row).Children(func() {
		heading(c, displayName(service.ProcessName), 3)
		ui.Text(c, fmt.Sprintf("PID %d · %s", service.PID, endpoint.URL)).FontFeatures("tnum")
		if endpoint.Health == nil {
			ui.Text(c, tr(c, "engine.discovery.health_missing"))
		} else {
			ui.Text(c, trf(c, "engine.discovery.health_value", "status", *endpoint.Health))
		}
		if endpoint.AmbiguousListener {
			warningBanner(c, tr(c, "engine.discovery.ambiguous_listener"))
		}
		if endpoint.Reason != nil {
			ui.Text(c, human(*endpoint.Reason))
		}
		componentFold(c, trf(c, "engine.discovery.model_catalog_count", "count", fmt.Sprintf("%d", len(endpoint.Models))), func() {
			for _, model := range endpoint.Models {
				ui.Text(c, displayName(model))
			}
		})
		if bindable {
			button(c, tr(c, "engine.discovery.bind")).Disabled(s.busy || s.discovering || !s.bindingPhase()).OnClick(func() {
				s.bindDiscovered(service.PID, endpoint.URL)
			})
		}
	})
}

func (s *viewState) discoveredServicesSection(c *ui.Context) {
	t := tokens(c)
	collapseReveal(c, "discovered-svc-err", s.discoveryError != nil, t.Density.Tight, func() {
		errorView(c, s.discoveryError)
	})
	type discoveredEntry struct {
		service  inferyard.DiscoveredService
		endpoint inferyard.DiscoveredEndpoint
	}
	var entries []discoveredEntry
	for _, service := range s.discovery.Services {
		for _, endpoint := range service.Endpoints {
			if endpoint.Models != nil && !s.managedEndpoint(service, endpoint) {
				entries = append(entries, discoveredEntry{service: service, endpoint: endpoint})
			}
		}
	}
	collapseReveal(c, "discovered-svc-list", len(entries) > 0, t.Density.CardGap, func() {
		list := ui.Column(c.Key("discovered-svc-items")).FillWidth().Gap(t.Density.CardGap)
		items := beginStaggerList(c, list, t.Density.CardGap)
		list.Children(func() {
			for _, entry := range entries {
				entry := entry
				items.item(fmt.Sprintf("disc-item-%d-%s", entry.service.PID, entry.endpoint.URL), func() {
					s.renderDiscoveredServiceCard(c, entry.service, entry.endpoint)
				})
			}
		})
		items.end()
	})
	collapseReveal(c, "discovered-svc-empty", len(entries) == 0 && s.discoveryError == nil, t.Density.Tight, func() {
		ui.Box(c).FillWidth().MinHeight(captionLineHeight(c)).Children(func() {
			if !s.discovering {
				message := tr(c, "engine.discovery.not_loaded")
				if s.discoveryLoaded {
					message = tr(c, "engine.discovery.none_found")
					if s.managedServiceActive() {
						message = tr(c, "engine.discovery.none_other_found")
					}
				}
				ui.Text(c, message).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			}
		})
	})
}

func (s *viewState) renderDiscoveredServiceCard(c *ui.Context, service inferyard.DiscoveredService, endpoint inferyard.DiscoveredEndpoint) {
	t := tokens(c)
	name := displayName(service.ProcessName)
	validURL, hasValidURL := validLoopbackURL(endpoint.URL)
	cardEl, innerR := compactCard(c, ui.Column(c.Key(fmt.Sprintf("disc-svc-%d-%s", service.PID, endpoint.URL))).FillWidth().Gap(t.Density.Row), t.Density.Stack)
	if s.serviceUsage.open && hasValidURL && normalizeOpenAIBaseURL(validURL) == s.serviceUsage.baseURL {
		applyAccentBorderOverlay(cardEl, t.Color.Accent, t.Radius.LG)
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
					if outlineIconButton(c, remixicon.Copy, tr(c, "services.discovered.copy_url")).Clicked() {
						s.copyEngineEndpoint(c, validURL)
					}
					if outlineIconButton(c, remixicon.Code, tr(c, "services.discovered.usage")).Clicked() {
						targetModel := name
						if len(endpoint.Models) > 0 && strings.TrimSpace(endpoint.Models[0]) != "" {
							targetModel = endpoint.Models[0]
						}
						s.openServiceUsageDrawer(validURL, targetModel, name)
					}
				}
				if outlineIconButton(c, remixicon.Gauge, tr(c, "services.discovered.benchmark")).Disabled(s.probingReuse || s.busy).Clicked() {
					s.startBenchmarkForDiscoveredService(service, endpoint)
				}
			})
		})
		collapseReveal(c, fmt.Sprintf("disc-ambig-%d-%s", service.PID, endpoint.URL), endpoint.AmbiguousListener, t.Density.Tight, func() {
			warningBanner(c, tr(c, "engine.discovery.ambiguous_listener"))
		})
		if len(endpoint.Models) > 0 {
			componentFold(c, trf(c, "engine.discovery.model_catalog_count", "count", fmt.Sprintf("%d", len(endpoint.Models))), func() {
				for _, model := range endpoint.Models {
					ui.Text(c, displayName(model)).FontSize(t.Type.Caption)
				}
			})
		}
	})
}
