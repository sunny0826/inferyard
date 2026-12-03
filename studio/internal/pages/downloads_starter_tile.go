package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) starterOptionTile(c *ui.Context, st *downloadsUIState, idx int, opt starterOption, selected bool) {
	t := tokens(c)
	installed := s.isStarterOptionInstalled(opt)

	tile := ui.Column(c.Key("starter-option-" + opt.ModelID)).MinWidth(210).Grow(1).Gap(t.Density.Row).Padding(t.Density.Stack).Radius(t.Radius.Floating).Role(ui.RoleButton).Focusable().Label(trf(c, "downloads.starter.select_option_label", "id", opt.ModelID))
	bg := t.Color.Sunken
	border := t.Color.BorderSubtle
	if c.Preferences().HighContrast {
		border = t.Color.BorderDefault
	}
	if selected {
		bg = t.Color.Surface
		if c.Theme().Dark {
			bg = t.Color.Elevated
		}
		border = t.Color.Accent
	} else if tile.Pressed() {
		bg = t.Color.SurfacePressed
		border = t.Color.BorderStrong
	} else if tile.Hovered() {
		bg = t.Color.SurfaceHover
		border = t.Color.BorderStrong
	}
	tile.Background(bg).Border(1.5, border)
	if selected {
		applyShadow(tile, t.Elevation.XS)
	}
	tile.OnClick(func() {
		st.starterChoice = idx
		if opt.Engine == "polystrata" {
			st.polystrataDrawerModelID = opt.ModelID
		}
	})

	tile.Children(func() {
		// Top row: tier badge, fit badge, installed badge, selection circle
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				badge(c, starterTierLabel(opt.Tier), starterTierState(opt.Tier), badgeOptions{Style: badgeSoft, Size: sizeSM})
				if opt.FitLevel != "" {
					badge(c, deviceLabel(opt.FitLevel), starterFitState(opt.FitLevel), badgeOptions{Style: badgeOutline, Size: sizeSM})
				}
				if installed {
					badge(c, tr(c, "downloads.badge.installed"), stateSuccess, badgeOptions{Style: badgeSoft, Size: sizeSM})
				}
			})
			checkCircle := ui.Box(c).Size(16, 16).Radius(t.Radius.Full).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
			if selected {
				checkCircle.Background(t.Color.Accent).Children(func() {
					components.Icon(c, remixicon.Check).Size(10, 10).TextColor(t.Color.FgOnAccent)
				})
			} else {
				checkCircle.Border(1.5, t.Color.BorderStrong)
			}
		})

		// Title & Engine/Backend line
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, opt.ModelTitle+" "+opt.Family+" "+opt.ModelID, 32, t.Radius.Control)
			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Hairline).Children(func() {
				ui.Text(c, starterOptionTitle(opt)).Bold()
				engineMeta := starterEngineDisplayLabel(opt.Engine, opt.Backend)
				if opt.Backend != "" {
					engineMeta += " · " + deviceLabel(opt.Backend)
				}
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					renderBrandEngineIcon(c, opt.Engine, 12, t.Color.FgSecondary)
					ui.Text(c, engineMeta).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				})
			})
		})

		ui.Spacer(c)

		// Metrics row: Benchmark / Download / RAM / Context
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		renderStarterTileMetrics(c, opt)
	})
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
		ui.Text(c, label).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgTertiary)
		ui.Text(c, value).FontSize(t.Type.Caption).Bold().FontFeatures("tnum").TextColor(t.Color.FgPrimary)
	})
}

func (s *viewState) renderStarterRecommendedArgsStrip(c *ui.Context, key string, chosen starterOption) {
	collapseReveal(c, key+"-reveal", len(chosen.RecommendedArgs) > 0, 0, func() {
		t := tokens(c)
		argsText := strings.Join(chosen.RecommendedArgs, " ")
		applyMaterial(c, ui.Row(c.Key(key)).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
			badge(c, tr(c, "downloads.starter.recommended_args"), stateInfo, badgeOptions{Style: badgeSoft, Size: sizeSM})
			ui.Text(c, argsText).Selectable().FontSize(t.Type.Caption).FontFeatures("tnum").Grow(1).MinWidth(160)
			outlineButton(c, tr(c, "downloads.action.copy")).Label(tr(c, "downloads.starter.copy_recommended_args_label")).OnClick(func() {
				s.copyDownloadText(c, tr(c, "downloads.copy_subject.recommended_args"), argsText)
			})
		})
	})
}

func (s *viewState) starterPrimaryCTA(c *ui.Context, st *downloadsUIState, chosen starterOption, navigateToDownloads bool) {
	variant := components.ButtonPrimary
	label := ""
	disabled := s.busy
	var onClick func()
	var fallbackModelURL string

	switch chosen.Engine {
	case "polystrata":
		if s.downloadActive("polystrata") {
			variant, label, disabled = components.ButtonSecondary, tr(c, "downloads.action.installing"), true
		} else if s.isStarterOptionInstalled(chosen) {
			variant, label, disabled = components.ButtonSecondary, tr(c, "downloads.starter.cta.ready"), true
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
			variant, label, disabled = components.ButtonSecondary, tr(c, "downloads.starter.cta.ready"), true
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
			variant, label, disabled = components.ButtonSecondary, tr(c, "downloads.starter.cta.ready"), true
			break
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
					s.selected = "library"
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
				s.selected = "library"
			}
			s.acquireModelSource(fallbackModelURL, "")
		})
	}
}
