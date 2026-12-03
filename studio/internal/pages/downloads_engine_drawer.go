package pages

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) downloadsEngineDrawer(c *ui.Context) {
	st := s.ensureDownloadsUI()
	c.Key("downloads-engine-detail-drawer")
	drawerTitle := tr(c, "downloads.engine_drawer.title")
	if !st.engineDrawerOpen {
		drawer(c, &st.engineDrawerOpen, drawerOptions{Label: drawerTitle, Title: drawerTitle}, nil)
		return
	}
	family, ok := s.engineCatalogRegistry().FamilyByID(st.engineDrawerFamilyID)
	if !ok || len(family.Releases) == 0 {
		st.engineDrawerOpen = false
		drawer(c, &st.engineDrawerOpen, drawerOptions{Label: drawerTitle, Title: drawerTitle}, nil)
		return
	}

	hostPlatform := s.downloadsHostPlatform()
	hasStable, hasNonStable := engineChannelMix(family.Releases)
	releases := filterEngineReleases(family.Releases, st.drawerStableOnly && hasStable)
	rel := resolveEngineRelease(st.selectedRelease[family.ID], releases)
	platforms := rel.Platforms()
	activePlatform := resolveEnginePlatform(st.selectedPlatform[family.ID], hostPlatform, platforms)
	builds := rel.BuildsForPlatform(activePlatform)
	build := pickEngineBuildForIDPref(st.selectedBuild[family.ID], builds, activePlatform == hostPlatform && s.localPrefersCUDA())

	drawer(c, &st.engineDrawerOpen, drawerOptions{
		Label: drawerTitle,
		Title: family.Name,
		Width: c.Theme().Space(145),
	}, func(ui.Element) {
		t := tokens(c)
		isPolystrataManaged := family.ID == "polystrata" && build.AcquireMode == core.EngineAcquireManagedSetup && (build.Platform == hostPlatform || build.Platform == "any")
		var polystrataSelected starterOption
		var hasPolystrataOpt bool

		ui.Scroll(c.Key("downloads-engine-drawer-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				if family.Description != "" {
					ui.Text(c, family.Description).FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)
				}
				ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					inlineBadge(c, core.ModelFormatLabel(family.ModelFormat), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
					if rel.Version != "" {
						inlineBadge(c, rel.Version, stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
					}
					inlineBadge(c, core.ChannelLabel(rel.Channel), engineChannelState(rel.Channel), badgeOptions{Style: badgeSoft, Size: sizeSM})
					if build.Variant != "" {
						inlineBadge(c, build.Variant, stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
					}
				})

				if isPolystrataManaged {
					polystrataSelected, hasPolystrataOpt = s.polystrataDrawerSetupSection(c, st, hostPlatform)
					cmd := ""
					if hasPolystrataOpt {
						cmd = polystrataCLICommand(build, polystrataRequestForOption(polystrataSelected, st.polystrataModelSource))
					}
					note := strings.TrimSpace(build.Note)
					componentFoldKeyed(c, "polystrata-drawer-cli-fold", tr(c, "downloads.engine_drawer.fold.cli_instructions"), func() {
						ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
							ui.Text(c, tr(c, "downloads.polystrata.drawer.gguf_reuse_hint")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
							if note != "" {
								ui.Text(c, note).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
							}
							if cmd != "" {
								applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Inset), materialInset).Children(func() {
									ui.Text(c, cmd).Grow(1).MinWidth(0).Selectable().FontSize(t.Type.Caption)
									outlineIconButton(c, remixicon.Copy, tr(c, "downloads.action.copy_cmd")).OnClick(func() {
										s.copyDownloadText(c, tr(c, "downloads.copy_subject.install_cmd"), cmd)
									})
								})
							}
						})
					})
					componentFoldKeyed(c, "polystrata-drawer-meta-fold", tr(c, "downloads.engine_drawer.fold.release_and_files"), func() {
						ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
							s.engineDrawerConfigSection(c, st, family, releases, rel, platforms, activePlatform, builds, build, hostPlatform, hasStable && hasNonStable)
							s.engineDrawerArtifactsSection(c, build)
						})
					})
					return
				}

				ui.Text(c, trf(c, "downloads.platform.supported_line", "platforms", enginePlatformSummary(rel))).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				s.engineDrawerConfigSection(c, st, family, releases, rel, platforms, activePlatform, builds, build, hostPlatform, hasStable && hasNonStable)
				s.engineDrawerArtifactsSection(c, build)
				s.engineDrawerInstructionsBlock(c, strings.TrimSpace(build.Note), strings.TrimSpace(build.InstallCommand))
			})
		})

		s.engineDrawerFooter(c, st, family, rel, build, hostPlatform, polystrataSelected, hasPolystrataOpt)
	})
}

func (s *viewState) engineDrawerConfigSection(
	c *ui.Context,
	st *downloadsUIState,
	family core.EngineFamilyCatalog,
	releases []core.EngineRelease,
	rel core.EngineRelease,
	platforms []string,
	activePlatform string,
	builds []core.EnginePlatformBuild,
	build core.EnginePlatformBuild,
	hostPlatform string,
	showStableToggle bool,
) {
	t := tokens(c)
	ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
		collapseReveal(c, "engine-drawer-stable-"+family.ID, showStableToggle, 0, func() {
			prev := st.drawerStableOnly
			components.Checkbox(c, &st.drawerStableOnly, tr(c, "downloads.engine_drawer.stable_only"))
			if st.drawerStableOnly != prev {
				nextReleases := filterEngineReleases(family.Releases, st.drawerStableOnly)
				nextRel := resolveEngineRelease(st.selectedRelease[family.ID], nextReleases)
				if nextRel.ID != st.selectedRelease[family.ID] {
					st.selectedRelease[family.ID] = nextRel.ID
					st.selectedBuild[family.ID] = ""
				}
			}
		})
		collapseReveal(c, "engine-drawer-ver-field-"+family.ID, len(releases) > 1, 0, func() {
			verLabel := tr(c, "downloads.engine_drawer.select_version")
			ui.Field(c, verLabel, func() {
				ui.Box(c.Key("downloads-drawer-ver-" + family.ID)).FillWidth().Children(func() {
					chosenID := rel.ID
					sel := studioSelect(c, &chosenID)
					distLabel := core.DistributionLabel(rel.Distribution)
					sel.Trigger.FillWidth().MinWidth(0).Label(verLabel).Value(rel.Version + " · " + distLabel).Children(func() {
						ui.Text(c, rel.Version+" · "+distLabel).SingleLine()
					})
					sel.Popup(func(ui.Element) {
						components.ScrollView(c, components.ScrollViewOptions{}).Label(tr(c, "downloads.engine_drawer.version_list")).MaxHeight(220).Children(func() {
							for _, candidate := range releases {
								itemLabel := engineReleaseOptionLabel(candidate)
								sel.Item(candidate.ID).Label(itemLabel).Children(func() {
									ui.Text(c, itemLabel).SingleLine()
								})
							}
						})
					})
					if sel.Trigger.Changed() {
						st.selectedRelease[family.ID] = chosenID
						st.selectedBuild[family.ID] = ""
					}
				})
			})
		})
		collapseReveal(c, "engine-drawer-plat-field-"+family.ID, len(platforms) > 1, 0, func() {
			platFieldLabel := tr(c, "downloads.engine_drawer.select_platform")
			ui.Field(c, platFieldLabel, func() {
				ui.Box(c.Key("downloads-drawer-plat-" + family.ID)).FillWidth().Children(func() {
					chosenPlat := activePlatform
					sel := studioSelect(c, &chosenPlat)
					sel.Trigger.FillWidth().MinWidth(0).Label(platFieldLabel).Value(core.PlatformLabel(activePlatform)).Children(func() {
						ui.Text(c, core.PlatformLabel(activePlatform)).SingleLine()
					})
					sel.Popup(func(ui.Element) {
						components.ScrollView(c, components.ScrollViewOptions{}).Label(tr(c, "downloads.engine_drawer.platform_list")).MaxHeight(220).Children(func() {
							for _, plat := range platforms {
								platLabel := core.PlatformLabel(plat)
								sel.Item(plat).Label(platLabel).Children(func() {
									ui.Text(c, platLabel).SingleLine()
								})
							}
						})
					})
					if sel.Trigger.Changed() {
						st.selectedPlatform[family.ID] = chosenPlat
						st.selectedBuild[family.ID] = ""
					}
				})
			})
		})
		collapseReveal(c, "engine-drawer-variant-ctrl-"+family.ID, len(builds) > 1, 0, func() {
			opts := make([]components.NativeSelectOption[string], 0, len(builds))
			for _, candidate := range builds {
				label := candidate.Variant
				if label == "" {
					label = candidate.ID
				} else if cls := core.ComputeBackendClass(label); cls == "gpu" && !strings.Contains(strings.ToLower(label), "gpu") {
					label = "GPU · " + label
				}
				opts = append(opts, components.NativeSelectOption[string]{Value: candidate.ID, Label: label})
			}
			chosenBuild := build.ID
			segmentedControl(c, tr(c, "downloads.engine_drawer.select_variant"), &chosenBuild, opts)
			if chosenBuild != build.ID {
				st.selectedBuild[family.ID] = chosenBuild
			}
		})

		keyValueRow(c, tr(c, "downloads.engine_drawer.field.channel"), core.ChannelLabel(rel.Channel), false)
		keyValueRow(c, tr(c, "downloads.engine_drawer.field.distribution"), core.DistributionLabel(rel.Distribution), false)
		keyValueRow(c, tr(c, "downloads.engine_drawer.field.platform"), core.PlatformLabel(build.Platform), false)
		collapseReveal(c, "engine-drawer-kv-variant-"+family.ID, build.Variant != "", 0, func() {
			keyValueRow(c, tr(c, "downloads.engine_drawer.field.variant"), build.Variant, false)
		})
		keyValueRow(c, tr(c, "downloads.engine_drawer.field.acquire_mode"), core.AcquireModeLabel(build.AcquireMode), false)
		total := build.TotalBytes()
		collapseReveal(c, "engine-drawer-kv-size-"+family.ID, total > 0, 0, func() {
			keyValueRow(c, tr(c, "downloads.engine_drawer.field.total_size"), catalogHumanSize(total), true)
		})
		collapseReveal(c, "engine-drawer-platform-mismatch-"+family.ID, build.Platform != "any" && build.Platform != hostPlatform, 0, func() {
			noticeBanner(c, noticeBannerOptions{
				Kind:    stateWarning,
				Size:    bannerCompact,
				Message: trf(c, "downloads.engine_drawer.platform_mismatch", "platform", core.PlatformLabel(hostPlatform)),
			})
		})
	})
}

func (s *viewState) engineDrawerArtifactsSection(c *ui.Context, build core.EnginePlatformBuild) {
	t := tokens(c)
	sectionTitle := tr(c, "downloads.engine_drawer.section.files")
	if len(build.Artifacts) == 1 && build.Artifacts[0].Role == "release_page" {
		sectionTitle = tr(c, "downloads.engine_drawer.section.urls")
	}
	heading(c, sectionTitle, 3)

	for i, art := range build.Artifacts {
		index, artifact := i, art
		title := artifact.Label
		if title == "" {
			title = artifact.Filename
		}
		applyMaterial(c, ui.Column(c.Key(fmt.Sprintf("downloads-art-%s-%d", build.ID, index))).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				ui.Text(c, title).Bold()
				if artifact.Bytes > 0 {
					badge(c, catalogHumanSize(artifact.Bytes), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
				}
			})
			ui.Text(c, artifact.URL).Selectable().FontSize(t.Type.Caption)
			if artifact.Role != "release_page" {
				shaLine := tr(c, "downloads.engine_drawer.sha256_missing")
				if sha := strings.TrimSpace(artifact.SHA256); sha != "" {
					shaLine = trf(c, "downloads.engine_drawer.sha256_value", "sha256", sha)
				}
				ui.Text(c, shaLine).Selectable().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
			}
			studioTooltipGroup(c, ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
				indexStr := strconv.Itoa(index)
				outlineIconButton(c, remixicon.Copy, tr(c, "downloads.engine_drawer.btn.copy_url")).Label(trf(c, "downloads.engine_drawer.copy_url_label", "buildId", build.ID, "index", indexStr)).OnClick(func() {
					s.copyDownloadText(c, tr(c, "downloads.engine_drawer.section.urls"), artifact.URL)
				})
				if sha := strings.TrimSpace(artifact.SHA256); sha != "" {
					outlineIconButton(c, remixicon.Copy, tr(c, "downloads.engine_drawer.btn.copy_sha256")).Label(trf(c, "downloads.engine_drawer.copy_sha256_label", "buildId", build.ID, "index", indexStr)).OnClick(func() {
						s.copyDownloadText(c, "SHA-256", sha)
					})
				}
				outlineIconButton(c, remixicon.ExternalLink, tr(c, "downloads.engine_drawer.btn.open_link")).Label(trf(c, "downloads.engine_drawer.open_link_label", "buildId", build.ID, "index", indexStr)).OnClick(func() {
					s.openDownloadURL(c, title, artifact.URL)
				})
			})
		})
	}
}

func (s *viewState) engineDrawerInstructionsBlock(c *ui.Context, note, cmd string) {
	if note == "" && cmd == "" {
		return
	}
	t := tokens(c)
	heading(c, tr(c, "downloads.engine_drawer.section.instructions"), 3)
	if note != "" {
		ui.Text(c, note).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
	}
	if cmd != "" {
		applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Inset), materialInset).Children(func() {
			ui.Text(c, cmd).Grow(1).MinWidth(0).Selectable().FontSize(t.Type.Caption)
			outlineIconButton(c, remixicon.Copy, tr(c, "downloads.action.copy_cmd")).OnClick(func() {
				s.copyDownloadText(c, tr(c, "downloads.copy_subject.install_cmd"), cmd)
			})
		})
	}
}

func (s *viewState) engineDrawerFooter(
	c *ui.Context,
	st *downloadsUIState,
	family core.EngineFamilyCatalog,
	rel core.EngineRelease,
	build core.EnginePlatformBuild,
	hostPlatform string,
	polystrataSelected starterOption,
	hasPolystrataOpt bool,
) {
	t := tokens(c)
	ui.Column(c.Key("downloads-engine-drawer-footer")).FillWidth().Shrink(0).Gap(t.Density.Row).Children(func() {
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				if family.SupportsWizard {
					outlineButton(c, tr(c, "downloads.engine_drawer.register_local")).Label(trf(c, "downloads.engine_drawer.register_local_label", "id", family.ID)).OnClick(func() {
						st.engineDrawerOpen = false
						s.openLocalEngineWizard(family.ID)
					})
				}
				if relURL := engineReleaseLink(family, rel); relURL != "" && relURL != build.PrimaryURL() {
					ghostButton(c, tr(c, "downloads.engine_drawer.open_release_page")).OnClick(func() {
						s.openDownloadURL(c, family.Name+" "+rel.Version, relURL)
					})
				}
			})
			releaseInstalled := s.isCatalogEngineBuildInstalled(family.ID, rel, build, hostPlatform)
			ui.Box(c).Grow(1)
			hasCTA := false
			ctaVariant := components.ButtonPrimary
			ctaLabel := ""
			ctaAriaLabel := ""
			ctaDisabled := false
			var ctaOnClick func()
			installAria := trf(c, "downloads.engine_drawer.install_version_label", "id", family.ID)
			switch {
			case build.AcquireMode == core.EngineAcquireManagedSetup && (build.Platform == hostPlatform || build.Platform == "any"):
				hasCTA = true
				ctaText := tr(c, "downloads.engine_drawer.install_polystrata")
				if s.isEngineFamilyInstalled("polystrata") {
					ctaText = tr(c, "downloads.engine_drawer.install_selected_model")
				}
				if s.downloadActive("polystrata") {
					ctaLabel, ctaAriaLabel, ctaDisabled = tr(c, "downloads.action.installing"), installAria, true
				} else if (hasPolystrataOpt && s.isStarterOptionInstalled(polystrataSelected)) || (!hasPolystrataOpt && releaseInstalled) {
					ctaVariant, ctaLabel, ctaDisabled = components.ButtonSecondary, tr(c, "downloads.starter.cta.ready"), true
				} else {
					ctaLabel, ctaAriaLabel, ctaDisabled = ctaText, installAria, s.busy || !hasPolystrataOpt
					ctaOnClick = func() {
						if !hasPolystrataOpt {
							return
						}
						req := polystrataRequestForOption(polystrataSelected, st.polystrataModelSource)
						st.engineDrawerOpen = false
						s.acquirePolystrataSetup(req)
					}
				}
			case build.CanManagedVenvInstallOn(hostPlatform):
				hasCTA = true
				ctaAriaLabel = installAria
				if s.isEngineFamilyDownloading(family) {
					ctaLabel, ctaDisabled = tr(c, "downloads.action.installing"), true
				} else if releaseInstalled {
					ctaVariant, ctaLabel, ctaDisabled = components.ButtonSecondary, tr(c, "downloads.starter.cta.ready"), true
				} else {
					ctaLabel, ctaDisabled = tr(c, "downloads.engine_drawer.install_version"), s.busy
					ctaOnClick = func() {
						st.engineDrawerOpen = false
						s.acquireManagedEngine(family, rel, build)
					}
				}
			case build.CanDirectDownloadOn(hostPlatform):
				hasCTA = true
				ctaAriaLabel = installAria
				if s.isEngineSourceDownloading(build.PrimaryURL()) {
					ctaLabel, ctaDisabled = tr(c, "downloads.action.downloading"), true
				} else if releaseInstalled {
					ctaVariant, ctaLabel, ctaDisabled = components.ButtonSecondary, tr(c, "downloads.starter.cta.ready"), true
				} else {
					ctaLabel, ctaDisabled = tr(c, "downloads.engine_drawer.install_version"), s.busy
					ctaOnClick = func() {
						s.acquireEngine(build.PrimaryURL(), "")
					}
				}
			case build.PrimaryURL() != "":
				hasCTA = true
				ctaVariant = components.ButtonOutline
				ctaLabel = tr(c, "downloads.action.open_download_page")
				ctaAriaLabel = trf(c, "downloads.action.open_download_page_label", "id", family.ID)
				ctaOnClick = func() {
					s.openDownloadURL(c, family.Name, build.PrimaryURL())
				}
			}
			if hasCTA {
				btn := morphingLabelButton(c, "engine-drawer-primary-cta", ctaVariant, sizeMD, ctaLabel).Disabled(ctaDisabled)
				if ctaAriaLabel != "" {
					btn.Label(ctaAriaLabel)
				}
				if ctaOnClick != nil && btn.Clicked() {
					ctaOnClick()
				}
			}
		})
	})
}

func engineChannelMix(releases []core.EngineRelease) (hasStable, hasNonStable bool) {
	for _, rel := range releases {
		if rel.Channel == core.ReleaseStable || rel.Channel == core.ReleaseLatest {
			hasStable = true
		} else {
			hasNonStable = true
		}
	}
	return hasStable, hasNonStable
}

func filterEngineReleases(releases []core.EngineRelease, stableOnly bool) []core.EngineRelease {
	if !stableOnly {
		return releases
	}
	var out []core.EngineRelease
	for _, rel := range releases {
		if rel.Channel == core.ReleaseStable || rel.Channel == core.ReleaseLatest {
			out = append(out, rel)
		}
	}
	if len(out) == 0 {
		return releases
	}
	return out
}

func resolveEngineRelease(wantID string, releases []core.EngineRelease) core.EngineRelease {
	for _, rel := range releases {
		if rel.ID == wantID {
			return rel
		}
	}
	return releases[0]
}
