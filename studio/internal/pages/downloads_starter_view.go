package pages

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) downloadsStarterCard(c *ui.Context) {
	s.downloadsStarterCardInContext(c, "downloads")
}

func (s *viewState) downloadsStarterCardInContext(c *ui.Context, contextMode string) {
	rec := s.starterRecommendation()
	collapseReveal(c, "downloads-starter-host", s.hasStarterContent(rec), 0, func() {
		expanded := s.starterPanelExpanded()
		ui.Column(c.Key("downloads-starter-surface")).FillWidth().MinWidth(0).
			Transition(sizeHeightTransition(c)).Children(func() {
			collapseReveal(c, "downloads-starter-compact-reveal", !expanded, 0, func() {
				s.downloadsCompactStarterBar(c, rec)
			})
			collapseReveal(c, "downloads-starter-expanded-reveal", expanded, 0, func() {
				s.renderStarterRecommendationPanel(c, contextMode)
			})
		})
	})
}

func (s *viewState) downloadsCompactStarterBar(c *ui.Context, rec core.StarterRecommendation) {
	t := tokens(c)
	opts := starterOptions(rec)
	hwSummary := s.starterHardwareSummary(rec)

	applyMaterial(c, ui.Row(c.Key("downloads-starter-compact-bar")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Stack, t.Card.Padding), materialCard).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			if rec.Status == "blocked" && len(opts) == 0 {
				badge(c, tr(c, "downloads.starter.badge.hw_unavailable"), stateWarning, badgeOptions{Style: badgeSoft, Size: sizeSM})
				reason := deviceLabel(rec.Reason)
				if reason == "" {
					reason = tr(c, "downloads.starter.blocked_default")
				}
				prettyText(c, reason).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			} else if len(opts) > 0 {
				top := opts[0]
				badge(c, tr(c, "downloads.starter.badge.hw_recommended"), stateActive, badgeOptions{Style: badgeSoft, Size: sizeSM})
				renderBrandEngineIcon(c, top.Engine, 14, t.Color.FgPrimary)
				renderBrandModelIcon(c, top.ModelTitle+" "+top.Family+" "+top.ModelID, 14)
				topTitle := starterEngineDisplayLabel(top.Engine, top.Backend) + " · " + starterOptionTitle(top)
				topEl := ui.Text(c, topTitle).Bold().MinWidth(0).SingleLine()
				studioTooltipIfTruncated(c, topEl, topTitle, topTitle, t.Type.Body, true)
				meta := []string{}
				if score := starterBenchmarkScoreText(top.Benchmark); score != "" {
					meta = append(meta, tr(c, "downloads.starter.metric.zh_core")+" "+score)
				}
				if hwSummary != "" {
					meta = append(meta, hwSummary)
				}
				if len(opts) > 1 {
					meta = append(meta, trf(c, "downloads.starter.options_total", "count", len(opts)))
				}
				if len(meta) > 0 {
					ui.Text(c, joinParts(meta)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
				}
			}
		})
		outlineButton(c, tr(c, "downloads.starter.expand")).OnClick(func() {
			s.setStarterPanelExpanded(true)
		})
	})
}

func (s *viewState) renderStarterRecommendationPanel(c *ui.Context, contextMode string) {
	st := s.ensureDownloadsUI()
	rec := s.starterRecommendation()
	t := tokens(c)

	onCanvas := contextMode == "overview" || contextMode == "library"

	if s.device.Refreshing && !rec.FromSnapshot {
		renderSkeleton := func() {
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				heading(c, tr(c, "downloads.starter.heading"), 3)
				badge(c, tr(c, "downloads.starter.badge.detecting"), stateActive, badgeOptions{Style: badgeSoft, Size: sizeSM})
			})
			if onCanvas {
				ui.Column(c.Key("starter-detecting-skeleton-rows")).FillWidth().Gap(t.Density.Stack).Children(func() {
					for i := range 3 {
						applyMaterial(c, ui.Column(c.Key("starter-skel-row-"+string(rune('0'+i)))).FillWidth().MinHeight(68).Justify(ui.Center).Padding(13, t.Card.PaddingX), materialCard).Children(func() {
							components.Skeleton(c, components.SkeletonOptions{Lines: 2, Label: tr(c, "downloads.starter.badge.detecting")})
						})
					}
				})
				applyMaterial(c, ui.Row(c.Key("starter-action-bar")).FillWidth().MinHeight(t.Control.MD+24).AlignItems(ui.Center).Padding(12, t.Card.PaddingX), materialCard).Children(func() {
					components.Skeleton(c, components.SkeletonOptions{Lines: 1, Label: tr(c, "downloads.starter.badge.detecting")})
				})
				return
			}
			prettyText(c, tr(c, "downloads.starter.detecting_desc")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			applyMaterial(c, ui.Column(c).FillWidth().Padding(t.Density.Inset, t.Density.Stack), materialSunken).Children(func() {
				components.Skeleton(c, components.SkeletonOptions{Lines: 1, Label: tr(c, "downloads.starter.detecting_desc")})
			})
			cols := 2
			if w, _ := c.Size(); w > 0 && w < 680 {
				cols = 1
			}
			ui.Grid(c.Key("starter-detecting-skeleton-grid")).FillWidth().Columns(cols).Gap(t.Density.Row).Children(func() {
				for range cols {
					applyMaterial(c, ui.Column(c).MinWidth(0).MinHeight(148).Gap(t.Density.Row).Padding(t.Density.Stack), materialSunken).
						Radius(t.Radius.Floating).Children(func() {
						components.Skeleton(c, components.SkeletonOptions{Lines: 3, Label: tr(c, "downloads.starter.badge.detecting")})
					})
				}
			})
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			ui.Row(c).FillWidth().MinHeight(t.Control.MD).AlignItems(ui.Center).Children(func() {
				components.Skeleton(c, components.SkeletonOptions{Lines: 1, Label: tr(c, "downloads.starter.badge.detecting")})
			})
		}
		if onCanvas {
			ui.Column(c.Key("downloads-starter-card")).FillWidth().Gap(t.Density.CardGap).Transition(sizeHeightTransition(c)).Children(renderSkeleton)
		} else {
			applyMaterial(c, ui.Column(c.Key("downloads-starter-card")).FillWidth().MinHeight(340).Gap(t.Density.CardGap).Padding(t.Card.Padding).Transition(sizeHeightTransition(c)), materialCard).Children(renderSkeleton)
		}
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

	if rec.Status == "blocked" && len(opts) == 0 {
		applyMaterial(c, ui.Column(c.Key("downloads-starter-card")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.PaddingY, t.Card.PaddingX).Transition(sizeHeightTransition(c)), materialCard).Children(func() {
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Hairline).Children(func() {
					ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
						heading(c, tr(c, "downloads.starter.heading"), 3)
						badge(c, tr(c, "downloads.starter.badge.unavailable"), stateWarning, badgeOptions{Style: badgeSoft, Size: sizeSM})
					})
					if hwSummary != "" {
						prettyText(c, trf(c, "downloads.starter.hw_line", "summary", hwSummary)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
					}
					reason := deviceLabel(rec.Reason)
					if reason == "" {
						reason = tr(c, "downloads.starter.blocked_default")
					}
					prettyText(c, reason).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					if notes := localizedDeviceNotes(rec.Notes); len(notes) > 0 {
						prettyText(c, strings.Join(notes, tr(c, "downloads.punctuation.semicolon"))).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					}
				})
				ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					outlineButton(c, tr(c, "downloads.starter.redetect")).Disabled(s.deviceCollectionBlocked()).OnClick(func() { s.refreshDevice() })
					button(c, tr(c, "downloads.starter.view_device")).OnClick(func() {
						if contextMode == "overview" {
							s.openOverviewHardwareDetails()
							return
						}
						s.closeSidebarPopoversExcept(&s.libraryHwExpanded)
						s.libraryHwExpanded = true
					})
					if showCollapse {
						ghostButton(c, tr(c, "downloads.starter.collapse")).OnClick(func() { s.setStarterPanelExpanded(false) })
					}
				})
			})
		})
		return
	}

	renderBody := func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if onCanvas {
					heading(c, tr(c, "downloads.starter.heading"), 2)
					ui.Text(c, trf(c, "downloads.starter.options_count_badge", "count", len(opts))).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgTertiary).Shrink(0).SingleLine()
				} else {
					heading(c, tr(c, "downloads.starter.heading"), 3)
					badge(c, trf(c, "downloads.starter.options_count_badge", "count", len(opts)), stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
				}
			})
			studioTooltipGroup(c, ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
				if contextMode == "overview" {
					if ghostButton(c, tr(c, "overview.rec.go_benchmarks")).Clicked() {
						s.switchWorkspace(workspaceBenchmark)
					}
				}
				if contextMode != "overview" {
					refreshIconButton(c, tr(c, "downloads.starter.redetect"), s.device.Refreshing || s.actionBusy("refresh-device")).Disabled(s.deviceCollectionBlocked()).OnClick(func() { s.refreshDevice() })
				}
				if showCollapse {
					outlineButton(c, tr(c, "downloads.starter.collapse")).OnClick(func() { s.setStarterPanelExpanded(false) })
				}
			})
		})

		if hwSummary != "" && !onCanvas {
			applyMaterial(c, ui.Row(c.Key("starter-hardware-strip")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Inset, t.Density.Stack), materialSunken).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					renderBrandHardwareIcon(c, hwSummary, 14, remixicon.Cpu, t.Color.FgSecondary)
					ui.Text(c, trf(c, "downloads.starter.hw_line", "summary", hwSummary)).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).FontFeatures("tnum")
				})
				ghostButton(c, tr(c, "downloads.starter.device_details")).OnClick(func() {
					s.closeSidebarPopoversExcept(&s.libraryHwExpanded)
					s.libraryHwExpanded = true
				})
			})
		}

		collapseReveal(c, "starter-reason-notice", rec.Reason != "" && rec.Reason != "polystrata_hardware_fit" && rec.Reason != "benchmark_hardware_fit", 0, func() {
			noticeBanner(c, noticeBannerOptions{
				Kind:    stateInfo,
				Size:    bannerCompact,
				Message: deviceLabel(rec.Reason),
			})
		})

		hasScoreCol, hasSpeedCol, defaultSpeedKey := starterAnyBenchmark(opts)
		rowGap := t.Density.Row
		if onCanvas {
			rowGap = t.Density.Stack
		}
		ui.RadioGroup(c.Key("starter-options-grid"), func() {
			for i, opt := range opts {
				idx, option := i, opt
				s.starterOptionTile(c, st, idx, option, onCanvas, hasScoreCol, hasSpeedCol, defaultSpeedKey)
			}
		}).FillWidth().Gap(rowGap).Label(tr(c, "downloads.starter.heading"))

		chosen := opts[st.starterChoice]
		s.renderStarterRecommendedArgsStrip(c, "starter-recommended-args", chosen)

		needsXcodeCLT := chosen.Engine == "polystrata" && chosen.ModelFormat == "strata_pack" && slices.Contains(rec.Notes, "xcode_clt_missing")
		collapseReveal(c, "starter-xcode-clt-reveal", needsXcodeCLT, 0, func() {
			applyMaterial(c, ui.Row(c.Key("starter-xcode-clt-hint")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
				badge(c, tr(c, "downloads.starter.xcode_badge"), stateWarning, badgeOptions{Style: badgeSoft, Size: sizeSM})
				prettyText(c, tr(c, "downloads.starter.xcode_desc")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				ui.Text(c, "xcode-select --install").Selectable().FontSize(t.Type.Caption)
				outlineButton(c, tr(c, "downloads.action.copy_cmd")).Label(tr(c, "downloads.starter.copy_xcode_cmd_label")).OnClick(func() {
					s.copyDownloadText(c, tr(c, "downloads.copy_subject.install_cmd"), "xcode-select --install")
				})
			})
		})

		notes := starterCardNotes(rec.Notes, chosen.Engine == "polystrata")
		collapseReveal(c, "starter-notes-reveal", len(notes) > 0, 0, func() {
			prettyText(c, trf(c, "downloads.starter.notes_line", "notes", strings.Join(notes, tr(c, "downloads.punctuation.semicolon")))).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})

		actionRow := func() {
			ui.Row(c.Key("starter-model-source-row")).Grow(1).MinWidth(0).MinHeight(t.Control.MD).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, tr(c, "downloads.starter.model_source")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Shrink(0).SingleLine()
				ui.Box(c).MinWidth(210).AlignItems(ui.Start).Children(func() {
					if chosen.Engine == "polystrata" {
						ui.Box(c.Key("starter-source-polystrata")).Children(func() {
							prev := st.polystrataModelSource
							segmentedControl(c, tr(c, "downloads.starter.polystrata_source_label"), &st.polystrataModelSource, []components.NativeSelectOption[string]{
								{Value: "auto", Label: tr(c, "downloads.source.auto")},
								{Value: "modelscope", Label: "ModelScope"},
								{Value: "huggingface", Label: "Hugging Face"},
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
								{Value: "modelscope", Label: "ModelScope"},
								{Value: "huggingface", Label: "Hugging Face"},
							})
							if st.modelSource != prev {
								st.setDirectModelSource(st.modelSource)
							}
						})
					}
				})
			})

			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				if contextMode == "dashboard" {
					outlineButton(c, tr(c, "downloads.starter.go_downloads")).OnClick(func() {
						s.openDownloadsWithStarterExpanded()
					})
				}
				s.starterPrimaryCTA(c, st, chosen, contextMode == "dashboard")
			})
		}

		if onCanvas {
			applyMaterial(c, ui.Row(c.Key("starter-action-bar")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Padding(12, t.Card.PaddingX).Transition(sizeHeightTransition(c)), materialCard).
				Children(actionRow)
		} else {
			cardDivider(c)
			ui.Row(c.Key("starter-action-bar")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Transition(sizeHeightTransition(c)).Children(actionRow)
		}
	}

	if onCanvas {
		ui.Column(c.Key("downloads-starter-card")).FillWidth().Gap(t.Density.CardGap).Transition(sizeHeightTransition(c)).Children(renderBody)
	} else {
		applyMaterial(c, ui.Column(c.Key("downloads-starter-card")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.PaddingY, t.Card.PaddingX).Transition(sizeHeightTransition(c)), materialCard).Children(renderBody)
	}
}
