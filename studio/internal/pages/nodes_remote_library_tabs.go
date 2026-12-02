package pages

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/inferyard"
)

func remoteModelInstalled(assets inferyard.AssetScan, title string) bool {
	normalize := func(value string) string {
		value = strings.ToLower(strings.TrimSpace(value))
		return strings.TrimSuffix(strings.TrimSuffix(value, " (gguf)"), ".gguf")
	}
	for _, model := range assets.Models {
		if !model.Available {
			continue
		}
		if normalize(model.Name) == normalize(title) || normalize(remotePathBase(model.Path)) == normalize(title) {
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

func remotePathBase(value string) string {
	return path.Base(strings.ReplaceAll(value, `\`, "/"))
}

func (s *viewState) renderRemoteStorageSummary(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan) {
	t := tokens(c)
	hwSnapshot, _ := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot)
	hw := nodeHardware(hwSnapshot)
	missing := tr(c, "device.missing")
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
		if len(node.Record.ExtraModelsRoots) > 0 {
			ui.Text(c, tr(c, "nodes.lib.extra_roots_label")).
				FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
		}
		for _, extra := range node.Record.ExtraModelsRoots {
			studioTooltipGroup(c, ui.Row(c.Key("extra-root-"+extra)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row), func() {
				extraEl := ui.Text(c, extra).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
				studioTooltipIfTruncated(c, extraEl, extra, extra, t.Type.Caption, false)
				label := tr(c, "nodes.lib.remove_dir")
				outlineIconButton(c, reicon.X, label).Label(label + " · " + extra).
					Disabled(!node.Online || s.busy).OnClick(func() { s.changeNodeModelRoot(node, extra, true) })
			})
		}
	})
}

func (s *viewState) renderRemoteModelsCatalog(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan) {
	t := tokens(c)
	nodeID := node.Record.NodeID
	name := s.nodeName(c, node)
	platform := nodeTargetPlatform(node)
	hwSnapshot, _ := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot)
	hw := nodeHardware(hwSnapshot)

	var supported []core.CatalogEntry
	for _, entry := range core.CatalogForPlatform(platform) {
		if entry.Kind == core.CatalogModel && entry.Downloadable() {
			supported = append(supported, entry)
		}
	}

	applyMaterial(c, ui.Column(c.Key("remote-catalog-models")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			heading(c, trf(c, "nodes.lib.catalog_models_title", "node", name), 2).Grow(1)
			remoteModelSourceControl(c, tr(c, "downloads.models.source_label"), &s.nodes.remoteModelSource)
		})
		ui.Column(c).FillWidth().Children(func() {
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			for i, entry := range supported {
				if i > 0 {
					ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				}
				s.renderRemoteCatalogModelRow(c, node, assets, hw, entry)
			}
		})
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
			fieldWithSubmit(c, tr(c, "nodes.lib.custom_url_label"), &s.nodes.remoteCustomURL, submitRemoteCustom).Error(validation)
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				if primaryButton(c, trf(c, "nodes.lib.custom_url_submit", "node", name)).
					Disabled(!canSubmitCustom).Clicked() {
					submitRemoteCustom()
				}
			})
		})
	})
}

func (s *viewState) renderRemoteInstalledModelRow(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan, model core.ModelAsset, pending *pendingAssetDelete) {
	t := tokens(c)
	name := model.Name
	if name == "" {
		name = remotePathBase(model.Path)
	}
	sizeLabel := ""
	if model.SizeBytes != nil && *model.SizeBytes > 0 {
		sizeLabel = formatDownloadBytes(*model.SizeBytes)
	}
	row := ui.Row(c.Key("remote-inst-model-"+model.Path)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Density.Stack, t.Density.Tight).Radius(t.Radius.Control)
	if s.serviceParams.open && s.serviceParams.model == name {
		row.Background(t.Color.AccentSelection)
	}
	row.Children(func() {
		modelIconBox(c, name, 36, t.Radius.Control)
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, name).Bold().FontSize(t.Type.Body).SingleLine()
				inlineBadge(c, core.ModelFormatLabel(model.Format), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
			})
			meta := model.Path
			if sizeLabel != "" {
				meta = sizeLabel + " · " + model.Path
			}
			metaEl := ui.Text(c, meta).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine().TruncateMiddle()
			studioTooltipIfTruncated(c, metaEl, meta, meta, t.Type.Caption, false)
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
			if outlineIconButton(c, reicon.Play, tr(c, "nodes.lib.serve_on_node")).
				Label(tr(c, "nodes.lib.serve_on_node") + " · " + name).
				Disabled(!node.Online || s.busy || !model.Available).Clicked() {
				s.openServiceParamsDrawerForModel(model)
				s.navigateTo("services", "")
			}
			if model.Deletable {
				if dangerIconButton(c, reicon.Trash, tr(c, "nodes.lib.delete_remote_asset")).
					Label(tr(c, "nodes.lib.delete_remote_asset") + " · " + name).
					Disabled(!node.Online || s.busy).Clicked() {
					s.openRemoteDeleteConfirm(pending, node.Record.NodeID, "model", name, model.Path, model.DeletePath, model.SizeBytes)
				}
			}
		})
	})
}

func (s *viewState) renderRemoteCatalogModelRow(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan, hw deviceObject, entry core.CatalogEntry) {
	t := tokens(c)
	activeURL, activeSourceLabel := modelCatalogSource(entry, s.nodes.remoteModelSource)
	title := modelCatalogTitle(entry)
	installed := remoteCatalogModelInstalled(assets, entry)
	downloading := remoteDownloadInFlight(node, title, activeURL)
	sizeText := tr(c, "downloads.models.dir_weights")
	if entry.Bytes > 0 {
		sizeText = catalogHumanSize(entry.Bytes)
	}
	fitText, fitKind := remoteModelFitBadge(c, hw, entry.Bytes)

	row := ui.Row(c.Key("remote-cat-model-"+entry.ID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Density.Stack, t.Density.Tight).Radius(t.Radius.Control)
	if s.nodes.remoteModelDetails == entry.ID {
		row.Background(t.Color.AccentSelection)
	}
	row.Children(func() {
		modelIconBox(c, title+" "+entry.ID+" "+entry.URL, 36, t.Radius.Control)
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, title).Bold().FontSize(t.Type.Body).SingleLine()
				inlineBadge(c, core.ModelFormatLabel(modelCatalogFormat(entry)), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
				if fitText != "" {
					inlineBadge(c, fitText, fitKind, badgeOptions{Style: badgeSoft, Size: sizeSM})
				}
				if installed {
					inlineBadge(c, tr(c, "downloads.metric.downloaded"), stateSuccess, badgeOptions{Style: badgeSoft, Size: sizeSM})
				} else if downloading {
					inlineBadge(c, tr(c, "downloads.stage.downloading"), stateActive, badgeOptions{Style: badgeSoft, Size: sizeSM})
				}
			})
			meta := joinParts([]string{modelCatalogEngineLabel(entry), sizeText, activeSourceLabel})
			ui.Text(c, meta).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
			outlineIconButton(c, reicon.Info, tr(c, "downloads.models.details_urls")).
				Label(trf(c, "downloads.models.details_label", "id", entry.ID)).
				OnClick(func() { s.nodes.remoteModelDetails = entry.ID })
			dlLabel := tr(c, "nodes.lib.download_to_node")
			primaryIconButton(c, reicon.Download, dlLabel).
				Label(dlLabel + " · " + title).
				Disabled(!node.Online || s.busy || installed || downloading).
				OnClick(func() {
					s.requestNodeDownload(node, remoteCatalogModelRequest(entry, s.nodes.remoteModelSource), nil)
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
			ui.Text(c, tr(c, "nodes.remote.library_empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			return
		}
		ui.Column(c).FillWidth().Children(func() {
			for _, family := range families {
				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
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

	row := ui.Row(c.Key("remote-cat-eng-"+family.ID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Density.Stack, t.Density.Tight).Radius(t.Radius.Control)
	if s.nodes.remoteEngineDetails == family.ID {
		row.Background(t.Color.AccentSelection)
	}
	row.Children(func() {
		engineIconBox(c, family.Name+" "+family.ID, 36, t.Radius.Control)
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, family.Name).Bold().FontSize(t.Type.Body).SingleLine()
				computeBackendBadges(c, build.Variant)
				inlineBadge(c, core.ModelFormatLabel(family.ModelFormat), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
				if downloading {
					inlineBadge(c, tr(c, "downloads.badge.installing"), stateActive, badgeOptions{Style: badgeSoft, Size: sizeSM})
				} else if showInstalled {
					inlineBadge(c, tr(c, "downloads.badge.installed"), stateSuccess, badgeOptions{Style: badgeSoft, Size: sizeSM})
				} else if !installable {
					inlineBadge(c, remoteNonInstallableBadge(c, build.AcquireMode), stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
				}
			})
			ui.Text(c, joinParts([]string{core.DistributionLabel(release.Distribution), release.Version, core.PlatformLabel(build.Platform), build.Variant})).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
			if family.Description != "" {
				ui.Text(c, family.Description).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			}
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
			outlineIconButton(c, reicon.Info, trf(c, "downloads.engines.versions_urls_label", "id", family.ID)).
				OnClick(func() {
					s.nodes.remoteEngineDetails = family.ID
					s.nodes.remoteEngineUpgradeExplicit = false
					s.nodes.remoteEngineUpgradePath = ""
					st.selectedRelease[family.ID], st.selectedBuild[family.ID] = release.ID, build.ID
				})
			if installable {
				label := remoteEngineActionLabel(c, isUpgrade)
				primaryIconButton(c, reicon.Download, label).Label(label + " · " + family.Name).
					Disabled(!node.Online || s.busy || downloading || exactInstalled).
					OnClick(func() { s.requestNodeDownloadWithTarget(node, req, targetName, nil) })
			}
		})
	})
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

func remoteEngineName(engine inferyard.ScannedEngine) string {
	name := remotePathBase(engine.Path)
	parent := path.Base(path.Dir(strings.ReplaceAll(engine.Path, `\`, "/")))
	if strings.EqualFold(name, "installation.json") && parent != "." && parent != "/" && parent != "engines" {
		return parent
	}
	if parent != "." && parent != "bin" && parent != "engines" {
		return parent + " · " + name
	}
	return name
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
