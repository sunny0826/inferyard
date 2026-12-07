package pages

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

type starterOption = core.StarterAlternative

func (s *viewState) starterRecommendation() core.StarterRecommendation {
	if rec, ok := core.ParseStarterRecommendation(s.device.Snapshot); ok {
		return rec
	}
	if s.service != nil {
		return s.service.RecommendedStarter()
	}
	return core.StaticFallbackStarterRecommendation()
}

func starterOptions(rec core.StarterRecommendation) []starterOption {
	var opts []starterOption
	if rec.Status != "blocked" && strings.TrimSpace(rec.Engine) != "" && strings.TrimSpace(rec.ModelID) != "" {
		opts = append(opts, starterOption{
			Engine: rec.Engine, Backend: rec.Backend, ModelID: rec.ModelID, ModelTitle: rec.ModelTitle,
			Family: rec.Family, Size: rec.Size, EngineCore: rec.EngineCore, ModelFormat: rec.ModelFormat,
			FitLevel: rec.FitLevel, Tier: rec.Tier, RecommendedContext: rec.RecommendedContext,
			EstimatedDownloadBytes: rec.EstimatedDownloadBytes, EstimatedRAMBytes: rec.EstimatedRAMBytes,
			Benchmark: rec.Benchmark, RecommendedArgs: append([]string(nil), rec.RecommendedArgs...),
		})
	}
	for _, alt := range rec.Alternatives {
		if strings.TrimSpace(alt.Engine) == "" || strings.TrimSpace(alt.ModelID) == "" {
			continue
		}
		alt.RecommendedArgs = append([]string(nil), alt.RecommendedArgs...)
		opts = append(opts, alt)
	}
	for i := range opts {
		opts[i].Tier = resolveStarterTier(i, opts[i])
	}
	return opts
}

func resolveStarterTier(index int, opt starterOption) string {
	switch tier := strings.TrimSpace(opt.Tier); tier {
	case "best", "balanced", "lightweight", "fallback":
		return tier
	}
	switch {
	case index == 0:
		return "best"
	case opt.Engine == "llama-cpp":
		return "fallback"
	case emptyText(opt.EngineCore) == "strata-poly":
		return "lightweight"
	default:
		return "balanced"
	}
}

func starterTierLabel(tier string) string {
	if label := deviceLabel("tier_" + tier); label != "tier_"+tier {
		return label
	}
	return l10n.TR("downloads.starter.tier_fallback")
}

func starterTierState(tier string) stateKind {
	switch tier {
	case "best":
		return stateActive
	case "balanced":
		return stateInfo
	default:
		return stateNeutral
	}
}

func polystrataModelRequestForOption(opt starterOption, modelSource string) core.PolystrataModelRequest {
	req := core.PolystrataModelRequest{
		CatalogID: opt.ModelID, Title: starterOptionTitle(opt), Family: emptyText(opt.Family),
		Model: emptyText(opt.Size), ModelSource: modelSource, TotalBytes: opt.EstimatedDownloadBytes,
	}
	if opt.RecommendedContext > 0 && opt.RecommendedContext <= 524288 {
		req.Context = int(opt.RecommendedContext)
	}
	if slices.Contains([]string{"auto", "cuda", "hip", "metal"}, opt.Backend) {
		req.Backend = opt.Backend
	}
	return req
}

func starterEngineLabel(engine string) string { return engineFamilyTitle(engine, engine) }

func starterEngineDisplayLabel(engine, backend string) string {
	if engine == "vllm" && backend == "metal" {
		return "vllm-metal"
	}
	return starterEngineLabel(engine)
}

func starterContextShort(ctx int64) string {
	if ctx <= 0 {
		return "—"
	}
	if ctx%1024 == 0 {
		return fmt.Sprintf("%dK", ctx/1024)
	}
	return fmt.Sprintf("%d", ctx)
}

func starterBenchmarkScoreText(b *core.StarterBenchmark) string {
	if b == nil || b.Total <= 0 {
		return ""
	}
	if b.PassRate > 0 {
		return fmt.Sprintf("%d/%d (%.1f%%)", b.Passed, b.Total, b.PassRate*100)
	}
	return fmt.Sprintf("%d/%d", b.Passed, b.Total)
}

func starterBenchmarkSpeedText(b *core.StarterBenchmark) (labelKey, value string) {
	if b == nil || b.SpeedTPS <= 0 {
		return "", ""
	}
	return pick(b.SpeedMetric == "decode_tps", "common.metric.decode_speed", "common.metric.output_throughput"), fmt.Sprintf("%.1f tok/s", b.SpeedTPS)
}

func starterFitState(fitLevel string) stateKind {
	switch fitLevel {
	case "fits":
		return stateSuccess
	case "tight":
		return stateWarning
	default:
		return stateNeutral
	}
}

func starterOptionTitle(opt starterOption) string {
	return cmp.Or(strings.TrimSpace(opt.ModelTitle), opt.ModelID)
}

func starterGPUChipText(rec core.StarterRecommendation) string {
	if rec.GPU == nil || strings.TrimSpace(rec.GPU.Name) == "" {
		return ""
	}
	gpuText := strings.TrimSpace(rec.GPU.Name)
	for _, bytes := range []*int64{rec.GPU.VRAMBytes, rec.GPU.UnifiedMemoryBytes} {
		if bytes != nil && *bytes > 0 {
			return gpuText + " · " + formatDownloadBytes(*bytes)
		}
	}
	return gpuText
}

func validDeviceBytes(value any) (string, bool) {
	n, ok := value.(json.Number)
	if !ok {
		return "", false
	}
	if _, err := n.Int64(); err != nil {
		return "", false
	}
	return deviceBytes(n), true
}

func (s *viewState) starterHardwareSummary(rec core.StarterRecommendation) string {
	var parts []string
	hasUnified := rec.GPU != nil && rec.GPU.UnifiedMemoryBytes != nil && *rec.GPU.UnifiedMemoryBytes > 0
	if gpuText := starterGPUChipText(rec); gpuText != "" {
		parts = append(parts, pick(hasUnified, l10n.TRf("downloads.starter.hw.unified_memory", "gpu", gpuText), gpuText))
	}
	if snapshot, err := parseDeviceSnapshot(s.device.Snapshot); err == nil && snapshot != nil {
		hw := snapshot.object("hardware")
		if !hasUnified {
			if mem, ok := validDeviceBytes(hw["memory_total_bytes"]); ok && mem != "" {
				parts = append(parts, l10n.TRf("downloads.starter.hw.memory", "size", mem))
			}
		}
		_, hasModelsDiskKey := hw["models_disk_free_bytes"]
		if rec.DiskFreeBytes == nil && !hasModelsDiskKey && hw.object("missing")["models_disk_free_bytes"] == nil {
			if disk, ok := validDeviceBytes(hw["disk_free_bytes"]); ok && disk != "" {
				parts = append(parts, l10n.TRf("downloads.starter.hw.disk_free", "size", disk))
			}
		}
	}
	if rec.DiskFreeBytes != nil && *rec.DiskFreeBytes > 0 {
		parts = append(parts, l10n.TRf("downloads.starter.hw.disk_free", "size", formatDownloadBytes(*rec.DiskFreeBytes)))
	}
	return joinParts(parts)
}

func starterCardNotes(notes []string, excludeXcodeCLT bool) []string {
	if len(notes) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(notes))
	for _, note := range notes {
		if !excludeXcodeCLT || strings.TrimSpace(note) != "xcode_clt_missing" {
			filtered = append(filtered, note)
		}
	}
	return localizedDeviceNotes(filtered)
}

func (s *viewState) hasUnresolvedDownloadTask() bool {
	for i, task := range s.downloads {
		if (task.State == "failed" || task.State == "cancelled") && !s.downloadResolved(task, i) {
			return true
		}
	}
	return false
}

func (s *viewState) hasStarterContent(rec core.StarterRecommendation) bool {
	return (s.device.Refreshing && !rec.FromSnapshot) || len(starterOptions(rec)) > 0 || rec.Status == "blocked"
}

func (s *viewState) starterDefaultCollapsed() bool {
	assets := s.availableTaskAssets()
	return assets.engine || assets.model || s.downloadActive("engine") || s.downloadActive("model") ||
		s.downloadActive("polystrata") || s.downloadActive(core.ManagedStrataInstallMode) ||
		s.downloadActive("polystrata_model") || s.hasUnresolvedDownloadTask()
}

func (s *viewState) setStarterPanelExpanded(expanded bool) {
	st := s.ensureDownloadsUI()
	st.starterExpandedOverride = &expanded
}

func (s *viewState) openDownloadsWithStarterExpanded() {
	s.setStarterPanelExpanded(true)
	s.navigateTo("overview", "")
}

func (s *viewState) collapseStarterAndOpenOverview(navigate bool) {
	if navigate {
		s.setStarterPanelExpanded(false)
		s.navigateTo("overview", "")
	}
}

func (s *viewState) startStarterOption(opt starterOption, navigateToDownloads bool) {
	st := s.ensureDownloadsUI()
	switch opt.Engine {
	case "polystrata":
		s.collapseStarterAndOpenOverview(navigateToDownloads)
		s.acquirePolystrataModel(polystrataModelRequestForOption(opt, st.polystrataModelSource))
	case "mlx-lm", "vllm":
		s.startStarterManagedVenvOption(opt, navigateToDownloads)
	default:
		engineInstalled, modelInstalled := s.isStarterEngineInstalled(opt), s.isStarterModelInstalled(opt)
		if engineInstalled && modelInstalled {
			return
		}
		hostPlatform := s.downloadsHostPlatform()
		engineURL := starterDirectEngineURL(s.starterRecommendation(), hostPlatform, opt)
		modelURL := starterModelURLForOption(opt, st.modelSource)
		switch {
		case engineInstalled && modelURL != "":
			s.collapseStarterAndOpenOverview(navigateToDownloads)
			s.acquireModelSource(modelURL, "")
		case modelInstalled && engineURL != "":
			s.collapseStarterAndOpenOverview(navigateToDownloads)
			s.acquireEngine(engineURL, "")
		case !engineInstalled && !modelInstalled && engineURL != "" && modelURL != "":
			s.collapseStarterAndOpenOverview(navigateToDownloads)
			s.acquireStarterBundle(engineURL, modelURL)
		default:
			if navigateToDownloads {
				s.navigateTo("engines", "")
			}
			famID, relID, buildID := starterDirectDrawerTarget(s.engineCatalogRegistry(), hostPlatform, opt)
			st.openEngineDrawer(famID, relID, hostPlatform, buildID)
		}
	}
}

func (s *viewState) renderStarterRecommendationPanel(c *ui.Context, contextMode string) {
	st, rec, t := s.ensureDownloadsUI(), s.starterRecommendation(), tokens(c)
	onCanvas := contextMode == "overview" || contextMode == "library"
	wrapCard := func(minH float32, pad []float32, body func()) {
		col := ui.Column(c.Key("downloads-starter-card")).FillWidth().Gap(t.Density.CardGap).Transition(sizeHeightTransition(c))
		if onCanvas {
			col.Children(body)
			return
		}
		if minH > 0 {
			col.MinHeight(minH)
		}
		applyMaterial(c, col.Padding(pad...), materialCard).Children(body)
	}

	if s.device.Refreshing && !rec.FromSnapshot {
		wrapCard(340, []float32{t.Card.Padding}, func() {
			detecting := tr(c, "downloads.starter.badge.detecting")
			hWrapCenter(c, t.Density.Tight, func() {
				heading(c, tr(c, "downloads.starter.heading"), 3)
				smBadge(c, detecting, stateActive, badgeSoft)
			}).FillWidth()
			if onCanvas {
				ui.Column(c.Key("starter-detecting-skeleton-rows")).FillWidth().Gap(t.Density.Stack).Children(func() {
					for i := range 3 {
						applyMaterial(c, ui.Column(c.Key("starter-skel-row-"+string(rune('0'+i)))).FillWidth().MinHeight(68).Justify(ui.Center).Padding(13, t.Card.PaddingX), materialCard).Children(func() {
							components.Skeleton(c, components.SkeletonOptions{Lines: 2, Label: detecting})
						})
					}
				})
				applyMaterial(c, ui.Row(c.Key("starter-action-bar")).FillWidth().MinHeight(t.Control.MD+24).AlignItems(ui.Center).Padding(12, t.Card.PaddingX), materialCard).Children(func() {
					components.Skeleton(c, components.SkeletonOptions{Lines: 1, Label: detecting})
				})
				return
			}
			prettyText(c, tr(c, "downloads.starter.detecting_desc")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			sunkenColumn(c, t.Density.Inset, t.Density.Stack, 0, func() {
				components.Skeleton(c, components.SkeletonOptions{Lines: 1, Label: tr(c, "downloads.starter.detecting_desc")})
			})
			w, _ := c.Size()
			cols := pick(w > 0 && w < 680, 1, 2)
			ui.Grid(c.Key("starter-detecting-skeleton-grid")).FillWidth().Columns(cols).Gap(t.Density.Row).Children(func() {
				for range cols {
					applyMaterial(c, ui.Column(c).MinWidth(0).MinHeight(148).Gap(t.Density.Row).Padding(t.Density.Stack), materialSunken).Radius(t.Radius.Floating).Children(func() {
						components.Skeleton(c, components.SkeletonOptions{Lines: 3, Label: detecting})
					})
				}
			})
			cardDivider(c)
			ui.Row(c).FillWidth().MinHeight(t.Control.MD).AlignItems(ui.Center).Children(func() {
				components.Skeleton(c, components.SkeletonOptions{Lines: 1, Label: detecting})
			})
		})
		return
	}

	opts := starterOptions(rec)
	if len(opts) == 0 && rec.Status != "blocked" {
		return
	}
	if st.starterChoice < 0 || st.starterChoice >= len(opts) {
		st.starterChoice = 0
	}

	hwSummary := s.starterHardwareSummary(rec)
	showCollapse := contextMode == "downloads" && s.starterDefaultCollapsed()
	openHwPopover := func() {
		if contextMode == "overview" {
			s.openOverviewHardwareDetails()
			return
		}
		s.closeSidebarPopoversExcept(&s.libraryHwExpanded)
		s.libraryHwExpanded = true
	}

	if rec.Status == "blocked" && len(opts) == 0 {
		applyMaterial(c, ui.Column(c.Key("downloads-starter-card")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.PaddingY, t.Card.PaddingX).Transition(sizeHeightTransition(c)), materialCard).Children(func() {
			hWrapCenter(c, t.Density.Row, func() {
				vGrow(c, t.Density.Hairline, func() {
					hWrapCenter(c, t.Density.Tight, func() {
						heading(c, tr(c, "downloads.starter.heading"), 3)
						smBadge(c, tr(c, "downloads.starter.badge.unavailable"), stateWarning, badgeSoft)
					})
					if hwSummary != "" {
						prettyText(c, trf(c, "downloads.starter.hw_line", "summary", hwSummary)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
					}
					prettyText(c, cmp.Or(deviceLabel(rec.Reason), tr(c, "downloads.starter.blocked_default"))).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					if notes := localizedDeviceNotes(rec.Notes); len(notes) > 0 {
						prettyText(c, strings.Join(notes, tr(c, "common.semicolon_separator"))).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					}
				})
				hWrapCenter(c, t.Density.Tight, func() {
					outlineButton(c, tr(c, "downloads.starter.redetect")).Disabled(s.deviceCollectionBlocked()).OnClick(s.refreshDevice)
					button(c, tr(c, "downloads.starter.view_device")).OnClick(openHwPopover)
					if showCollapse {
						ghostButton(c, tr(c, "common.collapse")).OnClick(func() { s.setStarterPanelExpanded(false) })
					}
				})
			}).FillWidth()
		})
		return
	}

	wrapCard(0, []float32{t.Card.PaddingY, t.Card.PaddingX}, func() {
		hWrapCenter(c, t.Density.Row, func() {
			hWrapCenter(c, t.Density.Row, func() {
				countText := trf(c, "downloads.starter.options_count_badge", "count", len(opts))
				if onCanvas {
					heading(c, tr(c, "downloads.starter.heading"), 2)
					mutedNum(c, countText).Shrink(0).SingleLine()
				} else {
					heading(c, tr(c, "downloads.starter.heading"), 3)
					smBadge(c, countText, stateNeutral, badgeSoft)
				}
			}).Grow(1).MinWidth(0)
			studioTooltipGroup(c, ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
				if contextMode == "overview" {
					inlineButton(c, components.ButtonGhost, tr(c, "overview.rec.go_benchmarks")).OnClick(func() { s.switchWorkspace(workspaceBenchmark) })
				} else {
					refreshIconButton(c, tr(c, "downloads.starter.redetect"), s.device.Refreshing || s.actionBusy("refresh-device")).Disabled(s.deviceCollectionBlocked()).OnClick(s.refreshDevice)
				}
				if showCollapse {
					outlineButton(c, tr(c, "common.collapse")).OnClick(func() { s.setStarterPanelExpanded(false) })
				}
			})
		}).FillWidth()

		if hwSummary != "" && !onCanvas {
			applyMaterial(c, ui.Row(c.Key("starter-hardware-strip")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Inset, t.Density.Stack), materialSunken).Children(func() {
				hWrapCenter(c, t.Density.Tight, func() {
					renderBrandHardwareIcon(c, hwSummary, 14, remixicon.Cpu, t.Color.FgSecondary)
					ui.Text(c, trf(c, "downloads.starter.hw_line", "summary", hwSummary)).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).FontFeatures("tnum")
				}).Grow(1).MinWidth(0)
				inlineButton(c, components.ButtonGhost, tr(c, "downloads.starter.device_details")).OnClick(openHwPopover)
			})
		}

		compactNoticeReveal(c, "starter-reason-notice", rec.Reason != "" && rec.Reason != "polystrata_hardware_fit" && rec.Reason != "benchmark_hardware_fit", 0, stateInfo, deviceLabel(rec.Reason))

		hasScoreCol, hasSpeedCol, defaultSpeedKey := starterAnyBenchmark(opts)
		ui.RadioGroup(c.Key("starter-options-grid"), func() {
			for i, opt := range opts {
				s.starterOptionTile(c, st, i, opt, onCanvas, hasScoreCol, hasSpeedCol, defaultSpeedKey)
			}
		}).FillWidth().Gap(pick(onCanvas, t.Density.Stack, t.Density.Row)).Label(tr(c, "downloads.starter.heading"))

		chosen := opts[st.starterChoice]
		s.renderStarterRecommendedArgsStrip(c, "starter-recommended-args", chosen)

		needsXcodeCLT := chosen.Engine == "polystrata" && chosen.ModelFormat == "strata_pack" && slices.Contains(rec.Notes, "xcode_clt_missing")
		collapseReveal(c, "starter-xcode-clt-reveal", needsXcodeCLT, 0, func() {
			applyMaterial(c, ui.Row(c.Key("starter-xcode-clt-hint")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
				smBadge(c, tr(c, "downloads.starter.xcode_badge"), stateWarning, badgeSoft)
				prettyText(c, tr(c, "downloads.starter.xcode_desc")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				ui.Text(c, "xcode-select --install").Selectable().FontSize(t.Type.Caption)
				outlineButton(c, tr(c, "downloads.action.copy_cmd")).Label(tr(c, "downloads.starter.copy_xcode_cmd_label")).OnClick(func() {
					s.copyDownloadText(c, tr(c, "downloads.copy_subject.install_cmd"), "xcode-select --install")
				})
			})
		})

		notes := starterCardNotes(rec.Notes, chosen.Engine == "polystrata")
		collapseReveal(c, "starter-notes-reveal", len(notes) > 0, 0, func() {
			prettyText(c, trf(c, "downloads.starter.notes_line", "notes", strings.Join(notes, tr(c, "common.semicolon_separator")))).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})

		actionRow := func() {
			ui.Row(c.Key("starter-model-source-row")).Grow(1).MinWidth(0).MinHeight(t.Control.MD).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				secondaryCaption(c, tr(c, "downloads.starter.model_source")).Shrink(0).SingleLine()
				ui.Box(c).MinWidth(210).AlignItems(ui.Start).Children(func() {
					if chosen.Engine == "polystrata" {
						ui.Box(c.Key("starter-source-polystrata")).Children(func() {
							prev := st.polystrataModelSource
							segmentedControl(c, tr(c, "downloads.starter.polystrata_source_label"), &st.polystrataModelSource, []components.NativeSelectOption[string]{
								{Value: "auto", Label: tr(c, "downloads.source.auto")}, {Value: "modelscope", Label: "ModelScope"}, {Value: "huggingface", Label: "Hugging Face"},
							})
							if st.polystrataModelSource != prev {
								st.setPolystrataModelSource(st.polystrataModelSource)
							}
						})
					} else if !starterOptionHasModelScopeMirror(chosen) {
						inlineBadge(c, "Hugging Face", stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
					} else {
						ui.Box(c.Key("starter-source-direct")).Children(func() {
							prev := st.modelSource
							segmentedControl(c, tr(c, "downloads.starter.direct_source_label"), &st.modelSource, []components.NativeSelectOption[string]{
								{Value: "modelscope", Label: "ModelScope"}, {Value: "huggingface", Label: "Hugging Face"},
							})
							if st.modelSource != prev {
								st.setDirectModelSource(st.modelSource)
							}
						})
					}
				})
			})
			hWrapCenter(c, t.Density.Tight, func() {
				if contextMode == "dashboard" {
					outlineButton(c, tr(c, "common.action.go_overview")).OnClick(s.openDownloadsWithStarterExpanded)
				}
				s.starterPrimaryCTA(c, st, chosen, contextMode == "dashboard")
			})
		}

		bar := ui.Row(c.Key("starter-action-bar")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Transition(sizeHeightTransition(c))
		if onCanvas {
			applyMaterial(c, bar.Padding(12, t.Card.PaddingX), materialCard).Children(actionRow)
		} else {
			cardDivider(c)
			bar.Children(actionRow)
		}
	})
}
