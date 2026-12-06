package pages

import (
	"cmp"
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

	collapseReveal(c, "services-remote-offline-"+node.Record.NodeID, isRemote && !node.Online, 0, func() {
		s.libraryRemoteOfflineStrip(c, node)
	})
	if !isRemote && s.environmentMissing() {
		captionNum(c, s.servicesSummaryLine(c))
		s.setupGuide(c)
		return
	}

	s.renderServicesKPIStrip(c)
	s.renderExitedServiceCard(c)
	section(c, tr(c, "services.section.managed"), func() { s.managedServiceSection(c) })
	collapseReveal(c, "services-recent-section", s.hasVisibleRecentServices(), t.Density.CardGap, func() {
		s.renderRecentServicesBlock(c)
	})

	if !isRemote {
		vStack(c, t.Density.Row, func() {
			hRow(c, t.Density.Row, func() {
				heading(c, tr(c, "services.section.discovered"), 3).Grow(1).MinWidth(0)
				refreshIconButton(c, tr(c, "engine.discovery.refresh"), s.discovering).Disabled(s.discovering || s.busy).OnClick(s.refreshDiscovery)
			}).Padding(0, 2)
			s.discoveredServicesSection(c)
		})
	}
}

func (s *viewState) managedServiceSection(c *ui.Context) {
	services := s.effectiveManagedServices()
	preparing := s.pendingStandalonePreparations()
	gap := tokens(c).Density.CardGap
	vStack(c.Key("managed-service-section-body"), gap, func() {
		if len(services) > 0 || len(preparing) > 0 {
			multi := len(services)+len(preparing) > 1
			staggerColumn(c, "managed-service-list", gap, func(items *staggerList) {
				for idx, svc := range services {
					key := pick(svc.ServiceID != "", "svc-"+svc.ServiceID, fmt.Sprintf("svc-at-%d", idx))
					items.item(key, func() {
						if svc.State == "orphaned" {
							s.renderOrphanedServiceCard(c, svc)
						} else {
							s.renderRunningServiceCard(c, svc, idx, multi)
						}
					})
				}
				for _, prep := range preparing {
					items.item("prep-"+prep.engine+"|"+prep.model, func() { s.renderPreparingServiceCard(c, prep) })
				}
			})
			return
		}
		if !s.remoteView() && s.engineState.State == "failed" {
			s.renderFailedManagedCard(c)
			return
		}
		s.renderIdleManagedCard(c)
	}).Transition(sizeHeightTransition(c))
}

func (s *viewState) renderRunningServiceCard(c *ui.Context, state core.EngineState, idx int, multi bool) {
	t := tokens(c)
	outerR, innerR := t.Radius.Surface, concentricRadius(t.Radius.Surface, t.Card.Padding)
	svcKey := serviceKey(state)
	expanded := s.isServiceExpanded(svcKey, idx)
	modelName, engineTitle := s.serviceModelTitle(c, state), serviceEngineTitle(state)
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
		hWrap(c, t.Density.Row, func() {
			toggleRow := ui.Row(c.Key("toggle-"+svcKey)).Grow(1).MinWidth(200).AlignItems(ui.Center).Gap(t.Density.Stack).
				Padding(2, 4).Radius(t.Radius.XS).Role(ui.RoleButton).Focusable().Expanded(expanded).Label(modelName)
			applyHoverPressBg(toggleRow, ui.Color{}, t.Color.SurfaceHover, t.Color.SurfacePressed, false)
			toggleRow.OnClick(func() { s.toggleServiceExpanded(svcKey, idx) })
			var nameEl, engEl, metaEl ui.Element
			var metaLine string
			toggleRow.Children(func() {
				chevronBox(c, expanded)
				modelIconBox(c, s.modelIconHint(modelName)+" "+state.Model, 32, innerR)
				vGrow(c, 2, func() {
					hWrap(c, t.Density.Row, func() {
						nameEl = ui.Text(c, modelName).Bold().FontSize(t.Type.CardTitle).MinWidth(0).SingleLine()
						transitioning := state.State == "starting" || state.State == "stopping"
						inlineBadge(c, stateLabelFor(contextLocale(c), state.State), engineStateKind(state.State), badgeOptions{Size: sizeSM, Style: badgeDot, Live: transitioning}).
							MinWidth(serviceStateBadgeMinWidth(c))
						if state.LANAccess {
							smBadge(c, tr(c, "services.card.badge.lan"), stateWarning, badgeSoft)
						}
					}).MinWidth(0)
					metaParts := appendNonEmpty(nil,
						strings.TrimSpace(core.ComputeBackendLabel(s.serviceComputeBackend(state))),
						ctxStr,
						pick(state.Pid > 0, fmt.Sprintf("PID %d", state.Pid), ""),
						pick(state.Adopted, tr(c, "services.card.badge.adopted"), ""),
					)
					hWrap(c, 6, func() {
						if engineTitle != "" {
							renderBrandEngineIcon(c, state.Family+" "+state.Adapter+" "+s.engineIconHint(engineTitle)+" "+state.Executable, 12, t.Color.FgSecondary)
							engEl = secondaryCaption(c, engineTitle).MinWidth(0).SingleLine()
						}
						if len(metaParts) > 0 {
							metaLine = pick(engineTitle != "", "· ", "") + strings.Join(metaParts, " · ")
							metaEl = captionNum(c, metaLine).MinWidth(0).SingleLine()
						}
					}).MinWidth(0)
				})
			})
			var tips []string
			appendTruncatedTip(c, &tips, nameEl, modelName, t.Type.CardTitle, 700)
			if engineTitle != "" {
				appendTruncatedTip(c, &tips, engEl, engineTitle, t.Type.Caption, 400)
			}
			if metaLine != "" && isElementTextTruncated(c, metaEl, metaLine, metaLine, t.Type.Caption, 400) {
				tips = append(tips, strings.TrimPrefix(metaLine, "· "))
			}
			if len(tips) > 0 {
				studioTooltip(c, toggleRow, strings.Join(tips, "\n"))
			}
			if hasEndpoint {
				shortAddr := strings.TrimPrefix(strings.TrimPrefix(displayURL, "http://"), "https://")
				pillLabel := pick(state.LANAccess, trf(c, "services.card.lan_listen", "addr", shortAddr), shortAddr)
				copyPill := ui.Row(c).AlignSelf(ui.Center).AlignItems(ui.Center).MinHeight(26).Gap(6).
					Padding(4, 10).Radius(innerR).Role(ui.RoleButton).Focusable().
					Label(tr(c, "services.card.copy_endpoint") + " · " + pillLabel).
					OnClick(func() { s.copyServiceEndpoint(c, state) })
				studioTooltip(c, copyPill, tr(c, "services.card.copy_endpoint"))
				applyHoverPressBg(copyPill, t.Color.Sunken, t.Color.SurfaceHover, t.Color.SurfacePressed, false).
					Border(1, hoverPressColor(copyPill, t.Color.BorderSubtle, t.Color.BorderDefault, t.Color.BorderStrong, false))
				copyPill.Children(func() {
					captionNum(c, pillLabel).SingleLine()
					components.Icon(c, remixicon.Copy).Size(12, 12).Shrink(0).TextColor(t.Color.FgTertiary)
				})
			}
		})

		collapseReveal(c, "svc-body-"+svcKey, expanded, t.Density.Stack, func() {
			s.renderRunningServiceMetricsWell(c, state, modelName, ctxStr, innerR)
			collapseReveal(c, "svc-progress-"+svcKey, state.State == "starting" || state.State == "stopping", t.Density.Tight, func() {
				progressBar(c, -1, tr(c, "engine.status.transitioning"))
			})
			cardDivider(c)
			s.renderServiceCardActionsAndTunnel(c, state, modelName, engineTitle, multi)
		})
	})
}

func (s *viewState) renderRunningServiceMetricsWell(c *ui.Context, state core.EngineState, modelName, ctxStr string, innerR float32) {
	t := tokens(c)
	memVal := serviceMemoryDisplay(c, state)
	memGB, _, memKnown := core.ServiceMemoryUsage(state)
	memSummary := s.currentMemorySummary()
	bestSpeed, _ := s.bestSpeedForService(state)
	portCtxParts := appendNonEmpty(nil,
		pick(state.Port > 0, trf(c, "services.recent.port_fixed", "port", fmt.Sprintf("%d", state.Port)), ""),
		ctxStr,
	)
	portCtxVal := nonEmptyOrMissing(c, joinParts(portCtxParts))
	sourceSub := pick(s.remoteView(), s.nodeName(c, s.activeNode()),
		pick(state.Adopted, tr(c, "services.card.source.adopted"), tr(c, "services.card.source.managed")))
	if state.Pid > 0 {
		sourceSub = fmt.Sprintf("PID %d · %s", state.Pid, sourceSub)
	}

	metricCol := func(labelKey string, body func()) {
		ui.Column(c).Grow(1).MinWidth(160).Gap(4).Children(func() {
			ui.Text(c, tr(c, labelKey)).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
			body()
		})
	}
	vDiv := func() {
		if !compactLayout(c) {
			cardVerticalDivider(c)
		}
	}

	cardInsetWell(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Stretch).Padding(11, 16).Gap(t.Density.Section)).Radius(innerR).Children(func() {
		metricCol("services.card.metric.speed", func() {
			hRow(c, t.Density.Row, func() {
				if bestSpeed != nil {
					speedText := trf(c, "services.card.metric.speed_value", "tps", fmt.Sprintf("%.1f", bestSpeed.TokensPerSecond))
					truncText(c, speedText, t.Type.Section, 600, stateColor(c, stateSuccess), true)
					if bestSpeed.ReportRef != "" {
						ref := bestSpeed.ReportRef
						inlineButton(c, components.ButtonGhost, tr(c, "services.card.metric.view_report")).
							Label(trf(c, "services.card.metric.view_report_label", "model", modelName)).Shrink(0).
							OnClick(func() { s.openReport(ref) })
					}
				} else {
					truncText(c, tr(c, "services.card.metric.speed_unmeasured"), t.Type.Caption, 400, t.Color.FgTertiary, false)
				}
			}).MinHeight(t.Control.SM)
		})
		vDiv()
		metricCol("services.card.metric.memory", func() {
			truncText(c, memVal, t.Type.Section, 600, t.Color.FgPrimary, true)
			if memKnown && memSummary.Known && memSummary.AvailableGB > 0 {
				ratio := max(0, min(1, memGB/memSummary.AvailableGB))
				miniProgressBar(c, ratio, pick(ratio >= 0.85, t.Color.Warning.Solid, t.Color.Accent), 180)
			} else {
				ui.Box(c).FillWidth().MaxWidth(180).Height(4)
			}
		})
		vDiv()
		metricCol("services.card.metric.runtime", func() {
			truncText(c, portCtxVal, t.Type.Section, 600, t.Color.FgPrimary, true)
			truncText(c, sourceSub, t.Type.Caption, 400, t.Color.FgSecondary, true)
		})
	})
}

func (s *viewState) renderOrphanedServiceCard(c *ui.Context, state core.EngineState) {
	t := tokens(c)
	noticeBanner(c, noticeBannerOptions{
		Kind: stateWarning, Icon: remixicon.CircleAlert,
		Title: tr(c, "services.orphan.title"), Message: tr(c, "engine.service.orphan_notice"),
		Details: func() {
			vStack(c.Key("orphan-details-"+serviceKey(state)), t.Density.Tight, func() {
				if state.ModelName != "" {
					keyValueRow(c, tr(c, "common.model"), state.ModelName, false)
				} else if state.Candidate != "" {
					keyValueRow(c, tr(c, "engine.service.candidate_label"), displayName(state.Candidate), false)
				}
				if state.Pid > 0 {
					keyValueRow(c, "PID", fmt.Sprintf("%d", state.Pid), true)
				}
				if ep, ok := serviceEndpointDisplay(state); ok {
					keyValueRow(c, tr(c, "common.service_endpoint"), ep, true)
				}
			})
		},
		Actions: func() {
			if state.ServiceID == "" {
				s.stopOrphanButton(c)
				return
			}
			disabled := s.busy || s.running() != nil
			if s.destructiveDialog(c, destructiveOption{
				kind: destructiveStopOrphan, id: state.ServiceID, disabled: disabled,
				label: tr(c, "engine.orphan.stop"), confirmLabel: tr(c, "engine.orphan.stop_confirm"), prompt: tr(c, "engine.orphan.stop_prompt"),
			}) {
				s.stopOrphanServiceByID(state.ServiceID)
			}
			if orphanRecordRecoverable(state) && s.destructiveDialog(c, destructiveOption{
				kind: destructiveDiscardOrphan, id: state.ServiceID, disabled: disabled,
				label: tr(c, "engine.orphan.discard"), confirmLabel: tr(c, "engine.orphan.discard_confirm"), prompt: tr(c, "engine.orphan.discard_prompt"),
			}) {
				s.discardOrphanServiceByID(state.ServiceID)
			}
		},
	})
}

func (s *viewState) renderFailedManagedCard(c *ui.Context) {
	state := s.engineState
	actions := func() {
		if s.canStartManagedEngine() {
			primaryIconButton(c, remixicon.RotateCw, tr(c, "services.card.action.retry")).OnClick(s.startManagedEngine)
		}
		if state.LogPath != "" {
			outlineIconButton(c, remixicon.FileText, tr(c, "services.card.action.log")).OnClick(func() { s.openEngineCardLog(state.LogPath) })
		}
	}
	if state.Error != nil {
		errorRecoveryBannerWithHeadline(c, tr(c, "services.failed.title"), "", state.Error, actions)
		return
	}
	noticeBanner(c, noticeBannerOptions{Kind: stateDanger, Icon: remixicon.CircleAlert, Title: tr(c, "services.failed.title"), Actions: actions})
}

func (s *viewState) renderIdleManagedCard(c *ui.Context) {
	emptyGuideCard(c, emptyGuideOptions{
		Icon: remixicon.Server, Title: tr(c, "services.empty.title"), Description: tr(c, "services.empty.desc"), Surface: emptySunken,
		Action: func() {
			hWrapCenter(c, tokens(c).Density.Row, func() {
				if s.remoteView() {
					leadingIconButton(c, components.ButtonPrimary, remixicon.Plus, tr(c, "common.action.start_model")).
						Disabled(!s.activeNodeOnline() || s.busy).OnClick(s.openServiceParamsDrawerForNew)
				} else if s.canStartManagedEngine() {
					primaryActionButton(c, tr(c, "common.action.start_service"), s.actionBusy("start-engine")).
						Disabled(s.busy).OnClick(s.startManagedEngine)
				}
				button(c, tr(c, "overview.action.view_recommendations")).OnClick(func() { s.navigateTo("overview", "") })
				button(c, tr(c, "common.action.open_models")).OnClick(func() { s.navigateTo("models", "") })
			})
		},
	})
}

func defaultServiceContextSize(v int64) int64 { return cmp.Or(v, int64(8192)) }
