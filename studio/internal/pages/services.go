package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) servicesView(c *ui.Context) {
	t := tokens(c)
	isRemote := s.remoteView()
	node := s.activeNode()
	needsSetup := !isRemote && s.environmentMissing()

	collapseReveal(c, "services-remote-offline-"+node.Record.NodeID, isRemote && !node.Online, 0, func() {
		s.libraryRemoteOfflineStrip(c, node)
	})

	if needsSetup {
		ui.Text(c, s.servicesSummaryLine(c)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		s.setupGuide(c)
		return
	}

	s.renderServicesKPIStrip(c)
	s.renderExitedServiceCard(c)

	section(c, tr(c, "services.section.managed"), func() {
		s.managedServiceSection(c)
	})

	collapseReveal(c, "services-recent-section", s.hasVisibleRecentServices(), t.Density.CardGap, func() {
		s.renderRecentServicesBlock(c)
	})

	if !isRemote {
		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(0, 2).Children(func() {
				heading(c, tr(c, "services.section.discovered"), 3).Grow(1).MinWidth(0)
				refreshIconButton(c, tr(c, "engine.discovery.refresh"), s.discovering).Disabled(s.discovering || s.busy).OnClick(s.refreshDiscovery)
			})
			s.discoveredServicesSection(c)
		})
	}
}

func (s *viewState) managedServiceSection(c *ui.Context) {
	services := s.effectiveManagedServices()
	preparing := s.pendingStandalonePreparations()
	gap := tokens(c).Density.CardGap
	ui.Column(c.Key("managed-service-section-body")).FillWidth().Gap(gap).
		Transition(sizeHeightTransition(c)).Children(func() {
		if len(services) > 0 || len(preparing) > 0 {
			multi := len(services)+len(preparing) > 1
			list := ui.Column(c.Key("managed-service-list")).FillWidth().Gap(gap)
			items := beginStaggerList(c, list, gap)
			list.Children(func() {
				for idx, svc := range services {
					key := "svc-" + svc.ServiceID
					if svc.ServiceID == "" {
						key = fmt.Sprintf("svc-at-%d", idx)
					}
					items.item(key, func() {
						if svc.State == "orphaned" {
							s.renderOrphanedServiceCard(c, svc)
						} else {
							s.renderRunningServiceCard(c, svc, idx, multi)
						}
					})
				}
				for _, prep := range preparing {
					items.item("prep-"+prep.engine+"|"+prep.model, func() {
						s.renderPreparingServiceCard(c, prep)
					})
				}
			})
			items.end()
			return
		}
		if !s.remoteView() && s.engineState.State == "failed" {
			s.renderFailedManagedCard(c)
			return
		}
		s.renderIdleManagedCard(c)
	})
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

	cardBox := applyMaterial(c, ui.Column(c.Key("managed-service-card-"+svcKey)).FillWidth().Padding(14, t.Card.PaddingX).Gap(t.Density.Stack), materialCard).Radius(outerR)
	if drawerActive {
		applyAccentBorderOverlay(cardBox, t.Color.Accent, outerR)
	}
	cardBox.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			toggleRow := ui.Row(c.Key("toggle-"+svcKey)).Grow(1).MinWidth(200).AlignItems(ui.Center).Gap(t.Density.Stack).
				Padding(2, 4).Radius(t.Radius.XS).
				Role(ui.RoleButton).Focusable().Expanded(expanded).Label(modelName)
			if toggleRow.Pressed() {
				toggleRow.Background(t.Color.SurfacePressed)
			} else if toggleRow.Hovered() {
				toggleRow.Background(t.Color.SurfaceHover)
			}
			if toggleRow.Clicked() {
				s.toggleServiceExpanded(svcKey, idx)
			}
			var nameEl, engEl, metaEl ui.Element
			var metaLine string
			toggleRow.Children(func() {
				chevronBox(c, expanded)
				modelIconBox(c, s.modelIconHint(modelName)+" "+state.Model, 32, innerR)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						nameEl = ui.Text(c, modelName).Bold().FontSize(t.Type.CardTitle).MinWidth(0).SingleLine()
						transitioning := state.State == "starting" || state.State == "stopping"
						inlineBadge(c, stateLabelFor(contextLocale(c), state.State), engineStateKind(state.State), badgeOptions{Size: sizeSM, Style: badgeDot, Live: transitioning}).
							MinWidth(serviceStateBadgeMinWidth(c))
						if state.LANAccess {
							inlineBadge(c, tr(c, "services.card.badge.lan"), stateWarning, badgeOptions{Size: sizeSM})
						}
					})
					var metaParts []string
					if backend := strings.TrimSpace(core.ComputeBackendLabel(s.serviceComputeBackend(state))); backend != "" {
						metaParts = append(metaParts, backend)
					}
					if ctxStr != "" {
						metaParts = append(metaParts, ctxStr)
					}
					if state.Pid > 0 {
						metaParts = append(metaParts, fmt.Sprintf("PID %d", state.Pid))
					}
					if state.Adopted {
						metaParts = append(metaParts, tr(c, "services.card.badge.adopted"))
					}
					ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(6).Children(func() {
						if engineTitle != "" {
							renderBrandEngineIcon(c, state.Family+" "+state.Adapter+" "+s.engineIconHint(engineTitle)+" "+state.Executable, 12, t.Color.FgSecondary)
							engEl = ui.Text(c, engineTitle).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
						}
						if len(metaParts) > 0 {
							prefix := ""
							if engineTitle != "" {
								prefix = "· "
							}
							metaLine = prefix + strings.Join(metaParts, " · ")
							metaEl = ui.Text(c, metaLine).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
						}
					})
				})
			})
			var tips []string
			if isElementTextTruncated(c, nameEl, modelName, modelName, t.Type.CardTitle, 700) {
				tips = append(tips, modelName)
			}
			if engineTitle != "" && isElementTextTruncated(c, engEl, engineTitle, engineTitle, t.Type.Caption, 400) {
				tips = append(tips, engineTitle)
			}
			if metaLine != "" && isElementTextTruncated(c, metaEl, metaLine, metaLine, t.Type.Caption, 400) {
				tips = append(tips, strings.TrimPrefix(metaLine, "· "))
			}
			if len(tips) > 0 {
				studioTooltip(c, toggleRow, strings.Join(tips, "\n"))
			}
			if hasEndpoint {
				shortAddr := strings.TrimPrefix(strings.TrimPrefix(displayURL, "http://"), "https://")
				pillLabel := shortAddr
				if state.LANAccess {
					pillLabel = trf(c, "services.card.lan_listen", "addr", shortAddr)
				}
				copyPill := ui.Row(c).AlignSelf(ui.Center).AlignItems(ui.Center).MinHeight(26).Gap(6).
					Padding(4, 10).Radius(innerR).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
					Role(ui.RoleButton).Focusable().Label(tr(c, "services.card.copy_endpoint") + " · " + pillLabel)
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
					components.Icon(c, remixicon.Copy).Size(12, 12).Shrink(0).TextColor(t.Color.FgTertiary)
				})
			}
		})

		collapseReveal(c, "svc-body-"+svcKey, expanded, t.Density.Stack, func() {
			memVal := serviceMemoryDisplay(c, state)
			memGB, _, memKnown := core.ServiceMemoryUsage(state)
			memSummary := s.currentMemorySummary()
			bestSpeed, _ := s.bestSpeedForService(state)
			var portCtxParts []string
			if state.Port > 0 {
				portCtxParts = append(portCtxParts, trf(c, "services.recent.port_fixed", "port", fmt.Sprintf("%d", state.Port)))
			}
			if ctxStr != "" {
				portCtxParts = append(portCtxParts, ctxStr)
			}
			portCtxVal := nonEmptyOrMissing(c, joinParts(portCtxParts))
			sourceSub := tr(c, "services.card.source.managed")
			if s.remoteView() {
				sourceSub = s.nodeName(c, s.activeNode())
			} else if state.Adopted {
				sourceSub = tr(c, "services.card.source.adopted")
			}
			if state.Pid > 0 {
				sourceSub = fmt.Sprintf("PID %d · %s", state.Pid, sourceSub)
			}

			cardInsetWell(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Stretch).Padding(11, 16).Gap(t.Density.Section)).Radius(innerR).Children(func() {
				ui.Column(c).Grow(1).MinWidth(160).Gap(4).Children(func() {
					ui.Text(c, tr(c, "services.card.metric.speed")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
					ui.Row(c).FillWidth().MinHeight(t.Control.SM).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						if bestSpeed != nil {
							speedText := trf(c, "services.card.metric.speed_value", "tps", fmt.Sprintf("%.1f", bestSpeed.TokensPerSecond))
							speedEl := ui.Text(c, speedText).FontWeight(600).FontSize(t.Type.Section).FontFeatures("tnum").
								TextColor(stateColor(c, stateSuccess)).MinWidth(0).SingleLine()
							studioTooltipIfTruncated(c, speedEl, speedText, speedText, t.Type.Section, true)
							if bestSpeed.ReportRef != "" {
								ref := bestSpeed.ReportRef
								link := inlineButton(c, components.ButtonGhost, tr(c, "services.card.metric.view_report")).
									Label(trf(c, "services.card.metric.view_report_label", "model", modelName)).Shrink(0)
								if link.Clicked() {
									s.openReport(ref)
								}
							}
						} else {
							unm := tr(c, "services.card.metric.speed_unmeasured")
							unmEl := ui.Text(c, unm).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).MinWidth(0).SingleLine()
							studioTooltipIfTruncated(c, unmEl, unm, unm, t.Type.Caption, false)
						}
					})
				})
				if !compactLayout(c) {
					cardVerticalDivider(c)
				}
				ui.Column(c).Grow(1).MinWidth(160).Gap(4).Children(func() {
					ui.Text(c, tr(c, "services.card.metric.memory")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
					memEl := ui.Text(c, memVal).FontWeight(600).FontSize(t.Type.Section).FontFeatures("tnum").TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, memEl, memVal, memVal, t.Type.Section, true)
					showBar := memKnown && memSummary.Known && memSummary.AvailableGB > 0
					var ratio float64
					barColor := t.Color.Accent
					if showBar {
						ratio = max(0, min(1, memGB/memSummary.AvailableGB))
						if ratio >= 0.85 {
							barColor = t.Color.Warning.Solid
						}
					}
					ui.Box(c).FillWidth().MaxWidth(180).Height(4).Draw(func(p *ui.Painter, r ui.Rect) {
						if !showBar || r.W <= 0 || r.H <= 0 {
							return
						}
						rad := r.H / 2
						p.Fill(r, t.Color.BorderSubtle, rad)
						fillW := min(r.W, max(r.H, r.W*float32(ratio)))
						p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, barColor, rad)
					})
				})
				if !compactLayout(c) {
					cardVerticalDivider(c)
				}
				ui.Column(c).Grow(1).MinWidth(160).Gap(4).Children(func() {
					ui.Text(c, tr(c, "services.card.metric.runtime")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
					portEl := ui.Text(c, portCtxVal).FontWeight(600).FontSize(t.Type.Section).FontFeatures("tnum").TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, portEl, portCtxVal, portCtxVal, t.Type.Section, true)
					srcEl := ui.Text(c, sourceSub).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
					studioTooltipIfTruncated(c, srcEl, sourceSub, sourceSub, t.Type.Caption, false)
				})
			})

			collapseReveal(c, "svc-progress-"+svcKey, state.State == "starting" || state.State == "stopping", t.Density.Tight, func() {
				progressBar(c, -1, tr(c, "engine.status.transitioning"))
			})

			cardDivider(c)
			s.renderServiceCardActionsAndTunnel(c, state, modelName, engineTitle, multi)
		})
	})
}

func (s *viewState) renderOrphanedServiceCard(c *ui.Context, state core.EngineState) {
	t := tokens(c)
	svcKey := serviceKey(state)
	noticeBanner(c, noticeBannerOptions{
		Kind:    stateWarning,
		Icon:    remixicon.CircleAlert,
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
					keyValueRow(c, tr(c, "engine.service.endpoint_label"), ep, true)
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
	actions := func() {
		if s.canStartManagedEngine() {
			if primaryIconButton(c, remixicon.RotateCw, tr(c, "services.card.action.retry")).Clicked() {
				s.startManagedEngine()
			}
		}
		if state.LogPath != "" {
			if outlineIconButton(c, remixicon.FileText, tr(c, "services.card.action.log")).Clicked() {
				s.openEngineCardLog(state.LogPath)
			}
		}
	}
	if state.Error != nil {
		errorRecoveryBannerWithHeadline(c, tr(c, "services.failed.title"), "", state.Error, actions)
		return
	}
	noticeBanner(c, noticeBannerOptions{
		Kind:    stateDanger,
		Icon:    remixicon.CircleAlert,
		Title:   tr(c, "services.failed.title"),
		Actions: actions,
	})
}

func (s *viewState) renderIdleManagedCard(c *ui.Context) {
	t := tokens(c)
	emptyGuideCard(c, emptyGuideOptions{
		Icon:        remixicon.Server,
		Title:       tr(c, "services.empty.title"),
		Description: tr(c, "services.empty.desc"),
		Surface:     emptySunken,
		Action: func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if s.remoteView() {
					if leadingIconButton(c, components.ButtonPrimary, remixicon.Plus, tr(c, "services.page.action.start_model")).
						Disabled(!s.activeNodeOnline() || s.busy).Clicked() {
						s.openServiceParamsDrawerForNew()
					}
				} else if s.canStartManagedEngine() {
					if primaryActionButton(c, tr(c, "services.card.action.start"), s.actionBusy("start-engine")).Disabled(s.busy).Clicked() {
						s.startManagedEngine()
					}
				}
				if button(c, tr(c, "overview.action.view_recommendations")).Clicked() {
					s.navigateTo("overview", "")
				}
				if button(c, tr(c, "services.empty.go_models")).Clicked() {
					s.navigateTo("models", "")
				}
			})
		},
	})
}
