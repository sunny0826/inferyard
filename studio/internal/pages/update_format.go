package pages

import (
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
	"strings"
	"time"
)

func updateBadgePresentationFor(locale string, st core.UpdateState) (label string, kind stateKind, icon func() *ui.SVG, animated bool) {
	switch st.State {
	case core.UpdateAvailable:
		ver := ""
		if st.Release != nil {
			ver = st.Release.Version
		}
		if ver == "" {
			return l10n.T(locale, "update.badge.available"), stateActive, remixicon.ArrowUp, false
		}
		return l10n.Tf(locale, "update.badge.available_version", "version", ver), stateActive, remixicon.ArrowUp, false
	case core.UpdateDownloading:
		if st.TotalBytes != nil && *st.TotalBytes > 0 && st.DownloadedBytes >= 0 {
			pct := float64(st.DownloadedBytes) * 100 / float64(*st.TotalBytes)
			if pct > 100 {
				pct = 100
			}
			return l10n.Tf(locale, "update.badge.downloading_pct", "pct", fmt.Sprintf("%.0f", pct)), stateActive, remixicon.Download, true
		}
		return l10n.T(locale, "update.badge.downloading"), stateActive, remixicon.Download, true
	case core.UpdateVerifying:
		return l10n.T(locale, "update.badge.verifying"), stateActive, remixicon.RefreshCw, true
	case core.UpdateReadyToApply:
		ver := ""
		if st.Release != nil {
			ver = st.Release.Version
		}
		if ver == "" {
			return l10n.T(locale, "update.badge.ready"), stateSuccess, remixicon.Download, false
		}
		return l10n.Tf(locale, "update.badge.ready_version", "version", ver), stateSuccess, remixicon.Download, false
	case core.UpdateApplying:
		return l10n.T(locale, "update.badge.applying"), stateActive, remixicon.RefreshCw, true
	case core.UpdateError:
		if st.Release != nil {
			return l10n.T(locale, "update.badge.error"), stateDanger, remixicon.CircleAlert, false
		}
		return "", stateNeutral, remixicon.Info, false
	default:
		return "", stateNeutral, remixicon.Info, false
	}
}

func updateSettingsStatusFor(locale string, st core.UpdateState) (string, stateKind) {
	switch st.State {
	case core.UpdateChecking:
		if st.ManualCheck {
			return l10n.T(locale, "update.status.checking"), stateActive
		}
		return "", stateNeutral
	case core.UpdateUpToDate:
		return l10n.T(locale, "update.status.up_to_date"), stateSuccess
	case core.UpdateAvailable:
		if st.Release != nil {
			return l10n.Tf(locale, "update.status.available_version", "version", st.Release.Version), stateActive
		}
		return l10n.T(locale, "update.badge.available"), stateActive
	case core.UpdateDownloading:
		return l10n.Tf(locale, "update.status.downloading", "progress", formatUpdateProgress(st)), stateActive
	case core.UpdateVerifying:
		return l10n.T(locale, "update.status.verifying"), stateActive
	case core.UpdateReadyToApply:
		if st.Release != nil {
			return l10n.Tf(locale, "update.status.ready_version", "version", st.Release.Version), stateSuccess
		}
		return l10n.T(locale, "update.badge.ready"), stateSuccess
	case core.UpdateApplying:
		return l10n.T(locale, "update.status.applying"), stateActive
	case core.UpdateError:
		if st.ErrorMessage != "" {
			return st.ErrorMessage, stateDanger
		}
		return l10n.T(locale, "update.status.check_failed"), stateDanger
	default:
		return "", stateNeutral
	}
}

func isUpdateCheckError(code string) bool {
	switch code {
	case "update_check_failed",
		"update_network_error",
		"update_timeout",
		"update_rate_limited",
		"update_parse_failed",
		"update_invalid_proxy",
		"update_invalid_url",
		"update_version_invalid":
		return true
	default:
		return false
	}
}

func formatUpdateProgress(st core.UpdateState) string {
	done := formatBytes(&st.DownloadedBytes)
	if st.TotalBytes != nil && *st.TotalBytes > 0 {
		done += " / " + formatBytes(st.TotalBytes)
	}
	if st.BytesPerSecond != nil && *st.BytesPerSecond > 0 {
		bps := int64(*st.BytesPerSecond)
		done += " · " + formatBytes(&bps) + "/s"
	}
	return done
}

func formatUpdateWorkloadWarningFor(locale string, w core.UpdateActiveWorkloads) string {
	switch {
	case w.ActiveRuns > 0 && w.ActiveDownloads > 0:
		return l10n.Tf(locale, "update.workload.both", "runs", w.ActiveRuns, "downloads", w.ActiveDownloads)
	case w.ActiveRuns > 0:
		return l10n.Tf(locale, "update.workload.runs_only", "runs", w.ActiveRuns)
	case w.ActiveDownloads > 0:
		return l10n.Tf(locale, "update.workload.downloads_only", "downloads", w.ActiveDownloads)
	default:
		return ""
	}
}

func updateReleaseURL(rel *core.UpdateRelease) string {
	if rel == nil {
		return ""
	}
	raw := strings.TrimSpace(rel.ReleaseURL)
	if strings.HasPrefix(raw, "https://") {
		return raw
	}
	return ""
}

func updateChangelogURL(st core.UpdateState) string {
	if releaseURL := updateReleaseURL(st.Release); releaseURL != "" {
		return releaseURL
	}
	return core.DefaultReleasesURL
}

func formatReleasePublishedDate(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return ""
	}
	return parsed.UTC().Format("2006-01-02")
}

func (s *viewState) updateReadyPrompt(c *ui.Context) {
	st := s.currentUpdateState()
	ver := ""
	if st.Release != nil {
		ver = strings.TrimPrefix(st.Release.Version, "v")
	}
	if st.State != core.UpdateReadyToApply || st.Release == nil || s.updateDialogOpen ||
		ver == "" || s.updateReadyPromptDismissedVersion == ver {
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
				ui.Column(c.Key("update-ready-prompt")).Lang(uiLang(c)).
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
				balancedText(c, tr(c, "update.badge.available")).Bold().FontSize(t.Type.CardTitle).TextColor(t.Color.FgPrimary)
				prettyText(c, trf(c, "update.prompt.ready_body", "version", ver)).
					FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)
				if releaseURL := updateReleaseURL(st.Release); releaseURL != "" {
					notesLabel := tr(c, "update.prompt.view_changelog")
					notesBtn := components.Button(c, "", components.ButtonGhost).
						Shrink(0).MinHeight(24).Padding(t.Density.Hairline, t.Density.Tight).
						Radius(promptBtnRadius).AlignSelf(ui.Start).Cursor(ui.CursorPointer).Label(notesLabel)
					notesBtn.Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Hairline).Children(func() {
							ui.Text(c, notesLabel).FontSize(t.Type.Body).
								TextColor(t.Color.Info.Fg).Underline().UnderlineOffset(2).SingleLine()
							components.Icon(c, remixicon.ArrowUpRight).Size(13, 13).Shrink(0).TextColor(t.Color.Info.Fg).Role(ui.RoleNone)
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

var openUpdatePathFunc = core.OpenPathInOS

func (s *viewState) applyUpdateState(next core.UpdateState) {
	if next.State == "" {
		return
	}
	if s.updateState.State == "" || next.Seq >= s.updateState.Seq {
		s.updateState = next
	}
}

func (s *viewState) triggerUpdateCheck() {
	if s.updateRPCBusy {
		return
	}
	s.updateReadyPromptDismissedVersion = ""
	if s.simulate(previewUpdateCheck{}) {
		return
	}
	checkFn := s.updateCheckFn
	if checkFn == nil && s.service != nil {
		checkFn = s.service.CheckForUpdate
	}
	if checkFn == nil {
		return
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	s.updateRPCBusy = true
	go func() {
		st, _ := checkFn(ctx)
		s.runOnUI(func() {
			s.updateRPCBusy = false
			s.applyUpdateState(st)
		})
	}()
}

func (s *viewState) triggerUpdateStart() {
	s.updateReadyPromptDismissedVersion = ""
	if s.simulate(previewUpdateStart{}) {
		return
	}
	startFn := s.updateStartFn
	if startFn == nil && s.service != nil {
		startFn = s.service.StartOneClickUpdate
	}
	if startFn != nil {
		startFn()
	}
}

func (s *viewState) triggerUpdateCancel() {
	if s.simulate(previewUpdateCancel{}) {
		return
	}
	cancelFn := s.updateCancelFn
	if cancelFn == nil && s.service != nil {
		cancelFn = s.service.CancelUpdate
	}
	if cancelFn != nil {
		s.applyUpdateState(cancelFn())
	}
}

func (s *viewState) triggerUpdateApply(confirmStop bool) {
	if s.updateRPCBusy {
		return
	}
	if s.simulate(previewUpdateApply{confirmStopWorkloads: confirmStop}) {
		return
	}
	applyFn := s.updateApplyFn
	if applyFn == nil && s.service != nil {
		applyFn = s.service.ApplyUpdate
	}
	if applyFn == nil {
		return
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	s.updateRPCBusy = true
	go func() {
		st, err := applyFn(ctx, confirmStop)
		s.runOnUI(func() {
			s.updateRPCBusy = false
			s.applyUpdateState(st)
			if errors.Is(err, core.ErrUpdateWorkloadActive) || st.State == core.UpdateError {
				s.updateDialogOpen = true
			}
		})
	}()
}

func (s *viewState) triggerUpdateRetry() {
	if s.updateRPCBusy {
		return
	}
	if s.simulate(previewUpdateRetry{}) {
		return
	}
	st := s.currentUpdateState()
	if st.Release != nil && st.Release.AssetURL != "" && st.Release.ChecksumsURL != "" && !isUpdateCheckError(st.ErrorCode) {
		s.triggerUpdateStart()
		return
	}
	s.triggerUpdateCheck()
}

func (s *viewState) openUpdateURL(c *ui.Context, rawURL string) {
	rawURL = strings.TrimSpace(rawURL)
	if !strings.HasPrefix(rawURL, "https://") {
		return
	}
	if s.preview != nil {
		s.enqueueStatusToast(tr(c, "update.toast.release_opened_preview"))
		return
	}
	c.OpenURLThen(rawURL, func(err error) {
		if err != nil {
			s.enqueueErrorToast(l10n.TR("update.toast.release_open_failed"))
			return
		}
		s.enqueueStatusToast(l10n.TR("update.toast.release_opened"))
	})
}

func (s *viewState) openUpdatePath(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	if s.preview != nil {
		s.enqueueStatusToast(l10n.TR("update.toast.package_opened_preview"))
		return
	}
	if err := openUpdatePathFunc(path); err != nil {
		s.enqueueErrorToast(l10n.TR("update.toast.package_open_failed"))
		return
	}
	s.enqueueStatusToast(l10n.TR("update.toast.package_opened"))
}
