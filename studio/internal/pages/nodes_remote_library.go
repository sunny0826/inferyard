package pages

import (
	"cmp"
	"encoding/json"
	"path"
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
	applyMaterial(c, ui.Column(c.Key("remote-downloads-card-"+node.Record.NodeID)).FillWidth().Gap(4).Padding(10, 14), materialCard).Children(func() {
		hRow(c, t.Density.Tight, func() {
			ui.Text(c, trf(c, "nodes.lib.dl_section", "node", s.nodeName(c, node))).Bold().FontSize(t.Type.Section).TextColor(t.Color.FgPrimary).SingleLine()
		}).Padding(0, 0, 4, 0)
		cardDivider(c)
		vStack(c, 0, func() {
			for i, dl := range downloads {
				if i > 0 {
					cardDivider(c)
				}
				ratio, dlProgress := 0.0, -1.0
				if dl.TotalBytes > 0 {
					ratio = min(1.0, max(0.0, float64(dl.DownloadedBytes)/float64(dl.TotalBytes)))
					dlProgress = ratio
				} else if dl.Percent != nil {
					ratio = min(1.0, max(0.0, *dl.Percent/100))
					dlProgress = ratio
				}
				srcLabel := remoteDownloadSourceLabel(dl.Source)
				ui.Column(c.Key("remote-dl-row-"+dl.TaskID)).FillWidth().Gap(6).Padding(7, 0).Children(func() {
					hWrap(c, t.Density.Row, func() {
						renderDownloadIconAndDot(c, "remote-dl-dots-"+dl.TaskID, dl.Kind, dl.Title, dl.Stage, dl.State, node.Online && dl.State == "downloading", dlProgress)
						ui.Text(c, dl.Title).Bold().FontSize(t.Type.Body).MinWidth(0).SingleLine()
						if srcLabel != "" {
							smBadge(c, srcLabel, stateNeutral, badgeSoft)
						}
						smBadge(c, tr(c, "nodes.lib.dl_direct_badge"), stateInfo, badgeSoft)
						if dl.State == "failed" {
							smBadge(c, tr(c, "common.state.failed"), stateDanger, badgeSoft)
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
							captionNum(c, progressText).SingleLine()
						})
						studioTooltipGroup(c, ui.Row(c).Shrink(0).MinWidth(76).Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
							if dl.State == "failed" {
								updEng := s.nodes.engineUpdateTargets[node.Record.NodeID][dl.TaskID]
								req, canRetry := s.nodeDownloadRetryRequest(node, dl)
								outlineIconButton(c, remixicon.RefreshCw, tr(c, "nodes.lib.dl_retry")).
									Disabled((updEng == "" && !canRetry) || !node.Online || s.busy).OnClick(func() {
									if canRetry {
										s.requestNodeDownloadWithTarget(node, req, updEng, nil)
									} else if updEng != "" {
										s.startRemoteEngineUpdateByName(node, updEng)
									}
								})
							} else if s.destructiveAction(c, destructiveOption{
								kind: destructiveCancelDownload, id: node.Record.NodeID + ":" + dl.TaskID,
								label: tr(c, "common.action.cancel_download"), confirmLabel: tr(c, "downloads.action.cancel_confirm"),
								prompt: tr(c, "downloads.action.cancel_prompt"), disabled: !node.Online || s.busy,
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
	chosen, name := opts[selected], s.nodeName(c, node)
	hasScoreCol, hasSpeedCol, defaultSpeedKey := starterAnyBenchmark(opts)

	ui.Column(c.Key("remote-starter-card")).FillWidth().Gap(t.Density.CardGap).Children(func() {
		hWrap(c, t.Density.Row, func() {
			ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				heading(c, tr(c, "downloads.starter.heading"), 2)
				mutedNum(c, trf(c, "downloads.starter.options_count_badge", "count", len(opts)))
			})
			ghostButton(c, tr(c, "overview.rec.go_benchmarks")).OnClick(func() { s.switchWorkspace(workspaceBenchmark) })
			remoteModelSourceControl(c, tr(c, "nodes.lib.rec_source_label"), &s.nodes.remoteModelSource)
		}).Padding(0, 2)

		chosenIdx := selected
		ui.RadioGroup(c.Key("remote-starter-options-grid"), func() {
			for i, opt := range opts {
				installed := remoteModelInstalled(assets, starterOptionTitle(opt))
				s.starterOptionRow(c, "remote-starter-opt-"+opt.ModelID, opt, &chosenIdx, i, installed, true, hasScoreCol, hasSpeedCol, defaultSpeedKey)
			}
		}).FillWidth().Gap(t.Density.Stack).Label(tr(c, "downloads.starter.heading"))
		if chosenIdx != selected {
			setMap(&s.nodes.remoteStarterSelected, nodeID, chosenIdx)
		}

		s.renderStarterRecommendedArgsStrip(c, "remote-starter-recommended-args", chosen)

		applyMaterial(c, ui.Row(c.Key("remote-starter-action-bar-"+nodeID)).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Padding(12, t.Card.PaddingX).Transition(sizeHeightTransition(c)), materialCard).Children(func() {
			req := remoteStarterRequest(chosen, s.nodes.remoteModelSource, nodeTargetPlatform(node))
			modelReady := remoteModelInstalled(assets, req.Title) || remoteModelInstalled(assets, remoteModelURLTitle(req.SourceURL)) || remoteModelInstalled(assets, starterOptionTitle(chosen))
			_, hasMatchedModel := s.matchStarterInstalledModel(chosen)
			_, hasMatchedEngine := s.matchStarterInstalledEngine(chosen)
			if !node.Online {
				secondaryCaption(c, tr(c, "nodes.lib.rec_offline_hint")).Grow(1).MinWidth(180)
			} else if !modelReady && req.SourceURL == "" {
				secondaryCaption(c, tr(c, "nodes.lib.rec_source_unavailable")).Grow(1).MinWidth(180)
			} else {
				ui.Box(c).Grow(1)
			}
			inFlight := remoteDownloadInFlight(node, req.Title, req.SourceURL)
			if !inFlight && modelReady && hasMatchedModel && hasMatchedEngine {
				s.renderStarterInstalledCTAs(c, chosen)
				return
			}
			ctaLabel := pick(inFlight, tr(c, "downloads.action.downloading"), trf(c, "nodes.lib.rec_cta", "node", name))
			ctaVariant := pick(inFlight, components.ButtonSecondary, components.ButtonPrimary)
			ctaDisabled := inFlight || !node.Online || s.busy || req.SourceURL == "" || modelReady
			morphingLabelButton(c, "remote-rec-cta-"+nodeID, ctaVariant, sizeMD, ctaLabel).Disabled(ctaDisabled).
				OnClick(func() { s.requestNodeDownload(node, req, nil) })
		})
	})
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

func remoteDownloadDedupKey(task core.RemoteDownloadTask, targets map[string]string) string {
	return task.Kind + "\x00" + task.Title + "\x00" + task.SourceURL + "\x00" + targets[task.TaskID]
}

func visibleRemoteDownloads(tasks []core.RemoteDownloadTask, targets map[string]string) []core.RemoteDownloadTask {
	latest := map[string]core.RemoteDownloadTask{}
	for _, task := range tasks {
		key := remoteDownloadDedupKey(task, targets)
		if prev, ok := latest[key]; !ok || prev.StartedAt <= task.StartedAt {
			latest[key] = task
		}
	}
	var visible []core.RemoteDownloadTask
	for _, task := range tasks {
		if !terminal(task.State) || (task.State == "failed" && latest[remoteDownloadDedupKey(task, targets)].TaskID == task.TaskID) {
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
	return pick(source == "github", "GitHub", source)
}

func remoteDownloadErrorText(e *core.ApiError) string {
	if e == nil {
		return ""
	}
	headline, extraLines, detailText, _ := resolveErrorBannerParts(e)
	reason := strings.Join(append(appendNonEmpty(nil, headline), extraLines...), " · ")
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

func remoteModelInstalled(assets inferyard.AssetScan, title string) bool {
	normalize := func(v string) string {
		v = strings.ToLower(strings.TrimSpace(v))
		return strings.TrimSuffix(strings.TrimSuffix(v, " (gguf)"), ".gguf")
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
	hw, missing := nodeHardware(hwSnapshot), tr(c, "common.unknown")
	root, used, free := cmp.Or(nodeModelRoot(node, assets), missing), missing, missing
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
		captionNum(c, trf(c, "nodes.lib.storage_line", "root", root, "used", used, "free", free))
		collapseReveal(c, "remote-extra-roots-"+node.Record.NodeID, len(node.Record.ExtraModelsRoots) > 0, t.Density.Hairline, func() {
			tertiaryCaption(c, tr(c, "nodes.lib.extra_roots_label"))
			for _, extra := range node.Record.ExtraModelsRoots {
				studioTooltipGroup(c, ui.Row(c.Key("extra-root-"+extra)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row), func() {
					truncText(c, extra, t.Type.Caption, 400, t.Color.FgSecondary, true).Grow(1).TruncateMiddle()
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
	nodeID, name, platform := node.Record.NodeID, s.nodeName(c, node), nodeTargetPlatform(node)
	hwSnapshot, _ := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot)
	hw := nodeHardware(hwSnapshot)
	supported, otherPlatform := splitCatalogModelsByPlatform(platform, true)

	s.renderCatalogModelsBrowser(c, catalogModelsBrowserSpec{
		keyPrefix: "remote-catalog-models", resultsKey: "remote-catalog-models-results-" + nodeID,
		headingText: trf(c, "nodes.lib.catalog_models_title", "node", name),
		supported:   supported, otherPlatform: otherPlatform, source: &s.nodes.remoteModelSource,
		renderCard:      func(e core.CatalogEntry) { s.remoteCatalogModelCard(c, node, assets, hw, e) },
		renderOtherCard: func(e core.CatalogEntry) { s.remoteOtherPlatformModelCard(c, e) },
	})

	componentFoldKeyed(c, "remote-custom-model-url-"+nodeID, trf(c, "nodes.lib.custom_url_fold", "node", name), func() {
		trimmed := strings.TrimSpace(s.nodes.remoteCustomURL)
		req, valid := remoteCustomModelRequest(trimmed, s.nodes.remoteModelSource)
		validation := pick(trimmed != "" && !valid, tr(c, "nodes.lib.model_url_invalid"), "")
		canSubmit := node.Online && !s.busy && valid && !remoteDownloadInFlight(node, req.Title, req.SourceURL)
		submit := func() {
			if canSubmit {
				s.requestNodeDownload(node, req, func() {
					if s.nodes.remoteCustomURL == trimmed {
						s.nodes.remoteCustomURL = ""
					}
				})
			}
		}
		vStack(c, t.Density.Row, func() {
			monoFieldWithSubmit(c, tr(c, "nodes.lib.custom_url_label"), "", "", validation, &s.nodes.remoteCustomURL, submit)
			dialogActionsRow(c, func() {
				primaryButton(c, trf(c, "nodes.lib.custom_url_submit", "node", name)).Disabled(!canSubmit).OnClick(submit)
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
		vStack(c, 0, func() {
			for _, family := range families {
				cardDivider(c)
				s.renderRemoteCatalogEngineRow(c, node, assets, family)
			}
		})
	})
}

func (s *viewState) renderRemoteCatalogEngineRow(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan, family core.EngineFamilyCatalog) {
	st, platform := s.remoteEngineUI(), nodeTargetPlatform(node)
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
				smBadge(c, tr(c, "downloads.badge.installing"), stateActive, badgeSoft)
			case showInstalled:
				smBadge(c, tr(c, "downloads.badge.installed"), stateSuccess, badgeSoft)
			case !installable:
				smBadge(c, remoteNonInstallableBadge(c, build.AcquireMode), stateNeutral, badgeSoft)
			}
		},
		func() {
			captionNum(c, joinParts([]string{core.DistributionLabel(release.Distribution), release.Version, core.PlatformLabel(build.Platform), build.Variant}))
		},
		func() {
			outlineIconButton(c, remixicon.Info, trf(c, "downloads.engines.versions_urls_label", "id", family.ID)).OnClick(func() {
				s.nodes.remoteEngineDetails, s.nodes.remoteEngineUpgradeExplicit, s.nodes.remoteEngineUpgradePath = family.ID, false, ""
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
		if family.Releases = family.ReleasesForPlatform(platform, false); len(family.Releases) > 0 {
			families = append(families, family)
		}
	}
	return families
}

func remoteEngineInstalled(scan inferyard.AssetScan, family string) bool {
	alias := pick(family == "llama-cpp", "llama-server", family)
	for _, engine := range scan.Engines {
		loc := strings.ToLower(engine.Path)
		if strings.Contains(loc, family) || strings.Contains(loc, alias) {
			return true
		}
	}
	return false
}

func remoteEngineBuildInstallable(build core.EnginePlatformBuild, platform string) bool {
	return build.CanDirectDownloadOn(platform) || build.CanManagedVenvInstallOn(platform)
}

func remoteEngineActionLabel(c *ui.Context, installed bool) string {
	return tr(c, pick(installed, "nodes.lib.upgrade_engine", "nodes.remote.install_engine"))
}

func remoteModelFitBadge(c *ui.Context, hw deviceObject, bytes int64) (string, stateKind) {
	capacity := func(v any) int64 {
		n, _ := v.(json.Number)
		sz, _ := n.Int64()
		return max(0, sz)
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
