package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
)

func updateDotSpec(c *ui.Context, st core.UpdateState) (dots.PatternName, float64, ui.Color, bool) {
	t := tokens(c)
	switch st.State {
	case core.UpdateChecking:
		return dots.PatternRadar, 0, t.Color.Active.Solid, true
	case core.UpdateDownloading:
		if v := progressValue(st.DownloadedBytes, st.TotalBytes); v >= 0 {
			return dots.PatternProgressRing, v, t.Color.Active.Solid, true
		}
		return dots.PatternOrbit, 0, t.Color.Active.Solid, true
	case core.UpdateVerifying:
		return dots.PatternScan, 0, t.Color.Active.Solid, true
	case core.UpdateApplying:
		return dots.PatternOrbit, 0, t.Color.Active.Solid, true
	case core.UpdateAvailable:
		return dots.PatternCheck, 0, t.Color.Active.Solid, true
	case core.UpdateReadyToApply, core.UpdateUpToDate:
		return dots.PatternCheck, 0, t.Color.Success.Solid, true
	case core.UpdateError:
		return dots.PatternCross, 0, t.Color.Danger.Solid, true
	default:
		return "", 0, ui.Color{}, false
	}
}

func (s *viewState) currentUpdateState() core.UpdateState {
	st := s.updateState
	if st.CurrentVersion == "" {
		st.CurrentVersion = core.Version
	}
	if st.State == "" {
		st.State = core.UpdateIdle
	}
	return st
}

func (s *viewState) effectiveUpdateWorkloads() core.UpdateActiveWorkloads {
	w := s.updateState.Workloads
	q := s.queueActivity()
	if q.active() {
		active := q.running + q.waiting
		if active > w.ActiveRuns {
			w.ActiveRuns = active
		}
	}
	if n := s.activeDownloadCount(); n > w.ActiveDownloads {
		w.ActiveDownloads = n
	}
	return w
}

func (s *viewState) updateHeaderBadge(c *ui.Context) {
	st := s.currentUpdateState()
	label, kind, icon, animated := updateBadgePresentationFor(contextLocale(c), st)
	if label == "" {
		return
	}
	theme := c.Theme()
	t := tokens(c)
	color := stateColor(c, kind)
	iconSlot := theme.Space(4)
	var maxLabelW float32
	for _, sample := range []string{
		label,
		trf(c, "update.badge.downloading_pct", "pct", 100),
		tr(c, "update.badge.verifying"),
		tr(c, "update.badge.ready"),
	} {
		if w := tabularSampleWidth(c, sample, t.Type.Caption, 400); w > maxLabelW {
			maxLabelW = w
		}
	}
	b := components.Button(c.Key("update-header-badge"), "", components.ButtonGhost).
		Height(headerControlSize(c)).Padding(0, t.Density.Row, 0, max(4, t.Density.Row-2)).Radius(max(t.Radius.SM, t.Radius.Control-1)).
		MinWidth(maxLabelW + iconSlot + t.Density.Tight + t.Density.Row*2).
		Transition(collapseTransition(c)).
		Label(label)
	b.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			ui.Box(c).Size(iconSlot, iconSlot).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if animated {
					if pat, val, dotCol, ok := updateDotSpec(c, st); ok {
						dotProgressMorph(c, "update-header-dots", pat, val, 14, dotCol, "")
					}
				} else {
					components.Icon(c, icon).Size(iconSlot, iconSlot).TextColor(color)
				}
			})
			ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").SingleLine().TextColor(color)
		})
	})
	if b.Clicked() {
		s.updateDialogOpen = true
	}
}

func (s *viewState) updateSettingCLIStatus(c *ui.Context) (string, stateKind, bool) {
	if ver := strings.TrimPrefix(strings.TrimSpace(emptyText(s.ready.CLI.Version)), "v"); ver != "" {
		if s.ready.CLI.Status == "outdated" {
			return trf(c, "common.cli_version", "version", ver), stateWarning, true
		}
		return trf(c, "common.cli_version", "version", ver), stateNeutral, false
	}
	if s.ready.CLI.Status == "not_found" {
		return tr(c, "update.cli_not_installed"), stateWarning, true
	}
	return "", stateNeutral, false
}

func (s *viewState) updateSettingRow(c *ui.Context) {
	st := s.currentUpdateState()
	t := tokens(c)
	versionText := tr(c, "update.current_version") + " v" + strings.TrimPrefix(st.CurrentVersion, "v")
	cliText, cliKind, cliHighlighted := s.updateSettingCLIStatus(c)
	statusText, statusKind := updateSettingsStatusFor(contextLocale(c), st)
	checkingOrBusy := s.updateRPCBusy || st.State == core.UpdateChecking || st.State == core.UpdateDownloading ||
		st.State == core.UpdateVerifying || st.State == core.UpdateApplying
	hasUpdateDetail := st.Release != nil || st.State == core.UpdateReadyToApply || st.State == core.UpdateError

	ui.Row(c.Key("update-setting-row")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Section).
		Transition(sizeHeightTransition(c)).Children(func() {
		ui.Column(c).Grow(1).MinWidth(180).Gap(t.Density.Hairline).Children(func() {
			balancedText(c, tr(c, "update.title")).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, versionText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
				if cliText != "" {
					cliColor := t.Color.FgSecondary
					if cliHighlighted {
						cliColor = stateColor(c, cliKind)
					}
					ui.Text(c, "· "+cliText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(cliColor).SingleLine()
				}
				if statusText != "" {
					ui.Text(c, "· "+statusText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(stateColor(c, statusKind)).SingleLine()
				}
			})
		})
		ui.Row(c).Shrink(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if hasUpdateDetail {
				ui.Box(c.Key("update-setting-view-btn")).Transition(collapseTransition(c)).Children(func() {
					if outlineButton(c, tr(c, "update.action.view")).Clicked() {
						s.updateDialogOpen = true
					}
				})
			}
			if button(c, tr(c, "update.action.check")).Disabled(checkingOrBusy).Clicked() {
				s.updateDialogOpen = true
				s.triggerUpdateCheck()
			}
			if updateExternalButton(c, tr(c, "update.prompt.view_changelog")).Clicked() {
				s.openUpdateURL(c, updateChangelogURL(st))
			}
		})
	})
}

func updateExternalButton(c *ui.Context, label string) ui.Element {
	m := tactileButtonMetricsFor(c, sizeMD)
	b := outlineButton(c, "").Label(label).Cursor(ui.CursorPointer)
	applyButtonOpticalPaddingWithMetrics(b, m, buttonIconTrailing)
	b.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(m.IconGap).Children(func() {
			ui.Text(c, label).FontSize(m.LabelSize).FontWeight(600).SingleLine()
			ui.Box(c).Size(m.IconSize, m.IconSize).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				components.Icon(c, remixicon.ArrowUpRight).Size(m.ArrowSize, m.ArrowSize).Role(ui.RoleNone)
			})
		})
	})
	return b
}

func (s *viewState) updateChangelogCard(c *ui.Context, st core.UpdateState) {
	releaseURL := updateReleaseURL(st.Release)
	if releaseURL == "" {
		return
	}
	t := tokens(c)
	ver := strings.TrimPrefix(strings.TrimSpace(st.Release.Version), "v")
	title := tr(c, "update.changelog.title")
	if ver != "" {
		title = trf(c, "update.changelog.title_version", "version", ver)
	}
	subtitle := tr(c, "update.changelog.subtitle")
	if published := formatReleasePublishedDate(st.Release.PublishedAt); published != "" {
		subtitle = trf(c, "update.changelog.subtitle_dated", "date", published)
	}
	applyMaterial(c, ui.Row(c.Key("update-changelog-card")).FillWidth().Wrap().
		AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Stack), materialSunken).
		Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				components.Icon(c, remixicon.FileText).Size(15, 15).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
				ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Hairline).Children(func() {
					balancedText(c, title).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
					prettyText(c, subtitle).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				})
			})
			if updateExternalButton(c, tr(c, "update.action.open_release")).Clicked() {
				s.openUpdateURL(c, releaseURL)
			}
		})
}

func (s *viewState) updateDialog(c *ui.Context) {
	st := s.currentUpdateState()
	t := tokens(c)
	loc := contextLocale(c)
	c.Key("update-dialog")
	studioDialog(c, &s.updateDialogOpen, components.DialogOptions{
		Label:                tr(c, "update.title"),
		DisableBackdropClose: st.State == core.UpdateApplying,
		DisableEscapeClose:   st.State == core.UpdateApplying,
	}, func(panel ui.Element) {
		panel.Width(c.Theme().Space(125)).MaxWidthPercent(92).Children(func() {
			ui.Column(c).FillWidth().MinHeight(200).Gap(t.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					ui.Box(c).Size(18, 18).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						if pat, val, dotCol, ok := updateDotSpec(c, st); ok {
							dotMatrix(c, dotMatrixOptions{
								Key:        "update-dialog-status-dots",
								Pattern:    pat,
								Lattice:    dots.LatticeCircle,
								Size:       18,
								Grid:       dotStatusGrid(18),
								Color:      dotCol,
								Value:      val,
								Enter:      true,
								Morph:      dots.MorphFly,
								Decorative: true,
							})
						}
					})
					heading(c, tr(c, "update.title"), 2).Grow(1).MinWidth(0).SingleLine()
					if st.Release != nil {
						badge(c, "v"+strings.TrimPrefix(st.CurrentVersion, "v")+" → v"+st.Release.Version, stateActive, badgeOptions{Size: sizeSM})
					} else {
						badge(c, "v"+strings.TrimPrefix(st.CurrentVersion, "v"), stateNeutral, badgeOptions{Size: sizeSM})
					}
				})

				collapseReveal(c, "update-changelog-wrap", updateReleaseURL(st.Release) != "", 0, func() {
					s.updateChangelogCard(c, st)
				})

				workloads := s.effectiveUpdateWorkloads()
				showWorkloads := workloads.Any() && (st.State == core.UpdateAvailable || st.State == core.UpdateDownloading || st.State == core.UpdateVerifying || st.State == core.UpdateReadyToApply)
				collapseReveal(c, "update-workloads-wrap", showWorkloads, 0, func() {
					noticeBanner(c, noticeBannerOptions{Kind: stateWarning, Size: bannerCompact, Icon: remixicon.TriangleAlert, Message: formatUpdateWorkloadWarningFor(loc, workloads)})
				})

				switch st.State {
				case core.UpdateIdle, core.UpdateUpToDate:
					msg := tr(c, "update.dialog.idle_msg")
					if st.State == core.UpdateUpToDate {
						msg = tr(c, "update.dialog.up_to_date_msg")
					}
					prettyText(c, msg).TextColor(t.Color.FgSecondary)
					updateDialogActions(c, func() {
						if button(c, tr(c, "common.close")).Clicked() {
							s.updateDialogOpen = false
						}
						if updateExternalButton(c, tr(c, "update.prompt.view_changelog")).Clicked() {
							s.openUpdateURL(c, core.DefaultReleasesURL)
						}
					}, func() {
						if primaryButton(c, tr(c, "update.action.check")).Disabled(s.updateRPCBusy).Clicked() {
							s.triggerUpdateCheck()
						}
					})
				case core.UpdateChecking:
					progressBar(c, -1, tr(c, "update.progress.checking"))
					prettyText(c, tr(c, "update.dialog.checking_msg")).TextColor(t.Color.FgSecondary)
					updateDialogActions(c, func() {
						if button(c, tr(c, "common.close")).Clicked() {
							s.updateDialogOpen = false
						}
					}, nil)
				case core.UpdateAvailable:
					if !st.CanSelfUpdate && st.SelfUpdateBlock != "" {
						noticeBanner(c, noticeBannerOptions{Kind: stateInfo, Size: bannerCompact, Message: st.SelfUpdateBlock})
					}
					updateDialogActions(c, func() {
						if button(c, tr(c, "common.close")).Clicked() {
							s.updateDialogOpen = false
						}
					}, func() {
						if st.CanSelfUpdate && st.Release != nil && st.Release.AssetURL != "" && st.Release.ChecksumsURL != "" {
							if primaryButton(c, tr(c, "update.action.update_now")).Clicked() {
								s.triggerUpdateStart()
							}
						}
					})
				case core.UpdateDownloading:
					progressBar(c, progressValue(st.DownloadedBytes, st.TotalBytes), tr(c, "update.progress.downloading"))
					ui.Text(c, formatUpdateProgress(st)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
					updateDialogActions(c, func() {
						if button(c, tr(c, "common.action.cancel_download")).Clicked() {
							s.triggerUpdateCancel()
						}
						if button(c, tr(c, "common.close")).Clicked() {
							s.updateDialogOpen = false
						}
					}, nil)
				case core.UpdateVerifying:
					progressBar(c, -1, tr(c, "update.progress.verifying"))
					ui.Text(c, tr(c, "update.dialog.verifying_msg")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					updateDialogActions(c, func() {
						if button(c, tr(c, "common.cancel")).Clicked() {
							s.triggerUpdateCancel()
						}
					}, nil)
				case core.UpdateReadyToApply:
					updateDialogActions(c, func() {
						if button(c, tr(c, "update.action.later")).Clicked() {
							s.dismissUpdateReadyPrompt(st)
						}
					}, func() {
						stopAndInstall := workloads.Any()
						label := tr(c, "update.action.update_and_restart")
						variant := components.ButtonPrimary
						if stopAndInstall {
							label = tr(c, "update.action.stop_and_install")
							variant = components.ButtonGhost
						}
						btn := morphingLabelButton(c, "update-apply-btn", variant, sizeMD, label).Disabled(s.updateRPCBusy)
						if stopAndInstall {
							applyUpdateDangerFace(c, btn)
						}
						if btn.Clicked() {
							s.triggerUpdateApply(stopAndInstall)
						}
					})
				case core.UpdateApplying:
					progressBar(c, -1, tr(c, "update.progress.applying"))
					ui.Text(c, tr(c, "update.status.applying")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				case core.UpdateError:
					errMsg := st.ErrorMessage
					if errMsg == "" {
						errMsg = tr(c, "update.dialog.error_fallback")
					}
					noticeBanner(c, noticeBannerOptions{Kind: stateDanger, Size: bannerCompact, Icon: remixicon.CircleAlert, Message: errMsg})
					updateDialogActions(c, func() {
						if st.FallbackPath != "" {
							if outlineButton(c, tr(c, "update.action.open_package")).Clicked() {
								s.openUpdatePath(st.FallbackPath)
							}
						}
						if button(c, tr(c, "common.close")).Clicked() {
							s.updateDialogOpen = false
						}
					}, func() {
						if primaryButton(c, tr(c, "common.retry")).Disabled(s.updateRPCBusy).Clicked() {
							s.triggerUpdateRetry()
						}
					})
				}
			})
		})
	})
}

func applyUpdateDangerFace(c *ui.Context, b ui.Element) {
	theme := c.Theme()
	t := tokens(c)
	danger := t.State.Danger
	if bp := paletteFor(theme.Dark).buttons; bp.dangerBg.A > 0 && !c.Preferences().HighContrast {
		b.Background(bp.dangerBg).TextColor(bp.dangerFg).Border(1, bp.dangerBorder)
		applyDeferredButtonFace(b, t.Radius.Control, bp.dangerHover, bp.dangerPressed, bp.dangerBorder, bp.dangerBorder)
		return
	}
	baseBg := theme.Surface.Mix(danger, .10)
	hovBg := theme.Surface.Mix(danger, .18)
	prsBg := theme.Surface.Mix(danger, .28)
	bdr := danger.Alpha(.7)
	b.Background(baseBg).TextColor(danger.Mix(theme.Text, .2)).Border(1, bdr)
	applyDeferredButtonFace(b, t.Radius.Control, hovBg, prsBg, bdr, bdr)
}

func updateDialogActions(c *ui.Context, secondary, primary func()) {
	t := tokens(c)
	ui.Box(c).Grow(1)
	ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
	ui.Row(c).FillWidth().Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		if secondary != nil {
			secondary()
		}
		if primary != nil {
			primary()
		}
	})
}
