//go:build ui_debug && !release

package pages

import (
	"fmt"
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/l10n"
)

func (p *previewSession) isRemoteTitleInstalled(assets *previewRemoteNodeAssets, title string) bool {
	norm := strings.ToLower(strings.TrimSpace(title))
	for _, m := range assets.Models {
		mn := strings.ToLower(strings.TrimSuffix(m.Name, ".gguf"))
		if mn == norm || strings.Contains(mn, norm) || strings.Contains(norm, mn) {
			return true
		}
	}
	return false
}

func (p *previewSession) isRemoteTitleDownloading(assets *previewRemoteNodeAssets, title string) bool {
	norm := strings.ToLower(strings.TrimSpace(title))
	for _, dl := range assets.Downloads {
		if dl.State == "downloading" && strings.ToLower(dl.Title) == norm {
			return true
		}
	}
	return false
}

func (p *previewSession) startRemoteDownload(nodeID, title, kind, format, source string, totalBytes int64) {
	node, ok := p.findPreviewNode(nodeID)
	if !ok || !node.Online {
		return
	}
	assets := p.ensureRemoteAssets(node)
	p.nodeUX.nextTaskSeq++
	taskID := fmt.Sprintf("remote-dl-%d", p.nodeUX.nextTaskSeq)
	state := "downloading"
	if p.takeFailure() {
		state = "failed"
	}
	task := previewRemoteDownloadTask{
		ID:              taskID,
		Title:           title,
		Kind:            kind,
		Format:          format,
		Source:          source,
		State:           state,
		DownloadedBytes: 0,
		TotalBytes:      max(128<<20, totalBytes),
		RateBytesPerSec: 72.5 * 1048576,
	}
	assets.Downloads = append([]previewRemoteDownloadTask{task}, assets.Downloads...)
	if state == "downloading" {
		p.state.enqueueStatusToast(l10n.TRf("preview.nodes.lib.toast.dl_started", "node", nodeDisplayName(node), "name", title))
		p.scheduleRemoteDownloadTick(nodeID, taskID)
	}
}

func (p *previewSession) cancelRemoteDownload(nodeID, taskID string) {
	assets := p.nodeUX.assets[nodeID]
	if assets == nil {
		return
	}
	kept := assets.Downloads[:0]
	for _, dl := range assets.Downloads {
		if dl.ID != taskID {
			kept = append(kept, dl)
		}
	}
	assets.Downloads = kept
	if node, ok := p.findPreviewNode(nodeID); ok {
		p.state.enqueueStatusToast(l10n.TRf("preview.nodes.lib.toast.dl_cancelled", "node", nodeDisplayName(node)))
	}
}

func (p *previewSession) retryRemoteDownload(nodeID, taskID string) {
	assets := p.nodeUX.assets[nodeID]
	if assets == nil {
		return
	}
	for i := range assets.Downloads {
		if assets.Downloads[i].ID == taskID {
			assets.Downloads[i].State = "downloading"
			p.scheduleRemoteDownloadTick(nodeID, taskID)
			return
		}
	}
}

func (p *previewSession) renderRemoteModelsTab(c *ui.Context, node core.NodeSnapshot, assets *previewRemoteNodeAssets) {
	t := tokens(c)
	s := p.state
	st := s.ensureDownloadsUI()
	nodeID := node.Record.NodeID
	name := p.previewNodeName(c, node)
	platform := nodeTargetPlatform(node)

	var totalUsed int64
	for _, m := range assets.Models {
		if m.SizeBytes != nil {
			totalUsed += *m.SizeBytes
		}
	}

	applyMaterial(c, ui.Column(c.Key("remote-installed-models")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			heading(c, tr(c, "models.section.installed_models"), 2)
			ui.Box(c).Grow(1)
			outlineIconButton(c, reicon.FolderPlus, tr(c, "preview.nodes.lib.add_model_dir")).
				Disabled(!node.Online).
				OnClick(func() { p.openAddRemoteModelDir(nodeID) })
		})

		applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Hairline).Padding(t.Density.Row, t.Density.Stack), materialSunken).Radius(t.Radius.Control).Children(func() {
			ui.Text(c, trf(c, "preview.nodes.lib.storage_line",
				"root", assets.RootPath,
				"used", formatDownloadBytes(totalUsed),
				"free", formatDownloadBytes(assets.DiskFreeBytes),
			)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
			if len(assets.ExtraRoots) > 0 {
				ui.Text(c, trf(c, "preview.nodes.lib.extra_roots", "roots", strings.Join(assets.ExtraRoots, " · "))).
					FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgTertiary)
			}
		})

		if len(assets.Models) == 0 {
			emptyGuideCard(c, emptyGuideOptions{Icon: reicon.Layers, Title: tr(c, "models.empty.no_models"), Surface: emptySunken})
			return
		}
		ui.Column(c).FillWidth().Children(func() {
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			for i, m := range assets.Models {
				if i > 0 {
					ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				}
				idx := i
				model := m
				p.renderRemoteInstalledModelRow(c, node, assets, idx, model)
			}
		})
	})

	var supported []core.CatalogEntry
	for _, entry := range core.Catalog() {
		if entry.Kind == core.CatalogModel && entry.Downloadable() && (entry.Platform == "any" || entry.Platform == platform) {
			supported = append(supported, entry)
		}
	}

	applyMaterial(c, ui.Column(c.Key("remote-catalog-models")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			heading(c, trf(c, "preview.nodes.lib.catalog_models_title", "node", name), 2).Grow(1)
			segmentedControl(c, tr(c, "downloads.models.source_label"), &p.nodeUX.modelSource, []components.NativeSelectOption[string]{
				{Value: "huggingface", Label: "HuggingFace"},
				{Value: "modelscope", Label: "ModelScope"},
			})
		})
		ui.Column(c).FillWidth().Children(func() {
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			for i, entry := range supported {
				if i > 0 {
					ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				}
				p.renderRemoteCatalogModelRow(c, st, node, assets, entry)
			}
		})
	})

	componentFoldKeyed(c, "remote-custom-model-url-"+nodeID, trf(c, "preview.nodes.lib.custom_url_fold", "node", name), func() {
		trimmed := strings.TrimSpace(p.nodeUX.customURL)
		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			field(c, tr(c, "preview.nodes.lib.custom_url_label"), &p.nodeUX.customURL).
				Error(downloadURLError(p.nodeUX.customURL))
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				if primaryButton(c, trf(c, "preview.nodes.lib.custom_url_submit", "node", name)).
					Disabled(!node.Online || trimmed == "" || downloadURLError(trimmed) != "").Clicked() {
					base := path.Base(trimmed)
					if base == "" || base == "." || base == "/" {
						base = "custom-model.gguf"
					}
					p.nodeUX.customURL = ""
					p.startRemoteDownload(nodeID, base, "model", "gguf", p.nodeUX.modelSource, 6<<30)
				}
			})
		})
	})
}

func (p *previewSession) renderRemoteInstalledModelRow(c *ui.Context, node core.NodeSnapshot, assets *previewRemoteNodeAssets, idx int, model core.ModelAsset) {
	t := tokens(c)
	sizeLabel := ""
	if model.SizeBytes != nil && *model.SizeBytes > 0 {
		sizeLabel = formatDownloadBytes(*model.SizeBytes)
	}
	ui.Row(c.Key("remote-inst-model-"+model.Name)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Density.Stack, t.Density.Tight).Children(func() {
		modelIconBox(c, model.Name, 36, t.Radius.Control)
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, model.Name).Bold().FontSize(t.Type.Body).SingleLine()
				inlineBadge(c, core.ModelFormatLabel(model.Format), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
			})
			meta := model.Path
			if sizeLabel != "" {
				meta = sizeLabel + " · " + model.Path
			}
			ui.Text(c, meta).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine().TruncateMiddle()
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
			if outlineIconButton(c, reicon.Play, tr(c, "preview.nodes.lib.serve_on_node")).
				Label(tr(c, "preview.nodes.lib.serve_on_node") + " · " + model.Name).
				Disabled(!node.Online).Clicked() {
				p.state.nodes.serviceModel = model.Path
				if len(assets.Engines) > 0 {
					p.state.nodes.serviceEngine = assets.Engines[0].Path
				}
				p.state.nodes.serviceFormOpen = true
				p.state.selected = "services"
			}
			if dangerIconButton(c, reicon.Trash, tr(c, "preview.nodes.lib.delete_remote_asset")).
				Label(tr(c, "preview.nodes.lib.delete_remote_asset") + " · " + model.Name).
				Disabled(!node.Online).Clicked() {
				if model.SizeBytes != nil {
					assets.DiskFreeBytes += *model.SizeBytes
				}
				assets.Models = append(assets.Models[:idx], assets.Models[idx+1:]...)
				p.state.enqueueStatusToast(l10n.TRf("preview.nodes.lib.toast.asset_deleted", "node", nodeDisplayName(node), "name", model.Name))
			}
		})
	})
}

func (p *previewSession) remoteModelFitBadge(c *ui.Context, assets *previewRemoteNodeAssets, bytes int64) (string, stateKind) {
	if bytes <= 0 || assets.VRAMBytes <= 0 {
		return "", stateNeutral
	}
	est := int64(float64(bytes) * 1.15)
	switch {
	case est <= int64(float64(assets.VRAMBytes)*0.88):
		return tr(c, "preview.nodes.lib.fit.vram"), stateSuccess
	case est <= assets.VRAMBytes:
		return tr(c, "preview.nodes.lib.fit.tight"), stateWarning
	case est <= assets.RAMBytes:
		return tr(c, "preview.nodes.lib.fit.hybrid"), stateInfo
	default:
		return tr(c, "preview.nodes.lib.fit.tight"), stateWarning
	}
}

func (p *previewSession) renderRemoteCatalogModelRow(c *ui.Context, st *downloadsUIState, node core.NodeSnapshot, assets *previewRemoteNodeAssets, entry core.CatalogEntry) {
	t := tokens(c)
	_, activeSourceLabel := modelCatalogSource(entry, p.nodeUX.modelSource)
	title := modelCatalogTitle(entry)
	installed := p.isRemoteTitleInstalled(assets, title)
	downloading := p.isRemoteTitleDownloading(assets, title)
	sizeText := tr(c, "downloads.models.dir_weights")
	if entry.Bytes > 0 {
		sizeText = catalogHumanSize(entry.Bytes)
	}
	fitText, fitKind := p.remoteModelFitBadge(c, assets, entry.Bytes)

	ui.Row(c.Key("remote-cat-model-"+entry.ID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Density.Stack, t.Density.Tight).Children(func() {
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
				OnClick(func() { st.openModelDrawer(entry.ID) })
			dlLabel := tr(c, "preview.nodes.lib.download_to_node")
			primaryIconButton(c, reicon.Download, dlLabel).
				Label(dlLabel + " · " + title).
				Disabled(!node.Online || installed || downloading).
				OnClick(func() {
					sz := entry.Bytes
					if sz <= 0 {
						sz = 4 << 30
					}
					p.startRemoteDownload(node.Record.NodeID, title, "model", modelCatalogFormat(entry), p.nodeUX.modelSource, sz)
				})
		})
	})
}

func (p *previewSession) renderRemoteEnginesTab(c *ui.Context, node core.NodeSnapshot, assets *previewRemoteNodeAssets) {
	t := tokens(c)
	st := p.state.ensureDownloadsUI()
	name := p.previewNodeName(c, node)
	platform := nodeTargetPlatform(node)

	applyMaterial(c, ui.Column(c.Key("remote-installed-engines")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		heading(c, trf(c, "preview.nodes.lib.installed_engines_title", "node", name), 2)
		if len(assets.Engines) == 0 {
			emptyGuideCard(c, emptyGuideOptions{Icon: reicon.Cpu, Title: tr(c, "models.empty.no_engines"), Surface: emptySunken})
			return
		}
		ui.Column(c).FillWidth().Children(func() {
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			for i, eng := range assets.Engines {
				if i > 0 {
					ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				}
				idx := i
				engine := eng
				ui.Row(c.Key("remote-inst-eng-"+engine.Name)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
					Padding(t.Density.Stack, t.Density.Tight).Children(func() {
					engineIconBox(c, engine.Name+" "+engine.Family, 36, t.Radius.Control)
					ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
						ui.Text(c, engine.Name).Bold().FontSize(t.Type.Body).SingleLine()
						ui.Text(c, engine.Path).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine().TruncateMiddle()
					})
					if dangerIconButton(c, reicon.Trash, tr(c, "preview.nodes.lib.delete_remote_asset")).
						Label(tr(c, "preview.nodes.lib.delete_remote_asset") + " · " + engine.Name).
						Disabled(!node.Online).Clicked() {
						assets.Engines = append(assets.Engines[:idx], assets.Engines[idx+1:]...)
						p.state.enqueueStatusToast(l10n.TRf("preview.nodes.lib.toast.asset_deleted", "node", nodeDisplayName(node), "name", engine.Name))
					}
				})
			}
		})
	})

	var compatible []core.EngineFamilyCatalog
	for _, fam := range p.state.engineCatalogRegistry().Families() {
		if !fam.ExternalApp && len(fam.ReleasesForPlatform(platform, false)) > 0 {
			compatible = append(compatible, fam)
		}
	}

	applyMaterial(c, ui.Column(c.Key("remote-catalog-engines")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		heading(c, trf(c, "preview.nodes.lib.catalog_engines_title", "platform", core.PlatformLabel(platform)), 2)
		if len(compatible) == 0 {
			ui.Text(c, tr(c, "nodes.remote.library_empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			return
		}
		ui.Column(c).FillWidth().Children(func() {
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			for i, fam := range compatible {
				if i > 0 {
					ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				}
				rels := fam.ReleasesForPlatform(platform, false)
				rel := resolveEngineReleaseForInstall(st.selectedRelease[fam.ID], rels, platform)
				build := pickEngineBuildForPlatform(st, fam.ID, rel, platform)
				installed := false
				for _, e := range assets.Engines {
					if e.Family == fam.ID {
						installed = true
						break
					}
				}
				title := fam.Name + " · " + rel.Version
				downloading := p.isRemoteTitleDownloading(assets, title)

				ui.Row(c.Key("remote-cat-eng-"+fam.ID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
					Padding(t.Density.Stack, t.Density.Tight).Children(func() {
					engineIconBox(c, fam.Name+" "+fam.ID, 36, t.Radius.Control)
					ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
						ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
							ui.Text(c, fam.Name).Bold().FontSize(t.Type.Body).SingleLine()
							inlineBadge(c, core.ModelFormatLabel(fam.ModelFormat), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
							if installed {
								inlineBadge(c, tr(c, "downloads.badge.installed"), stateSuccess, badgeOptions{Style: badgeSoft, Size: sizeSM})
							} else if downloading {
								inlineBadge(c, tr(c, "downloads.badge.installing"), stateActive, badgeOptions{Style: badgeSoft, Size: sizeSM})
							}
						})
						metaParts := []string{rel.Distribution, rel.Version, core.PlatformLabel(build.Platform)}
						if build.Variant != "" {
							metaParts = append(metaParts, build.Variant)
						}
						ui.Text(c, joinParts(metaParts)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
						if fam.Description != "" {
							ui.Text(c, fam.Description).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
						}
					})
					studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
						outlineIconButton(c, reicon.Info, trf(c, "downloads.engines.versions_urls_label", "id", fam.ID)).
							OnClick(func() { st.openEngineDrawer(fam.ID, rel.ID, build.Platform, build.ID) })
						primaryIconButton(c, reicon.Download, tr(c, "nodes.remote.install_engine")).
							Label(tr(c, "nodes.remote.install_engine") + " · " + fam.Name).
							Disabled(!node.Online || installed || downloading).
							OnClick(func() {
								sz := build.TotalBytes()
								if sz <= 0 {
									sz = 300 << 20
								}
								p.startRemoteDownload(node.Record.NodeID, title, "engine", fam.ID, "github", sz)
							})
					})
				})
			}
		})
	})
}
