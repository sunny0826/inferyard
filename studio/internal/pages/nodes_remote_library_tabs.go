package pages

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
)

func remoteModelInstalled(assets inferyard.AssetScan, title string) bool {
	normalize := func(value string) string {
		value = strings.ToLower(strings.TrimSpace(value))
		return strings.TrimSuffix(strings.TrimSuffix(value, " (gguf)"), ".gguf")
	}
	want := normalize(title)
	for _, model := range assets.Models {
		if model.Available && (normalize(model.Name) == want || normalize(remotePathBase(model.Path)) == want) {
			return true
		}
	}
	return false
}

func remoteDownloadInFlight(node core.NodeSnapshot, title, sourceURL string) bool {
	wantURL := strings.TrimSpace(sourceURL)
	for _, task := range node.Downloads {
		if terminal(task.State) {
			continue
		}
		if wantURL != "" && strings.TrimSpace(task.SourceURL) != "" {
			if strings.EqualFold(strings.TrimSpace(task.SourceURL), wantURL) {
				return true
			}
			continue
		}
		if strings.EqualFold(task.Title, title) {
			return true
		}
	}
	return false
}

func remotePathBase(value string) string { return path.Base(strings.ReplaceAll(value, `\`, "/")) }

func (s *viewState) renderRemoteStorageSummary(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan) {
	t := tokens(c)
	hwSnapshot, _ := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot)
	hw := nodeHardware(hwSnapshot)
	missing := tr(c, "common.unknown")
	root, used, free := nodeModelRoot(node, assets), missing, missing
	if root == "" {
		root = missing
	}
	if assets.TotalModelBytes != nil {
		used = formatDownloadBytes(*assets.TotalModelBytes)
	} else if assets.Definition != "" {
		var total int64
		known := true
		for _, model := range assets.Models {
			if model.SizeBytes == nil {
				known = false
				break
			}
			total += *model.SizeBytes
		}
		if known {
			used = formatDownloadBytes(total)
		}
	}
	if capacity := nodeDiskFree(node, assets, hw); capacity != nil {
		free = formatDownloadBytes(*capacity)
	}
	applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Hairline).Padding(t.Density.Row, t.Density.Stack), materialSunken).Radius(t.Radius.Control).Children(func() {
		ui.Text(c, trf(c, "nodes.lib.storage_line", "root", root, "used", used, "free", free)).
			FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		collapseReveal(c, "remote-extra-roots-"+node.Record.NodeID, len(node.Record.ExtraModelsRoots) > 0, t.Density.Hairline, func() {
			tertiaryCaption(c, tr(c, "nodes.lib.extra_roots_label"))
			for _, extra := range node.Record.ExtraModelsRoots {
				studioTooltipGroup(c, ui.Row(c.Key("extra-root-"+extra)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row), func() {
					extraEl := ui.Text(c, extra).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
					studioTooltipIfTruncated(c, extraEl, extra, extra, t.Type.Caption, false)
					label := tr(c, "nodes.lib.remove_dir")
					outlineIconButton(c, remixicon.X, label).Label(label + " · " + extra).
						Disabled(!node.Online || s.busy).OnClick(func() { s.changeNodeModelRoot(node, extra, true) })
				})
			}
		})
	})
}

func (s *viewState) renderRemoteModelsCatalog(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan) {
	t := tokens(c)
	nodeID := node.Record.NodeID
	name := s.nodeName(c, node)
	platform := nodeTargetPlatform(node)
	hwSnapshot, _ := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot)
	hw := nodeHardware(hwSnapshot)
	supported, otherPlatform := splitCatalogModelsByPlatform(platform, true)

	s.renderCatalogModelsBrowser(c, catalogModelsBrowserSpec{
		keyPrefix:       "remote-catalog-models",
		resultsKey:      "remote-catalog-models-results-" + nodeID,
		headingText:     trf(c, "nodes.lib.catalog_models_title", "node", name),
		supported:       supported,
		otherPlatform:   otherPlatform,
		source:          &s.nodes.remoteModelSource,
		renderCard:      func(e core.CatalogEntry) { s.remoteCatalogModelCard(c, node, assets, hw, e) },
		renderOtherCard: func(e core.CatalogEntry) { s.remoteOtherPlatformModelCard(c, e) },
	})

	componentFoldKeyed(c, "remote-custom-model-url-"+nodeID, trf(c, "nodes.lib.custom_url_fold", "node", name), func() {
		trimmed := strings.TrimSpace(s.nodes.remoteCustomURL)
		req, valid := remoteCustomModelRequest(trimmed, s.nodes.remoteModelSource)
		validation := ""
		if trimmed != "" && !valid {
			validation = tr(c, "nodes.lib.model_url_invalid")
		}
		canSubmitCustom := node.Online && !s.busy && valid && !remoteDownloadInFlight(node, req.Title, req.SourceURL)
		submitRemoteCustom := func() {
			if !canSubmitCustom {
				return
			}
			s.requestNodeDownload(node, req, func() {
				if s.nodes.remoteCustomURL == trimmed {
					s.nodes.remoteCustomURL = ""
				}
			})
		}
		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			monoFieldWithSubmit(c, tr(c, "nodes.lib.custom_url_label"), "", "", validation, &s.nodes.remoteCustomURL, submitRemoteCustom)
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				if primaryButton(c, trf(c, "nodes.lib.custom_url_submit", "node", name)).Disabled(!canSubmitCustom).Clicked() {
					submitRemoteCustom()
				}
			})
		})
	})
}

func (s *viewState) renderRemoteEnginesCatalog(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan) {
	t := tokens(c)
	platform := nodeTargetPlatform(node)
	families := s.remoteEngineFamilies(node)
	applyMaterial(c, ui.Column(c.Key("remote-catalog-engines")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		heading(c, trf(c, "nodes.lib.catalog_engines_title", "platform", core.PlatformLabel(platform)), 2)
		if len(families) == 0 {
			secondaryCaption(c, tr(c, "nodes.remote.library_empty"))
			return
		}
		ui.Column(c).FillWidth().Children(func() {
			for _, family := range families {
				cardDivider(c)
				s.renderRemoteCatalogEngineRow(c, node, assets, family)
			}
		})
	})
}

func (s *viewState) renderRemoteCatalogEngineRow(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan, family core.EngineFamilyCatalog) {
	t := tokens(c)
	st := s.remoteEngineUI()
	platform := nodeTargetPlatform(node)
	release := resolveEngineReleaseForInstall(st.selectedRelease[family.ID], family.Releases, platform)
	build := pickEngineBuildForPlatformPref(st, family.ID, release, platform, nodePrefersCUDA(node))
	req, targetName, isUpgrade := remoteEngineRequestForTarget(node, family, release, build, false, "")
	installed := remoteEngineInstalled(assets, family.ID)
	exactInstalled := remoteEngineExactBuildInstalled(node, family, release, build)
	showInstalled := exactInstalled || (installed && !isUpgrade && len(release.BuildsForPlatform(platform)) <= 1)
	installable := remoteEngineBuildInstallable(build, platform)
	downloading := remoteDownloadInFlight(node, req.Title, req.SourceURL)

	s.renderCatalogEngineRow(c, "remote-cat-eng-"+family.ID, s.nodes.remoteEngineDetails == family.ID, true, family, build.Variant,
		func() {
			switch {
			case downloading:
				inlineBadge(c, tr(c, "downloads.badge.installing"), stateActive, badgeOptions{Style: badgeSoft, Size: sizeSM})
			case showInstalled:
				inlineBadge(c, tr(c, "downloads.badge.installed"), stateSuccess, badgeOptions{Style: badgeSoft, Size: sizeSM})
			case !installable:
				inlineBadge(c, remoteNonInstallableBadge(c, build.AcquireMode), stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
			}
		},
		func() {
			ui.Text(c, joinParts([]string{core.DistributionLabel(release.Distribution), release.Version, core.PlatformLabel(build.Platform), build.Variant})).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		},
		func() {
			outlineIconButton(c, remixicon.Info, trf(c, "downloads.engines.versions_urls_label", "id", family.ID)).
				OnClick(func() {
					s.nodes.remoteEngineDetails = family.ID
					s.nodes.remoteEngineUpgradeExplicit = false
					s.nodes.remoteEngineUpgradePath = ""
					st.selectedRelease[family.ID], st.selectedBuild[family.ID] = release.ID, build.ID
				})
			if installable {
				label := remoteEngineActionLabel(c, isUpgrade)
				primaryIconButton(c, remixicon.Download, label).Label(label + " · " + family.Name).
					Disabled(!node.Online || s.busy || downloading || exactInstalled).
					OnClick(func() { s.requestNodeDownloadWithTarget(node, req, targetName, nil) })
			}
		},
	)
}

func (s *viewState) remoteEngineFamilies(node core.NodeSnapshot) []core.EngineFamilyCatalog {
	platform := nodeTargetPlatform(node)
	if platform == "" {
		return nil
	}
	catalog := s.nodes.catalog
	if catalog == nil {
		catalog = s.engineCatalogRegistry().Families()
	}
	var families []core.EngineFamilyCatalog
	for _, family := range catalog {
		if family.ExternalApp {
			continue
		}
		family.Releases = family.ReleasesForPlatform(platform, false)
		if len(family.Releases) > 0 {
			families = append(families, family)
		}
	}
	return families
}

func remoteEngineInstalled(scan inferyard.AssetScan, family string) bool {
	alias := family
	if family == "llama-cpp" {
		alias = "llama-server"
	}
	for _, engine := range scan.Engines {
		location := strings.ToLower(engine.Path)
		if strings.Contains(location, family) || strings.Contains(location, alias) {
			return true
		}
	}
	return false
}

func remoteEngineBuildInstallable(build core.EnginePlatformBuild, platform string) bool {
	return build.CanDirectDownloadOn(platform) || build.CanManagedVenvInstallOn(platform)
}

func remoteEngineActionLabel(c *ui.Context, installed bool) string {
	if installed {
		return tr(c, "nodes.lib.upgrade_engine")
	}
	return tr(c, "nodes.remote.install_engine")
}

func remoteModelFitBadge(c *ui.Context, hw deviceObject, bytes int64) (string, stateKind) {
	capacity := func(value any) int64 {
		number, _ := value.(json.Number)
		size, _ := number.Int64()
		return max(0, size)
	}
	var vram int64
	for _, device := range hw.object("gpu").list("devices") {
		gpu := deviceItem(device)
		size := capacity(gpu["memory_total_bytes"])
		if size == 0 {
			size = capacity(gpu["memory_total_mib"]) << 20
		}
		vram += size
	}
	ram := capacity(hw["memory_total_bytes"])
	if hw.flag("apple_silicon") && vram == 0 && len(hw.object("gpu").list("devices")) > 0 {
		vram = ram
	}
	if bytes <= 0 || (vram == 0 && ram == 0) {
		return "", stateNeutral
	}
	estimate := int64(float64(bytes) * 1.15)
	switch {
	case estimate <= int64(float64(vram)*0.88):
		return tr(c, "nodes.lib.fit.vram"), stateSuccess
	case estimate <= vram:
		return tr(c, "nodes.lib.fit.tight"), stateWarning
	case estimate <= ram:
		return tr(c, "nodes.lib.fit.hybrid"), stateInfo
	case ram == 0:
		return "", stateNeutral
	default:
		return tr(c, "nodes.lib.fit.oom"), stateDanger
	}
}
