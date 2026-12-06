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
	family, ok := s.engineCatalogRegistry().FamilyByID(st.engineDrawerFamilyID)
	if !st.engineDrawerOpen || !ok || len(family.Releases) == 0 {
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
		drawerScrollScaffold(c, "downloads-engine-drawer-scroll", func() {
			if family.Description != "" {
				prettyText(c, family.Description).FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)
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
			prettyText(c, trf(c, "downloads.platform.supported_line", "platforms", enginePlatformSummary(rel))).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			s.engineDrawerConfigSection(c, st, family, releases, rel, platforms, activePlatform, builds, build, hostPlatform, hasStable && hasNonStable)
			s.engineDrawerArtifactsSection(c, build)
			s.engineDrawerInstructionsBlock(c, strings.TrimSpace(build.Note), strings.TrimSpace(build.InstallCommand))
		}, nil)
		s.engineDrawerFooter(c, st, family, rel, build, hostPlatform)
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
			components.Switch(c, &st.drawerStableOnly, tr(c, "downloads.engine_drawer.stable_only"))
			if st.drawerStableOnly != prev {
				nextRel := resolveEngineRelease(st.selectedRelease[family.ID], filterEngineReleases(family.Releases, st.drawerStableOnly))
				if nextRel.ID != st.selectedRelease[family.ID] {
					st.selectedRelease[family.ID], st.selectedBuild[family.ID] = nextRel.ID, ""
				}
			}
		})
		collapseReveal(c, "engine-drawer-ver-field-"+family.ID, len(releases) > 1, 0, func() {
			opts := make([]components.NativeSelectOption[string], len(releases))
			for i, cand := range releases {
				opts[i] = components.NativeSelectOption[string]{Value: cand.ID, Label: engineReleaseOptionLabel(cand)}
			}
			chosenID := rel.ID
			studioSelectField(c, "downloads-drawer-ver-"+family.ID, tr(c, "downloads.engine_drawer.select_version"), "", &chosenID, opts, false)
			if chosenID != rel.ID {
				st.selectedRelease[family.ID], st.selectedBuild[family.ID] = chosenID, ""
			}
		})
		collapseReveal(c, "engine-drawer-plat-field-"+family.ID, len(platforms) > 1, 0, func() {
			opts := make([]richSelectOption[string], len(platforms))
			for i, plat := range platforms {
				p := plat
				opts[i] = richSelectOption[string]{
					Value: p,
					Label: core.PlatformLabel(p),
					Leading: func() {
						renderBrandOSIcon(c, p, 14, t.Color.FgPrimary)
					},
				}
			}
			chosenPlat := activePlatform
			richSelectField(c, "downloads-drawer-plat-"+family.ID, tr(c, "downloads.engine_drawer.select_platform"), "", &chosenPlat, opts)
			if chosenPlat != activePlatform {
				st.selectedPlatform[family.ID], st.selectedBuild[family.ID] = chosenPlat, ""
			}
		})
		collapseReveal(c, "engine-drawer-variant-ctrl-"+family.ID, len(builds) > 1, 0, func() {
			opts := make([]components.NativeSelectOption[string], len(builds))
			for i, cand := range builds {
				label := cand.Variant
				if label == "" {
					label = cand.ID
				} else if core.ComputeBackendClass(label) == "gpu" && !strings.Contains(strings.ToLower(label), "gpu") {
					label = "GPU · " + label
				}
				opts[i] = components.NativeSelectOption[string]{Value: cand.ID, Label: label}
			}
			chosenBuild := build.ID
			studioSelectField(c, "downloads-drawer-variant-"+family.ID, tr(c, "downloads.engine_drawer.select_variant"), "", &chosenBuild, opts, false)
			if chosenBuild != build.ID {
				st.selectedBuild[family.ID] = chosenBuild
			}
		})

		keyValueRow(c, tr(c, "downloads.engine_drawer.field.channel"), core.ChannelLabel(rel.Channel), false)
		keyValueRow(c, tr(c, "downloads.engine_drawer.field.distribution"), core.DistributionLabel(rel.Distribution), false)
		keyValueRowWithIcon(c, tr(c, "downloads.engine_drawer.field.platform"), core.PlatformLabel(build.Platform), false, func() {
			renderBrandOSIcon(c, build.Platform, 14, t.Color.FgPrimary)
		})
		collapseReveal(c, "engine-drawer-kv-variant-"+family.ID, build.Variant != "", 0, func() {
			if svg, _ := resolveBrandBackendIcon(build.Variant); svg != nil {
				keyValueRowWithIcon(c, tr(c, "downloads.engine_drawer.field.variant"), build.Variant, false, func() {
					renderBrandBackendIcon(c, build.Variant, 14, t.Color.FgPrimary)
				})
			} else {
				keyValueRow(c, tr(c, "downloads.engine_drawer.field.variant"), build.Variant, false)
			}
		})
		keyValueRow(c, tr(c, "downloads.engine_drawer.field.acquire_mode"), core.AcquireModeLabel(build.AcquireMode), false)
		total := build.TotalBytes()
		collapseReveal(c, "engine-drawer-kv-size-"+family.ID, total > 0, 0, func() {
			keyValueRow(c, tr(c, "downloads.engine_drawer.field.total_size"), catalogHumanSize(total), true)
		})
		compactNoticeReveal(c, "engine-drawer-platform-mismatch-"+family.ID, build.Platform != "any" && build.Platform != hostPlatform, 0, stateWarning, trf(c, "downloads.engine_drawer.platform_mismatch", "platform", core.PlatformLabel(hostPlatform)))
	})
}

func (s *viewState) engineDrawerArtifactsSection(c *ui.Context, build core.EnginePlatformBuild) {
	t := tokens(c)
	sectionTitle := tr(c, "downloads.engine_drawer.section.files")
	if len(build.Artifacts) == 1 && build.Artifacts[0].Role == "release_page" {
		sectionTitle = tr(c, "downloads.engine_drawer.section.urls")
	}
	ui.Column(c.Key("engine-drawer-artifacts")).FillWidth().Gap(t.Density.Row).Transition(sizeHeightTransition(c)).Children(func() {
		heading(c, sectionTitle, 3)
		for i, art := range build.Artifacts {
			index, artifact := i, art
			title := artifact.Label
			if title == "" {
				title = artifact.Filename
			}
			applyMaterial(c, ui.Column(c.Key(fmt.Sprintf("downloads-art-%s-%d", build.ID, index))).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					balancedText(c, title).Bold()
					if artifact.Bytes > 0 {
						badge(c, catalogHumanSize(artifact.Bytes), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
					}
				})
				ui.Text(c, artifact.URL).Selectable().FontSize(t.Type.Caption)
				if artifact.Role != "release_page" {
					shaLine, hasSHA := tr(c, "downloads.engine_drawer.sha256_missing"), false
					if sha := strings.TrimSpace(artifact.SHA256); sha != "" {
						shaLine, hasSHA = trf(c, "downloads.engine_drawer.sha256_value", "sha256", sha), true
					}
					shaEl := ui.Text(c, shaLine).Selectable().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					if hasSHA {
						shaEl.FontFeatures("tnum")
					}
				}
				studioTooltipGroup(c, ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
					indexStr := strconv.Itoa(index)
					outlineIconButton(c, remixicon.Copy, tr(c, "common.copy_url")).Label(trf(c, "downloads.engine_drawer.copy_url_label", "buildId", build.ID, "index", indexStr)).OnClick(func() {
						s.copyDownloadText(c, tr(c, "downloads.engine_drawer.section.urls"), artifact.URL)
					})
					if sha := strings.TrimSpace(artifact.SHA256); sha != "" {
						outlineIconButton(c, remixicon.Copy, tr(c, "downloads.action.copy_sha256")).Label(trf(c, "downloads.engine_drawer.copy_sha256_label", "buildId", build.ID, "index", indexStr)).OnClick(func() {
							s.copyDownloadText(c, "SHA-256", sha)
						})
					}
					outlineIconButton(c, remixicon.ExternalLink, tr(c, "downloads.engine_drawer.btn.open_link")).Label(trf(c, "downloads.engine_drawer.open_link_label", "buildId", build.ID, "index", indexStr)).OnClick(func() {
						s.openDownloadURL(c, title, artifact.URL)
					})
				})
			})
		}
	})
}

func (s *viewState) engineDrawerInstructionsBlock(c *ui.Context, note, cmd string) {
	t := tokens(c)
	collapseReveal(c, "engine-drawer-instructions", note != "" || cmd != "", t.Density.Row, func() {
		heading(c, tr(c, "downloads.engine_drawer.section.instructions"), 3)
		if note != "" {
			prettyText(c, note).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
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
}

func (s *viewState) engineDrawerFooter(
	c *ui.Context,
	st *downloadsUIState,
	family core.EngineFamilyCatalog,
	rel core.EngineRelease,
	build core.EnginePlatformBuild,
	hostPlatform string,
) {
	t := tokens(c)
	ui.Column(c.Key("downloads-engine-drawer-footer")).FillWidth().Shrink(0).Gap(t.Density.Row).Children(func() {
		cardDivider(c)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				if family.SupportsWizard {
					outlineButton(c, tr(c, "common.action.register_local_engine")).Label(trf(c, "downloads.engine_drawer.register_local_label", "id", family.ID)).OnClick(func() {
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
			ctaVariant, ctaLabel, ctaAriaLabel, ctaDisabled := components.ButtonPrimary, "", "", false
			var ctaOnClick func()
			installAria := trf(c, "downloads.engine_drawer.install_version_label", "id", family.ID)
			setInstallCTA := func(active bool, activeKey string, onInstall func()) {
				ctaAriaLabel = installAria
				switch {
				case active:
					ctaLabel, ctaDisabled = tr(c, activeKey), true
				case releaseInstalled:
					ctaVariant, ctaLabel, ctaDisabled = components.ButtonSecondary, tr(c, "downloads.starter.cta.ready"), true
				default:
					ctaLabel, ctaDisabled, ctaOnClick = tr(c, "downloads.engine_drawer.install_version"), s.busy, onInstall
				}
			}
			switch {
			case build.AcquireMode == core.EngineAcquireManagedSetup && (build.Platform == hostPlatform || build.Platform == "any"):
				setInstallCTA(s.downloadActive("polystrata") || s.downloadActive(core.ManagedStrataInstallMode), "downloads.action.installing", func() {
					st.engineDrawerOpen = false
					s.acquireManagedSetupEngine(family, rel, build)
				})
			case build.CanManagedVenvInstallOn(hostPlatform):
				setInstallCTA(s.isEngineFamilyDownloading(family), "downloads.action.installing", func() {
					st.engineDrawerOpen = false
					s.acquireManagedEngine(family, rel, build)
				})
			case build.CanDirectDownloadOn(hostPlatform):
				setInstallCTA(s.isEngineSourceDownloading(build.PrimaryURL()), "downloads.action.downloading", func() {
					s.acquireEngine(build.PrimaryURL(), "")
				})
			case build.PrimaryURL() != "":
				ctaVariant = components.ButtonOutline
				ctaLabel = tr(c, "downloads.action.open_download_page")
				ctaAriaLabel = trf(c, "downloads.action.open_download_page_label", "id", family.ID)
				ctaOnClick = func() { s.openDownloadURL(c, family.Name, build.PrimaryURL()) }
			}
			if ctaLabel != "" {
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
