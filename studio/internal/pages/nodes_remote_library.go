package pages

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) renderRemoteDownloadsCard(c *ui.Context, node core.NodeSnapshot, downloads []core.RemoteDownloadTask) {
	t := tokens(c)
	name := s.nodeName(c, node)
	applyMaterial(c, ui.Column(c.Key("remote-downloads-card-"+node.Record.NodeID)).FillWidth().Gap(4).Padding(10, 14), materialCard).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Padding(0, 0, 4, 0).Children(func() {
			ui.Text(c, trf(c, "nodes.lib.dl_section", "node", name)).Bold().FontSize(t.Type.Section).TextColor(t.Color.FgPrimary).SingleLine()
		})
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		ui.Column(c).FillWidth().Children(func() {
			for i, dl := range downloads {
				if i > 0 {
					ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				}
				ratio := 0.0
				if dl.TotalBytes > 0 {
					ratio = min(1.0, max(0.0, float64(dl.DownloadedBytes)/float64(dl.TotalBytes)))
				} else if dl.Percent != nil {
					ratio = min(1.0, max(0.0, *dl.Percent/100))
				}
				srcLabel := remoteDownloadSourceLabel(dl.Source)
				ui.Column(c.Key("remote-dl-row-"+dl.TaskID)).FillWidth().Gap(6).Padding(7, 0).Children(func() {
					ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						ui.Text(c, dl.Title).Bold().FontSize(t.Type.Body).MinWidth(0).SingleLine()
						if srcLabel != "" {
							inlineBadge(c, srcLabel, stateNeutral, badgeOptions{Size: sizeSM})
						}
						inlineBadge(c, tr(c, "nodes.lib.dl_direct_badge"), stateInfo, badgeOptions{Size: sizeSM})
						if dl.State == "failed" {
							inlineBadge(c, tr(c, "common.state.failed"), stateDanger, badgeOptions{Size: sizeSM})
						}
						ui.Box(c).Grow(1)
						progressText := formatDownloadBytes(dl.DownloadedBytes)
						if dl.TotalBytes > 0 {
							progressText += " / " + formatDownloadBytes(dl.TotalBytes)
						}
						if dl.State == "downloading" && dl.BytesPerSecond > 0 {
							progressText += " · " + formatRate(dl.BytesPerSecond)
						}
						if label := remoteDownloadStageText(dl); label != "" {
							progressText = label
						}
						progressMinW := tabularSampleWidth(c, "99.99 GiB / 99.99 GiB · 999.9 MiB/s", t.Type.Caption, 400)
						ui.Box(c).MinWidth(progressMinW).Shrink(0).AlignItems(ui.End).Children(func() {
							ui.Text(c, progressText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
						})
						studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
							if dl.State == "failed" {
								updEng := ""
								if targets := s.nodes.engineUpdateTargets[node.Record.NodeID]; targets != nil {
									updEng = targets[dl.TaskID]
								}
								req, canRetry := s.nodeDownloadRetryRequest(node, dl)
								if outlineIconButton(c, remixicon.RefreshCw, tr(c, "nodes.lib.dl_retry")).
									Disabled((updEng == "" && !canRetry) || !node.Online || s.busy).Clicked() {
									if canRetry {
										s.requestNodeDownloadWithTarget(node, req, updEng, nil)
									} else if updEng != "" {
										s.startRemoteEngineUpdateByName(node, updEng)
									}
								}
							} else if s.destructiveAction(c, destructiveOption{
								kind:         destructiveCancelDownload,
								id:           node.Record.NodeID + ":" + dl.TaskID,
								label:        tr(c, "downloads.action.cancel"),
								confirmLabel: tr(c, "downloads.action.cancel_confirm"),
								prompt:       tr(c, "downloads.action.cancel_prompt"),
								disabled:     !node.Online || s.busy,
							}) {
								s.cancelRemoteDownload(node, dl.TaskID)
							}
						})
					})
					collapseReveal(c, "remote-dl-err-"+dl.TaskID, dl.State == "failed" && dl.Error != nil, 0, func() {
						ui.Text(c, remoteDownloadErrorText(dl.Error)).FontSize(t.Type.Caption).TextColor(stateColor(c, stateDanger))
					})
					progressBar(c, ratio, dl.Title)
				})
			}
		})
	})
}

func (s *viewState) renderRemoteRecommendedTab(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan, opts []starterOption) {
	t := tokens(c)
	if len(opts) == 0 {
		emptyGuideCard(c, emptyGuideOptions{Icon: remixicon.Star, Title: tr(c, "nodes.lib.rec_unavailable"), Surface: emptyCard})
		return
	}
	nodeID := node.Record.NodeID
	selected := s.nodes.remoteStarterSelected[nodeID]
	if selected < 0 || selected >= len(opts) {
		selected = 0
	}
	chosen := opts[selected]

	name := s.nodeName(c, node)

	applyMaterial(c, ui.Column(c.Key("remote-starter-card")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				heading(c, tr(c, "downloads.starter.heading"), 3)
				badge(c, trf(c, "downloads.starter.options_count_badge", "count", len(opts)), stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
			})
			remoteModelSourceControl(c, tr(c, "nodes.lib.rec_source_label"), &s.nodes.remoteModelSource)
		})

		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Stretch).Gap(t.Density.Row).Children(func() {
			for i, opt := range opts {
				s.renderRemoteStarterTile(c, nodeID, assets, i, opt, i == selected)
			}
		})

		s.renderStarterRecommendedArgsStrip(c, "remote-starter-recommended-args", chosen)

		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			req := remoteStarterRequest(chosen, s.nodes.remoteModelSource, nodeTargetPlatform(node))
			if !node.Online {
				ui.Text(c, tr(c, "nodes.lib.rec_offline_hint")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(180)
			} else if req.SourceURL == "" {
				ui.Text(c, tr(c, "nodes.lib.rec_source_unavailable")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(180)
			} else {
				ui.Box(c).Grow(1)
			}
			inFlight := remoteDownloadInFlight(node, req.Title, req.SourceURL)
			ctaLabel := trf(c, "nodes.lib.rec_cta", "node", name)
			ctaVariant := components.ButtonPrimary
			ctaDisabled := !node.Online || s.busy || req.SourceURL == "" || remoteModelInstalled(assets, req.Title) || remoteModelInstalled(assets, remoteModelURLTitle(req.SourceURL))
			if inFlight {
				ctaLabel = tr(c, "downloads.action.downloading")
				ctaVariant = components.ButtonSecondary
				ctaDisabled = true
			}
			if morphingLabelButton(c, "remote-rec-cta-"+nodeID, ctaVariant, sizeMD, ctaLabel).Disabled(ctaDisabled).Clicked() {
				s.requestNodeDownload(node, req, nil)
			}
		})
	})
}

func (s *viewState) renderRemoteStarterTile(c *ui.Context, nodeID string, assets inferyard.AssetScan, idx int, opt starterOption, selected bool) {
	t := tokens(c)
	installed := remoteModelInstalled(assets, starterOptionTitle(opt))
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
	} else if tile.Pressed() {
		bg, border = t.Color.SurfacePressed, t.Color.BorderStrong
	} else if tile.Hovered() {
		bg, border = t.Color.SurfaceHover, t.Color.BorderStrong
	}
	tile.Background(bg).Border(1.5, border)
	if selected {
		applyShadow(tile, t.Elevation.XS)
	}
	tile.OnClick(func() {
		if s.nodes.remoteStarterSelected == nil {
			s.nodes.remoteStarterSelected = make(map[string]int)
		}
		s.nodes.remoteStarterSelected[nodeID] = idx
	})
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
					components.Icon(c, remixicon.Check).Size(10, 10).TextColor(t.Color.FgOnAccent)
				})
			} else {
				checkCircle.Border(1.5, t.Color.BorderStrong)
			}
		})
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
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		renderStarterTileMetrics(c, opt)
	})
}

func nodeAssetScan(node core.NodeSnapshot) inferyard.AssetScan {
	if parsed := node.AssetsSnapshot.Parsed; parsed != nil {
		return *parsed
	}
	scan, _ := inferyard.ParseAssetScan(node.AssetsSnapshot.Snapshot)
	return scan
}

func nodeModelRoot(node core.NodeSnapshot, scan inferyard.AssetScan) string {
	if node.Record.ModelsRoot != "" {
		return node.Record.ModelsRoot
	}
	for _, root := range scan.Roots {
		if root.Kind == "models" {
			return root.Path
		}
	}
	return ""
}

func nodeDiskFree(node core.NodeSnapshot, scan inferyard.AssetScan, hw deviceObject) *int64 {
	rootPath := nodeModelRoot(node, scan)
	for _, root := range scan.Roots {
		if root.Kind == "models" && root.Path == rootPath && root.DiskFreeBytes != nil {
			return root.DiskFreeBytes
		}
	}
	if value, ok := hw["disk_free_bytes"].(json.Number); ok {
		if bytes, err := value.Int64(); err == nil && bytes >= 0 {
			return &bytes
		}
	}
	return nil
}

func activeNodeServiceCount(node core.NodeSnapshot) int {
	count := 0
	for _, service := range node.Services {
		if engineLocked(service.State) {
			count++
		}
	}
	return count
}

func activeNodeDownloadCount(node core.NodeSnapshot) int {
	count := 0
	for _, task := range node.Downloads {
		if !terminal(task.State) {
			count++
		}
	}
	return count
}

func remoteDownloadDedupKey(task core.RemoteDownloadTask, targets map[string]string) string {
	owner := ""
	if targets != nil {
		owner = targets[task.TaskID]
	}
	return task.Kind + "\x00" + task.Title + "\x00" + task.SourceURL + "\x00" + owner
}

func visibleRemoteDownloads(tasks []core.RemoteDownloadTask, targets map[string]string) []core.RemoteDownloadTask {
	latest := map[string]core.RemoteDownloadTask{}
	for _, task := range tasks {
		key := remoteDownloadDedupKey(task, targets)
		previous, ok := latest[key]
		if !ok || previous.StartedAt <= task.StartedAt {
			latest[key] = task
		}
	}
	var visible []core.RemoteDownloadTask
	for _, task := range tasks {
		key := remoteDownloadDedupKey(task, targets)
		if !terminal(task.State) || (task.State == "failed" && latest[key].TaskID == task.TaskID) {
			visible = append(visible, task)
		}
	}
	return visible
}

func remoteDownloadSourceLabel(source string) string {
	for _, option := range downloadSourceOptions {
		if source == option.value {
			return option.label
		}
	}
	if source == "github" {
		return "GitHub"
	}
	return source
}

func remoteDownloadErrorText(e *core.ApiError) string {
	if e == nil {
		return ""
	}
	headline, extraLines, detailText, _ := resolveErrorBannerParts(e)
	parts := make([]string, 0, 1+len(extraLines))
	if headline != "" {
		parts = append(parts, headline)
	}
	parts = append(parts, extraLines...)
	reason := strings.Join(parts, " · ")
	if detailText != "" && detailText != reason {
		return l10n.TRf("nodes.lib.dl_error_detail", "reason", reason, "detail", detailText)
	}
	return reason
}

func remoteDownloadStageText(dl core.RemoteDownloadTask) string {
	if dl.TotalBytes > 0 || dl.DownloadedBytes > 0 || dl.State == "done" || dl.State == "failed" || dl.State == "cancelled" {
		return ""
	}
	return downloadStageLabel(dl.Stage)
}
