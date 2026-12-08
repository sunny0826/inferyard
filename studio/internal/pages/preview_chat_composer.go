//go:build ui_debug && !release

package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func (p *previewSession) renderChatComposer(c *ui.Context, st *previewChatState) {
	if len(st.targets) == 0 {
		return
	}
	t := tokens(c)
	sess, target := st.activeSession(), st.activeTarget()
	canSend := target != nil && target.ready() && strings.TrimSpace(st.draft) != "" && !st.isStreaming()
	inputDisabled := target == nil || !target.ready()

	ui.Box(c).FillWidth().Shrink(0).Padding(t.Density.Tight, t.Density.Page, t.Density.Stack, t.Density.Page).Children(func() {
		// design-1 + design-2: unified outer composer surface with focus-within accent ring and concentric inner controls.
		composer := ui.Column(c.Key("chat-composer")).FillWidth().MaxWidth(820).AlignSelf(ui.Center).
			Gap(6).Padding(8, 10, 8, 12).Radius(t.Radius.Surface).Background(t.Color.Surface)
		focused := !inputDisabled && composer.FocusWithin()
		borderCol := pick(focused, t.Color.Accent.Alpha(.65), t.Color.BorderDefault)
		if c.Preferences().HighContrast {
			borderCol = pick(focused, t.Color.Accent, t.Color.BorderStrong)
		}
		composer.Border(1, borderCol)
		applyShadow(composer, t.Elevation.XS)

		composer.Children(func() {
			box := studioTextBox(c.Key("chat-composer-input"), &st.draft, components.TextBoxOptions{
				Multiline: true,
			}).FillWidth().MinHeight(38).MaxHeight(140).Disabled(inputDisabled).
				Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).Padding(2, 2).
				Placeholder(tr(c, "preview.chat.composer.placeholder")).
				Label(tr(c, "preview.chat.composer.placeholder"))
			box.OnShortcut(ui.Cmd, ui.KeyEnter, func() {
				if canSend {
					p.chatSendPrompt(st.draft)
				}
			})

			toolbar := ui.Row(c.Key("chat-composer-toolbar")).FillWidth().AlignItems(ui.Center).Gap(6)
			// motion-19: share one tooltip surface across adjacent composer controls.
			studioTooltipGroup(c, toolbar, func() {
				if sess != nil {
					summary := trf(c, "preview.chat.composer.params_chip",
						"temp", fmt.Sprintf("%.2g", sess.Params.Temperature),
						"max", sess.Params.MaxTokens)
					// Quiet secondary chip (regular weight, FgSecondary) so it doesn't compete with Send CTA.
					chip := ui.Row(c.Key("chat-composer-params")).Height(26).AlignItems(ui.Center).Gap(5).
						Padding(0, 8).Radius(concentricRadius(t.Radius.Surface, 4)).
						Role(ui.RoleButton).Focusable().Label(tr(c, "preview.chat.action.params"))
					if chip.Pressed() {
						chip.Background(t.Color.SurfacePressed)
					} else if chip.Hovered() {
						chip.Background(t.Color.SurfaceHover)
					}
					if chip.Clicked() {
						st.syncParamInputs()
						st.paramsOpen = true
					}
					chip.Children(func() {
						fg := pick(chip.Hovered() || chip.Pressed(), t.Color.FgPrimary, t.Color.FgSecondary)
						components.Icon(c, remixicon.SlidersHorizontal).Size(12, 12).Shrink(0).TextColor(fg).Role(ui.RoleNone)
						ui.Text(c, summary).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(fg).SingleLine()
					})
					studioTooltip(c, chip, tr(c, "preview.chat.action.params"))

					if len(sess.Messages) > 0 && !st.isStreaming() {
						transparent := ui.RGBA(0, 0, 0, 0)
						if cardSquareIconButtonR(c, remixicon.Trash, tr(c, "preview.chat.action.clear"), cardSquareButtonStyle{
							size: 26, rad: concentricRadius(t.Radius.Surface, 4), iconSize: 13,
							bg: transparent, hoverBg: t.Color.SurfaceHover, pressedBg: t.Color.SurfacePressed,
							border: transparent, hoverBorder: transparent, pressedBorder: transparent,
							fg: t.Color.FgTertiary, hoverFg: t.Color.FgPrimary,
						}).Clicked() {
							p.chatClearActiveSession()
						}
					}
				}
				ui.Spacer(c)
				if !st.isStreaming() {
					sendTip := tr(c, "preview.chat.action.send") + " (" + ui.ShortcutText(ui.Cmd, ui.KeyEnter) + ")"
					if canSend {
						ui.Text(c, ui.ShortcutText(ui.Cmd, ui.KeyEnter)).FontSize(t.Type.ShellDetail).
							TextColor(t.Color.FgTertiary).SingleLine()
						primaryIconButton(c, remixicon.ArrowUp, sendTip).
							Label(tr(c, "preview.chat.action.send")).
							OnClick(func() { p.chatSendPrompt(st.draft) })
					} else {
						// Quiet recessed disabled send icon — avoids bulky dull gray slab.
						dis := ui.ButtonBase(c.Key("chat-send-disabled")).Size(28, 28).Shrink(0).
							Radius(concentricRadius(t.Radius.Surface, 4)).AlignItems(ui.Center).Justify(ui.Center).
							Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
							Disabled(true).Label(tr(c, "preview.chat.action.send"))
						dis.Children(func() {
							components.Icon(c, remixicon.ArrowUp).Size(14, 14).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
						})
						studioTooltip(c, dis, sendTip)
					}
				} else {
					tactileLabeledButton(c, labeledActionQuietDanger, remixicon.Square, tr(c, "preview.chat.action.stop")).
						OnClick(p.chatStopStream)
				}
			})
		})
	})
}
