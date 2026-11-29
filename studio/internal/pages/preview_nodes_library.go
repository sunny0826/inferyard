//go:build ui_debug && !release

package pages

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/l10n"
)

func (p *previewSession) renderRemoteLibrary(c *ui.Context) {
	s := p.state
	t := tokens(c)
	node, ok := p.findPreviewNode(s.activeNode().Record.NodeID)
	if !ok {
		node = s.activeNode()
	}
	nodeID := node.Record.NodeID
	name := p.previewNodeName(c, node)
	assets := p.ensureRemoteAssets(node)
	checking := p.previewNodeChecking(nodeID)
	statusText, statusKind := p.previewNodeStatusBadge(c, node)

	rec, _ := core.ParseStarterRecommendation(node.DeviceSnapshot.Snapshot)
	recOpts := starterOptions(rec)

	ui.Column(c.Key("preview-remote-library-"+nodeID)).FillWidth().Gap(t.Density.Section).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			s.header(c, tr(c, "library.page.title"))
			inlineBadge(c, name, stateNeutral, badgeOptions{Size: sizeSM})
			inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
			ui.Box(c).Grow(1)
			refreshIconButton(c, tr(c, "preview.nodes.lib.rescan"), checking).
				Disabled(checking).
				OnClick(func() {
					p.checkPreviewNode(nodeID)
					if node.Online {
						s.enqueueStatusToast(l10n.TRf("preview.nodes.lib.toast.rescanned", "node", nodeDisplayName(node)))
					}
				})
			outlineIconButton(c, reicon.Eye, tr(c, "preview.nodes.action.config")).
				OnClick(func() { p.openPreviewNodeConfig(nodeID) })
		})

		if !node.Online {
			scale := stateScale(c, stateWarning)
			applyNeutralNoticeStrip(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), scale, false).Children(func() {
				components.Icon(c, reicon.Clock).Size(15, 15).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
				ui.Text(c, tr(c, "preview.nodes.lib.offline_strip")).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(200)
				refreshIconButton(c, tr(c, "preview.nodes.action.check"), checking).
					Disabled(checking).OnClick(func() { p.checkPreviewNode(nodeID) })
			})
		}

		p.renderRemoteHardwareCard(c, node, assets)

		if len(assets.Downloads) > 0 {
			p.renderRemoteDownloadsCard(c, node, assets)
		}

		p.renderRemoteLibraryTabs(c, len(recOpts), len(assets.Models), len(assets.Engines))

		switch p.nodeUX.remoteTab {
		case libraryTabModels:
			p.renderRemoteModelsTab(c, node, assets)
		case libraryTabEngines:
			p.renderRemoteEnginesTab(c, node, assets)
		default:
			p.renderRemoteRecommendedTab(c, node, assets, rec, recOpts)
		}
	})

	s.downloadsModelDrawer(c)
	s.downloadsEngineDrawer(c)
}

func (p *previewSession) renderRemoteHardwareCard(c *ui.Context, node core.NodeSnapshot, assets *previewRemoteNodeAssets) {
	t := tokens(c)
	snapshot, parseErr := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot)
	hw := extractPreviewHardware(snapshot)
	var parts []string
	if summary := p.previewNodeHardwareLabel(c, node); summary != "" {
		parts = append(parts, summary)
	}
	if assets.DiskFreeBytes > 0 {
		parts = append(parts, trf(c, "preview.nodes.lib.hw_disk_free", "disk", formatDownloadBytes(assets.DiskFreeBytes)))
	}
	headerLine := strings.Join(parts, " · ")
	if headerLine == "" {
		headerLine = p.previewNodeName(c, node)
	}

	readyBadgeText := tr(c, "library.hw.ready")
	readyBadgeKind := stateSuccess
	if !node.Online {
		readyBadgeText = tr(c, "preview.nodes.lib.hw_cached")
		readyBadgeKind = stateNeutral
	} else if len(assets.Models) == 0 || len(assets.Engines) == 0 {
		readyBadgeText = tr(c, "library.hw.missing")
		readyBadgeKind = stateWarning
	}

	applyMaterial(c, ui.Column(c.Key("remote-hw-card")).FillWidth().Padding(t.Card.Padding).Gap(t.Density.Row), materialCard).Radius(t.Radius.Surface).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			components.Icon(c, reicon.Cpu).Size(16, 16).Shrink(0).TextColor(stateColor(c, stateActive)).Role(ui.RoleNone)
			ui.Text(c, headerLine).Bold().FontSize(t.Type.Body).FontFeatures("tnum").MinWidth(0).SingleLine()
			inlineBadge(c, readyBadgeText, readyBadgeKind, badgeOptions{Size: sizeSM})
			ui.Box(c).Grow(1)
			btnLabel := tr(c, "preview.nodes.lib.hw_expand")
			btnIcon := reicon.ChevronDown
			if p.nodeUX.hwExpanded {
				btnLabel = tr(c, "preview.nodes.lib.hw_collapse")
				btnIcon = reicon.ChevronUp
			}
			if outlineIconButton(c, btnIcon, btnLabel).Clicked() {
				p.nodeUX.hwExpanded = !p.nodeUX.hwExpanded
			}
		})
		if p.nodeUX.hwExpanded && len(hw) > 0 && parseErr == nil {
			applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
				deviceHardwareRows(c, hw)
			})
		}
	})
}

func (p *previewSession) renderRemoteDownloadsCard(c *ui.Context, node core.NodeSnapshot, assets *previewRemoteNodeAssets) {
	t := tokens(c)
	nodeID := node.Record.NodeID
	name := p.previewNodeName(c, node)
	card(c, trf(c, "preview.nodes.lib.dl_section", "node", name), func() {
		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			for i := range assets.Downloads {
				dl := assets.Downloads[i]
				ratio := 0.0
				if dl.TotalBytes > 0 {
					ratio = min(1.0, max(0.0, float64(dl.DownloadedBytes)/float64(dl.TotalBytes)))
				}
				srcLabel := "ModelScope"
				if dl.Source == core.DownloadSourceHuggingFace {
					srcLabel = "HuggingFace"
				} else if dl.Source == "github" {
					srcLabel = "GitHub"
				}
				applyMaterial(c, ui.Column(c.Key("remote-dl-row-"+dl.ID)).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Stack), materialSunken).Radius(t.Radius.Control).Children(func() {
					ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						ui.Text(c, dl.Title).Bold().FontSize(t.Type.Body).MinWidth(0).SingleLine()
						inlineBadge(c, srcLabel, stateNeutral, badgeOptions{Size: sizeSM})
						inlineBadge(c, tr(c, "preview.nodes.lib.dl_direct_badge"), stateInfo, badgeOptions{Size: sizeSM})
						if dl.State == "failed" {
							inlineBadge(c, tr(c, "common.state.failed"), stateDanger, badgeOptions{Size: sizeSM})
						}
						ui.Box(c).Grow(1)
						progressText := fmt.Sprintf("%s / %s", formatDownloadBytes(dl.DownloadedBytes), formatDownloadBytes(dl.TotalBytes))
						if dl.State == "downloading" && dl.RateBytesPerSec > 0 {
							progressText += " · " + formatRate(dl.RateBytesPerSec)
						}
						ui.Text(c, progressText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
						studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
							if dl.State == "failed" {
								if outlineIconButton(c, reicon.RefreshCw, tr(c, "preview.nodes.lib.dl_retry")).Clicked() {
									p.retryRemoteDownload(nodeID, dl.ID)
								}
							}
							if dangerIconButton(c, reicon.X, tr(c, "preview.nodes.lib.dl_cancel")).Clicked() {
								p.cancelRemoteDownload(nodeID, dl.ID)
							}
						})
					})
					progressBar(c, ratio, dl.Title)
				})
			}
		})
	})
}

func (p *previewSession) renderRemoteLibraryTabs(c *ui.Context, recCount, modelCount, engineCount int) {
	t := tokens(c)
	tabs := []struct {
		idx   int
		label string
		count int
		icon  func() *ui.SVG
	}{
		{libraryTabRecommended, tr(c, "library.tab.recommended"), recCount, reicon.Star},
		{libraryTabModels, tr(c, "library.tab.models"), modelCount, reicon.Box},
		{libraryTabEngines, tr(c, "library.tab.engines"), engineCount, reicon.Cpu},
	}
	tabPos := 0
	for i, tab := range tabs {
		if tab.idx == p.nodeUX.remoteTab {
			tabPos = i
			break
		}
	}
	ui.Column(c.Key("remote-library-tabbar")).FillWidth().Children(func() {
		bar := ui.TabsBase(c, &tabPos, len(tabs))
		bar.List.FillWidth().AlignItems(ui.End).Gap(t.Density.Section).
			BorderWidth(0, 0, 1, 0).BorderColor(t.Color.BorderDefault).Children(func() {
			for i, tab := range tabs {
				active := p.nodeUX.remoteTab == tab.idx
				item := bar.Tab(i).Column().AlignItems(ui.Center).Label(tab.label)
				fg := t.Color.FgSecondary
				if active {
					fg = t.Color.FgPrimary
				} else if item.Hovered() {
					fg = t.Color.FgPrimary.Alpha(.82)
				}
				item.Children(func() {
					row := ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).
						Padding(t.Density.Row, t.Density.Tight, t.Density.Row, t.Density.Tight).
						Radius(t.Radius.Control)
					if !active && item.Hovered() {
						row.Background(t.Color.SurfaceHover)
					}
					row.Children(func() {
						components.Icon(c, tab.icon).Size(15, 15).TextColor(fg)
						txt := ui.Text(c, tab.label).FontSize(t.Type.Body).TextColor(fg).SingleLine()
						if active {
							txt.Bold()
						}
						cntBg, cntFg := t.Color.Sunken, t.Color.FgSecondary
						if active {
							cntBg, cntFg = t.Color.AccentSubtleBg, t.Color.FgPrimary
						}
						ui.Box(c).AlignSelf(ui.Center).Padding(1, 7).Radius(t.Radius.Full).Background(cntBg).Children(func() {
							ui.Text(c, fmt.Sprintf("%d", tab.count)).FontSize(c.Theme().Rem(.86)).FontFeatures("tnum").TextColor(cntFg).SingleLine()
						})
					})
					barColor := ui.RGBA(0, 0, 0, 0)
					if active {
						barColor = t.Color.Accent
					}
					ui.Box(c).FillWidth().Height(2).Radius(t.Radius.Full).Background(barColor)
				})
			}
			ui.Box(c).Grow(1)
		})
		if tabPos >= 0 && tabPos < len(tabs) && tabs[tabPos].idx != p.nodeUX.remoteTab {
			p.nodeUX.remoteTab = tabs[tabPos].idx
		}
	})
}

func (p *previewSession) renderRemoteRecommendedTab(c *ui.Context, node core.NodeSnapshot, assets *previewRemoteNodeAssets, rec core.StarterRecommendation, opts []starterOption) {
	t := tokens(c)
	if len(opts) == 0 {
		return
	}
	if assets.StarterSelected < 0 || assets.StarterSelected >= len(opts) {
		assets.StarterSelected = 0
	}
	chosen := opts[assets.StarterSelected]
	name := p.previewNodeName(c, node)

	applyMaterial(c, ui.Column(c.Key("remote-starter-card")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				heading(c, tr(c, "downloads.starter.heading"), 3)
				badge(c, trf(c, "downloads.starter.options_count_badge", "count", strconv.Itoa(len(opts))), stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
			})
			segmentedControl(c, tr(c, "preview.nodes.lib.rec_source_label"), &p.nodeUX.modelSource, []components.NativeSelectOption[string]{
				{Value: "huggingface", Label: "HuggingFace"},
				{Value: "modelscope", Label: "ModelScope"},
			})
		})

		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Stretch).Gap(t.Density.Row).Children(func() {
			for i, opt := range opts {
				p.renderRemoteStarterTile(c, assets, i, opt, i == assets.StarterSelected)
			}
		})

		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if !node.Online {
				ui.Text(c, tr(c, "preview.nodes.lib.rec_offline_hint")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(180)
			} else {
				ui.Box(c).Grow(1)
			}
			ctaLabel := trf(c, "preview.nodes.lib.rec_cta", "node", name)
			downloading := p.isRemoteTitleDownloading(assets, starterOptionTitle(chosen))
			if downloading {
				button(c, tr(c, "downloads.action.downloading")).Disabled(true)
			} else if primaryButton(c, ctaLabel).Disabled(!node.Online).Clicked() {
				size := chosen.EstimatedDownloadBytes
				if size <= 0 {
					size = 12 << 30
				}
				fmtKind := chosen.ModelFormat
				if fmtKind == "" {
					fmtKind = "gguf"
				}
				p.startRemoteDownload(node.Record.NodeID, starterOptionTitle(chosen), "model", fmtKind, p.nodeUX.modelSource, size)
			}
		})
	})
}

func (p *previewSession) renderRemoteStarterTile(c *ui.Context, assets *previewRemoteNodeAssets, idx int, opt starterOption, selected bool) {
	t := tokens(c)
	installed := p.isRemoteTitleInstalled(assets, starterOptionTitle(opt))
	tile := ui.Column(c.Key("remote-starter-opt-" + opt.ModelID)).MinWidth(210).Grow(1).Gap(t.Density.Row).
		Padding(t.Density.Stack).Radius(t.Radius.Floating).Role(ui.RoleButton).Focusable().
		Label(trf(c, "downloads.starter.select_option_label", "id", opt.ModelID))
	bg, border := t.Color.Sunken, t.Color.BorderSubtle
	if selected {
		bg = t.Color.Surface
		if c.Theme().Dark {
			bg = t.Color.Elevated
		}
		border = t.Color.Accent
	} else if tile.Hovered() {
		bg, border = t.Color.SurfaceHover, t.Color.BorderStrong
	}
	tile.Background(bg).Border(1.5, border)
	if selected {
		applyShadow(tile, t.Elevation.XS)
	}
	tile.OnClick(func() { assets.StarterSelected = idx })
	tile.Children(func() {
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
					components.Icon(c, reicon.Check).Size(10, 10).TextColor(t.Color.FgOnAccent)
				})
			} else {
				checkCircle.Border(1.5, t.Color.BorderStrong)
			}
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, opt.ModelTitle+" "+opt.Family+" "+opt.ModelID, 32, t.Radius.Control)
			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Hairline).Children(func() {
				ui.Text(c, starterOptionTitle(opt)).Bold()
				engineMeta := starterEngineLabel(opt.Engine)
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
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Wrap().Gap(t.Density.Stack).Children(func() {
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
	})
}
