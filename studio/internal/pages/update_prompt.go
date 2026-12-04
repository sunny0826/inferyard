package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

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
