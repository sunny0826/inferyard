package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func starterAnyBenchmark(opts []starterOption) (hasScore, hasSpeed bool, speedKey string) {
	for _, opt := range opts {
		if starterBenchmarkScoreText(opt.Benchmark) != "" {
			hasScore = true
		}
		if k, v := starterBenchmarkSpeedText(opt.Benchmark); v != "" {
			hasSpeed = true
			if speedKey == "" {
				speedKey = k
			}
		}
	}
	return hasScore, hasSpeed, speedKey
}

func starterRowCompact(c *ui.Context, onCanvas, showScoreCol, showSpeedCol bool) bool {
	if compactLayout(c) {
		return true
	}
	width, _ := c.Size()
	if width <= 0 {
		return false
	}
	metricsW := float32(223)
	if showScoreCol {
		metricsW += 114
	}
	if showSpeedCol {
		metricsW += 104
	}
	chromeW := float32(379)
	if !onCanvas {
		chromeW += 36
	}
	return width-chromeW-metricsW < 250
}

func (s *viewState) starterOptionRow(c *ui.Context, key string, opt starterOption, selectedIdx *int, idx int, installed, onCanvas, showScoreCol, showSpeedCol bool, defaultSpeedKey string) {
	t := tokens(c)
	selected := selectedIdx != nil && *selectedIdx == idx
	compact := starterRowCompact(c, onCanvas, showScoreCol, showSpeedCol)
	rad := t.Radius.Surface
	padY, padX := float32(13), t.Card.PaddingX
	if !onCanvas {
		padY, padX = 11, 14
	}
	rowCard := ui.RadioBase(c.Key(key), selectedIdx, idx).Column().FillWidth().MinWidth(0).Gap(t.Density.Row).
		Padding(padY, padX).Radius(rad).
		Label(trf(c, "downloads.starter.select_option_label", "id", opt.ModelID))

	bg := t.Color.Sunken
	border := t.Color.BorderSubtle
	if onCanvas {
		bg = t.Color.Surface
		border = t.Color.BorderDefault
	}
	if c.Preferences().HighContrast {
		border = t.Color.BorderDefault
	}
	if selected {
		bg = t.Color.Surface
		if c.Theme().Dark {
			bg = t.Color.Elevated
		}
		border = t.Color.Accent
		applyAccentBorderOverlay(rowCard, t.Color.Accent, rad)
	} else if rowCard.Pressed() {
		bg = t.Color.SurfacePressed
		border = t.Color.BorderStrong
	} else if rowCard.Hovered() {
		bg = t.Color.SurfaceHover
		border = t.Color.BorderStrong
	}
	rowCard.Background(bg)
	if !selected {
		rowCard.Border(1, border)
	}
	if selected {
		applyShadow(rowCard, t.Elevation.MD)
	} else if onCanvas {
		applyShadow(rowCard, t.Elevation.XS)
	}

	summary := ""
	if entry, ok := core.CatalogEntryByID(opt.ModelID); ok && strings.TrimSpace(entry.Summary) != "" {
		summary = strings.TrimSpace(entry.Summary)
	}
	engineMeta := starterEngineDisplayLabel(opt.Engine, opt.Backend)
	if opt.Backend != "" {
		engineMeta += " · " + deviceLabel(opt.Backend)
	}

	title := starterOptionTitle(opt)
	var titleEl, engineEl, summaryEl ui.Element
	displayedSummary := "· " + summary

	rowCard.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Section).Children(func() {
			ui.Row(c).Grow(1).MinWidth(220).AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
				checkCircle := ui.Box(c).Size(18, 18).Radius(t.Radius.Full).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
				if selected {
					checkCircle.Background(t.Color.Accent).Children(func() {
						components.Icon(c, remixicon.Check).Size(11, 11).TextColor(t.Color.FgOnAccent)
					})
				} else {
					checkCircle.Border(1.5, t.Color.BorderStrong)
				}

				modelIconBox(c, opt.ModelTitle+" "+opt.Family+" "+opt.ModelID, 36, t.Radius.Control)

				hasFit := opt.FitLevel != "" && opt.FitLevel != "fits"
				showSummary := summary != ""
				if showSummary && !compact && installed && hasFit {
					if w, _ := c.Size(); w > 0 && w < 1160 {
						showSummary = false
					}
				}

				ui.Column(c).Grow(1).MinWidth(0).ClipX().Gap(3).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
						titleEl = ui.Text(c, title).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine().TruncateMiddle()
						inlineBadge(c, starterTierLabel(opt.Tier), starterTierState(opt.Tier), badgeOptions{Style: badgeSoft, Size: sizeSM})
						if _, running := s.findRunningStarterService(opt); running {
							starterInlineStatus(c, tr(c, "common.state.running"), stateSuccess)
						} else if installed {
							starterInlineStatus(c, tr(c, "downloads.badge.installed"), stateSuccess)
						}
					})
					ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(5).Children(func() {
						renderBrandEngineIcon(c, opt.Engine, 12, t.Color.FgSecondary)
						engineEl = ui.Text(c, engineMeta).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
						if hasFit {
							starterInlineStatus(c, deviceLabel(opt.FitLevel), starterFitState(opt.FitLevel))
						}
						if showSummary {
							summaryEl = ui.Text(c, displayedSummary).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).Grow(1).Basis(0).MinWidth(0).SingleLine()
						}
					})
				})
			})

			if !compact {
				renderStarterRowMetricColumns(c, opt, showScoreCol, showSpeedCol, defaultSpeedKey)
			}
		})

		if compact {
			cardDivider(c)
			renderStarterTileMetrics(c, opt)
		}
	})
	var tips []string
	if isElementTextTruncated(c, titleEl, title, title, t.Type.Body, 700) {
		tips = append(tips, title)
	}
	if isElementTextTruncated(c, engineEl, engineMeta, engineMeta, t.Type.Caption, 400) {
		tips = append(tips, engineMeta)
	}
	if summaryEl.Valid() && isElementTextTruncated(c, summaryEl, displayedSummary, summary, t.Type.Caption, 400) {
		tips = append(tips, summary)
	}
	if len(tips) > 0 {
		studioTooltip(c, rowCard, strings.Join(tips, "\n"))
	}
}

func starterInlineStatus(c *ui.Context, label string, kind stateKind) {
	t := tokens(c)
	scale := stateScale(c, kind)
	ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4).Padding(0, 0, 0, 3).Label(label).Children(func() {
		ui.Box(c).Size(5, 5).Shrink(0).Radius(t.Radius.Full).Background(scale.Solid)
		ui.Text(c, label).FontSize(t.Type.Caption).FontWeight(500).TextColor(scale.Fg).SingleLine()
	})
}

func renderStarterRowMetricColumns(c *ui.Context, opt starterOption, showScoreCol, showSpeedCol bool, defaultSpeedKey string) {
	t := tokens(c)
	cell := func(w float32, label, val string, valColor ui.Color, bold bool) {
		ui.Column(c).Width(w).Shrink(0).AlignItems(ui.End).Gap(2).Children(func() {
			ui.Text(c, label).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgTertiary).SingleLine()
			el := ui.Text(c, val).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(valColor).SingleLine()
			if bold {
				el.FontWeight(600)
			}
		})
	}

	ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Box(c).Width(1).Height(28).Shrink(0).Background(t.Color.BorderDefault)
		if showScoreCol {
			score := starterBenchmarkScoreText(opt.Benchmark)
			if score != "" {
				cell(102, tr(c, "downloads.starter.metric.zh_core"), score, t.Color.FgPrimary, true)
			} else {
				cell(102, tr(c, "downloads.starter.metric.zh_core"), "—", t.Color.FgTertiary, false)
			}
		}
		if showSpeedCol {
			sk, sv := starterBenchmarkSpeedText(opt.Benchmark)
			if sk == "" {
				sk = defaultSpeedKey
			}
			if sv != "" {
				cell(92, tr(c, sk), sv, stateColor(c, stateSuccess), true)
			} else {
				cell(92, tr(c, sk), "—", t.Color.FgTertiary, false)
			}
		}
		dlVal := "—"
		if opt.EstimatedDownloadBytes > 0 {
			dlVal = formatDownloadBytes(opt.EstimatedDownloadBytes)
		}
		cell(76, tr(c, "downloads.starter.metric.download"), dlVal, t.Color.FgPrimary, opt.EstimatedDownloadBytes > 0)
		ramVal := "—"
		if opt.EstimatedRAMBytes > 0 {
			ramVal = formatDownloadBytes(opt.EstimatedRAMBytes)
		}
		cell(66, tr(c, "downloads.starter.metric.ram"), ramVal, t.Color.FgPrimary, opt.EstimatedRAMBytes > 0)
		ctxVal := "—"
		if opt.RecommendedContext > 0 {
			ctxVal = starterContextShort(opt.RecommendedContext)
		}
		cell(44, tr(c, "downloads.starter.metric.context"), ctxVal, t.Color.FgPrimary, opt.RecommendedContext > 0)
	})
}

func (s *viewState) starterOptionTile(c *ui.Context, st *downloadsUIState, idx int, opt starterOption, onCanvas, showScoreCol, showSpeedCol bool, defaultSpeedKey string) {
	s.starterOptionRow(c, "starter-option-"+opt.ModelID, opt, &st.starterChoice, idx, s.isStarterOptionInstalled(opt), onCanvas, showScoreCol, showSpeedCol, defaultSpeedKey)
}

func renderStarterTileMetrics(c *ui.Context, opt starterOption) {
	t := tokens(c)
	ui.Row(c).FillWidth().Wrap().Gap(t.Density.Stack).Children(func() {
		if score := starterBenchmarkScoreText(opt.Benchmark); score != "" {
			starterTileMetric(c, tr(c, "downloads.starter.metric.zh_core"), score)
		}
		if speedKey, speedVal := starterBenchmarkSpeedText(opt.Benchmark); speedVal != "" {
			starterTileMetric(c, tr(c, speedKey), speedVal)
		}
		if opt.EstimatedDownloadBytes > 0 {
			starterTileMetric(c, tr(c, "downloads.starter.metric.download"), formatDownloadBytes(opt.EstimatedDownloadBytes))
		}
		if opt.EstimatedRAMBytes > 0 {
			starterTileMetric(c, tr(c, "downloads.starter.metric.ram"), formatDownloadBytes(opt.EstimatedRAMBytes))
		}
		if opt.RecommendedContext > 0 {
			starterTileMetric(c, tr(c, "downloads.starter.metric.context"), starterContextShort(opt.RecommendedContext))
		}
	})
}

func starterTileMetric(c *ui.Context, label, value string) {
	t := tokens(c)
	ui.Column(c).Gap(t.Density.Hairline).Children(func() {
		ui.Text(c, label).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgTertiary).SingleLine()
		ui.Text(c, value).FontSize(t.Type.Caption).Bold().FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
	})
}

func (s *viewState) renderStarterRecommendedArgsStrip(c *ui.Context, key string, chosen starterOption) {
	collapseReveal(c, key+"-reveal", len(chosen.RecommendedArgs) > 0, 0, func() {
		t := tokens(c)
		argsText := strings.Join(chosen.RecommendedArgs, " ")
		applyMaterial(c, ui.Row(c.Key(key)).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
			inlineBadge(c, tr(c, "downloads.starter.recommended_args"), stateInfo, badgeOptions{Style: badgeSoft, Size: sizeSM})
			ui.Text(c, argsText).Selectable().FontSize(t.Type.Caption).FontFeatures("tnum").Grow(1).MinWidth(160)
			outlineButton(c, tr(c, "downloads.action.copy")).Label(tr(c, "downloads.starter.copy_recommended_args_label")).OnClick(func() {
				s.copyDownloadText(c, tr(c, "downloads.copy_subject.recommended_args"), argsText)
			})
		})
	})
}

func (s *viewState) renderStarterInstalledCTAs(c *ui.Context, chosen starterOption) {
	if svc, running := s.findRunningStarterService(chosen); running {
		if usageURL, ok := serviceLocalURL(svc); ok {
			if outlineButton(c, tr(c, "services.card.action.usage")).Clicked() {
				s.openServiceUsageDrawer(usageURL, s.serviceModelTitle(c, svc), serviceEngineTitle(svc))
			}
		}
		if morphingLabelButton(c, "starter-primary-cta", components.ButtonPrimary, sizeMD, tr(c, "overview.rec.action.view_service")).Clicked() {
			s.navigateTo("services", "")
		}
		return
	}
	canStart := !s.busy && (!s.remoteView() || s.activeNodeOnline())
	if outlineButton(c, tr(c, "overview.rec.action.configure_run")).Disabled(!canStart).Clicked() {
		s.launchStarterOption(chosen, true)
	}
	if morphingLabelButton(c, "starter-primary-cta", components.ButtonPrimary, sizeMD, tr(c, "overview.rec.action.run_now")).Disabled(!canStart).Clicked() {
		s.launchStarterOption(chosen, false)
	}
}

func (s *viewState) starterPrimaryCTA(c *ui.Context, st *downloadsUIState, chosen starterOption, navigateToDownloads bool) {
	variant := components.ButtonPrimary
	label := ""
	disabled := s.busy
	var onClick func()
	var fallbackModelURL string

	switch chosen.Engine {
	case "polystrata":
		if s.downloadActive("polystrata") || s.downloadActive("polystrata_model") {
			variant, label, disabled = components.ButtonSecondary, tr(c, "downloads.action.installing"), true
		} else if s.isStarterOptionInstalled(chosen) {
			s.renderStarterInstalledCTAs(c, chosen)
			return
		} else {
			label = tr(c, "downloads.starter.cta.install_polystrata")
			if s.isEngineFamilyInstalled("polystrata") {
				label = tr(c, "downloads.starter.cta.install_polystrata_model")
			}
			onClick = func() { s.startStarterOption(chosen, navigateToDownloads) }
		}
	case "mlx-lm", "vllm":
		engineInstalled := s.isStarterEngineInstalled(chosen)
		modelInstalled := s.isStarterModelInstalled(chosen)
		if engineInstalled && modelInstalled {
			s.renderStarterInstalledCTAs(c, chosen)
			return
		} else if fam, _, _, ok := s.starterManagedVenvTarget(chosen.Engine); ok && s.isEngineFamilyDownloading(fam) {
			variant, label, disabled = components.ButtonSecondary, tr(c, "downloads.action.installing"), true
		} else if entry, ok := core.CatalogEntryByID(chosen.ModelID); ok && s.isModelEntryDownloading(entry) {
			variant, label, disabled = components.ButtonSecondary, tr(c, "downloads.action.downloading"), true
		} else {
			label = tr(c, "downloads.starter.cta.download_bundle")
			switch {
			case engineInstalled:
				label = tr(c, "downloads.starter.cta.download_model")
			case modelInstalled:
				label = tr(c, "downloads.starter.cta.download_engine")
			}
			onClick = func() { s.startStarterOption(chosen, navigateToDownloads) }
		}
	default:
		engineInstalled := s.isStarterEngineInstalled(chosen)
		modelInstalled := s.isStarterModelInstalled(chosen)
		if engineInstalled && modelInstalled {
			s.renderStarterInstalledCTAs(c, chosen)
			return
		}
		hostPlatform := s.downloadsHostPlatform()
		engineURL := starterDirectEngineURL(s.starterRecommendation(), hostPlatform, chosen)
		modelURL := starterModelURLForOption(chosen, st.modelSource)
		switch {
		case engineInstalled && modelURL != "":
			label = tr(c, "downloads.starter.cta.download_model")
			onClick = func() { s.startStarterOption(chosen, navigateToDownloads) }
		case modelInstalled && engineURL != "":
			label = tr(c, "downloads.starter.cta.download_engine")
			onClick = func() { s.startStarterOption(chosen, navigateToDownloads) }
		case !engineInstalled && !modelInstalled && engineURL != "" && modelURL != "":
			label = tr(c, "downloads.starter.cta.download_bundle")
			onClick = func() { s.startStarterOption(chosen, navigateToDownloads) }
		default:
			label = tr(c, "downloads.starter.cta.view_engine_install")
			disabled = false
			onClick = func() {
				if navigateToDownloads {
					s.navigateTo("engines", "")
				}
				famID, relID, buildID := starterDirectDrawerTarget(s.engineCatalogRegistry(), hostPlatform, chosen)
				st.openEngineDrawer(famID, relID, hostPlatform, buildID)
			}
			if !modelInstalled && modelURL != "" {
				fallbackModelURL = modelURL
			}
		}
	}

	btn := morphingLabelButton(c, "starter-primary-cta", variant, sizeMD, label).Disabled(disabled)
	if onClick != nil && btn.Clicked() {
		onClick()
	}
	if fallbackModelURL != "" {
		outlineButton(c, tr(c, "downloads.starter.cta.download_model")).Disabled(s.busy).OnClick(func() {
			if navigateToDownloads {
				s.setStarterPanelExpanded(false)
				s.navigateTo("overview", "")
			}
			s.acquireModelSource(fallbackModelURL, "")
		})
	}
}
