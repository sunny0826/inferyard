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
		if v := progressValue(st.DownloadedBytes, st.TotalBytes); v >= 0 && st.DownloadedBytes > 0 {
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
	b := components.Button(c.Key("update-header-badge"), "", components.ButtonGhost).
		Height(headerControlSize(c)).Padding(0, t.Density.Row, 0, max(4, t.Density.Row-2)).Radius(max(t.Radius.SM, t.Radius.Control-1)).
		Transition(collapseTransition(c)).
		Label(label)
	if st.State == core.UpdateDownloading {
		sample := trf(c, "update.badge.downloading_pct", "pct", 100)
		b.MinWidth(tabularSampleWidth(c, sample, t.Type.Caption, 400) + theme.Space(4) + t.Density.Tight + t.Density.Row*2)
	}
	b.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			if animated {
				if pat, val, dotCol, ok := updateDotSpec(c, st); ok {
					dotProgressMorph(c, "update-header-dots", pat, val, 14, dotCol, "")
				}
			} else {
				components.Icon(c, icon).Size(theme.Space(4), theme.Space(4)).TextColor(color)
			}
			ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").SingleLine().TextColor(color)
		})
	})
	if b.Clicked() {
		s.updateDialogOpen = true
	}
}

func (s *viewState) updateSettingRow(c *ui.Context) {
	st := s.currentUpdateState()
	t := tokens(c)
	versionText := tr(c, "update.current_version") + " v" + strings.TrimPrefix(st.CurrentVersion, "v")
	statusText, statusKind := updateSettingsStatusFor(contextLocale(c), st)
	checkingOrBusy := s.updateRPCBusy || st.State == core.UpdateChecking || st.State == core.UpdateDownloading ||
		st.State == core.UpdateVerifying || st.State == core.UpdateApplying
	hasUpdateDetail := st.Release != nil || st.State == core.UpdateReadyToApply || st.State == core.UpdateError

	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Section).Children(func() {
		ui.Column(c).Grow(1).MinWidth(180).Gap(t.Density.Hairline).Children(func() {
			ui.Text(c, tr(c, "update.title")).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, versionText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
				if statusText != "" {
					ui.Text(c, "· "+statusText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(stateColor(c, statusKind))
				}
			})
		})
		ui.Row(c).Shrink(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if button(c, tr(c, "update.action.check")).Disabled(checkingOrBusy).Clicked() {
				s.updateDialogOpen = true
				s.triggerUpdateCheck()
			}
			if updateExternalButton(c, tr(c, "update.prompt.view_changelog")).Clicked() {
				s.openUpdateURL(c, updateChangelogURL(st))
			}
			if hasUpdateDetail {
				if outlineButton(c, tr(c, "update.action.view")).Clicked() {
					s.updateDialogOpen = true
				}
			}
		})
	})
}

func updateExternalButton(c *ui.Context, label string) ui.Element {
	t := tokens(c)
	b := outlineButton(c, "").Label(label).Cursor(ui.CursorPointer)
	applyButtonOpticalPadding(b, t, sizeMD, buttonIconTrailing)
	b.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
			ui.Text(c, label).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).SingleLine()
			ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				components.Icon(c, remixicon.ArrowUpRight).Size(13, 13).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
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
					ui.Text(c, title).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
					ui.Text(c, subtitle).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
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
					ui.Text(c, msg).TextColor(t.Color.FgSecondary)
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
					ui.Text(c, tr(c, "update.dialog.checking_msg")).TextColor(t.Color.FgSecondary)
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
						if button(c, tr(c, "update.action.cancel_download")).Clicked() {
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

func (s *viewState) updateReadyPrompt(c *ui.Context) {
	st := s.currentUpdateState()
	ver := ""
	if st.Release != nil {
		ver = strings.TrimPrefix(st.Release.Version, "v")
	}
	if st.State != core.UpdateReadyToApply || st.Release == nil || s.updateDialogOpen ||
		ver == "" || s.updateReadyPromptDismissedVersion == ver {
		// Keep the empty host so a prompt just dismissed has a parent to
		// leave from.
		ui.Overlay(c, func() {
			ui.Box(c.Key("update-ready-prompt-overlay")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough()
		})
		return
	}
	t := tokens(c)
	promptPad := t.Density.Section
	promptBtnRadius := concentricRadius(t.Radius.Modal, promptPad)
	ui.Overlay(c, func() {
		ui.Box(c.Key("update-ready-prompt-overlay")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().
			AlignItems(ui.End).Justify(ui.End).Padding(t.Density.Section).Children(func() {
			card := applyShadow(
				ui.Column(c.Key("update-ready-prompt")).
					Width(340).MaxWidthPercent(90).
					Padding(promptPad).Gap(t.Density.Stack).Radius(t.Radius.Modal).
					Background(t.Color.Elevated).
					Border(1, t.Color.BorderDefault),
				t.Elevation.LG,
			)
			card.TransformOrigin(1, 1).Transition(exitTransition(motionToast, ui.Motion{Y: 8, Scale: .96, Opacity: 0}))
			edgeEntrance(c, card, 1)
			if card.OverlayShortcut(0, ui.KeyEscape) {
				s.dismissUpdateReadyPrompt(st)
			}
			card.Children(func() {
				ui.Text(c, tr(c, "update.badge.available")).Bold().FontSize(t.Type.CardTitle).TextColor(t.Color.FgPrimary)
				ui.Text(c, trf(c, "update.prompt.ready_body", "version", ver)).
					FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)
				if releaseURL := updateReleaseURL(st.Release); releaseURL != "" {
					notesLabel := tr(c, "update.prompt.view_changelog")
					notesBtn := components.Button(c, "", components.ButtonGhost).
						MinHeight(24).Padding(t.Density.Hairline, t.Density.Tight).
						Radius(promptBtnRadius).AlignSelf(ui.Start).Cursor(ui.CursorPointer).Label(notesLabel)
					notesBtn.Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Hairline).Children(func() {
							ui.Text(c, notesLabel).FontSize(t.Type.Body).
								TextColor(t.Color.Info.Fg).Underline().UnderlineOffset(2)
							components.Icon(c, remixicon.ArrowUpRight).Size(13, 13).TextColor(t.Color.Info.Fg).Role(ui.RoleNone)
						})
					})
					if notesBtn.Clicked() {
						s.openUpdateURL(c, releaseURL)
					}
				}
				ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Stack).Padding(t.Density.Row, 0, 0, 0).Children(func() {
					laterLabel := tr(c, "update.action.later")
					laterBtn := styleButtonSize(c, components.Button(c, "", components.ButtonGhost), sizeMD).Radius(promptBtnRadius).Label(laterLabel)
					laterBtn.Children(func() {
						ui.Text(c, laterLabel).SingleLine().TextColor(t.Color.FgSecondary)
					})
					if laterBtn.Clicked() {
						s.dismissUpdateReadyPrompt(st)
					}
					restartBtn := styleButtonSize(c, components.Button(c, tr(c, "update.action.update_and_restart"), components.ButtonPrimary), sizeMD).
						Radius(promptBtnRadius).Disabled(s.updateRPCBusy)
					if restartBtn.Clicked() {
						if s.effectiveUpdateWorkloads().Any() {
							s.updateDialogOpen = true
						} else {
							s.triggerUpdateApply(false)
						}
					}
				})
			})
		})
	})
}

func (s *viewState) dismissUpdateReadyPrompt(st core.UpdateState) {
	if st.Release != nil {
		if ver := strings.TrimPrefix(st.Release.Version, "v"); ver != "" {
			s.updateReadyPromptDismissedVersion = ver
		}
	}
	s.updateDialogOpen = false
}
