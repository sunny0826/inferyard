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

	// assistant-ui floating rounded-3xl pill composer with native Switch + circular 32x32 Send/Stop trigger.
	ui.Box(c).FillWidth().Shrink(0).Padding(4, t.Density.Page, 16, t.Density.Page).Children(func() {
		composer := ui.Column(c.Key("chat-composer")).FillWidth().MaxWidth(760).AlignSelf(ui.Center).
			Gap(8).Padding(12, 12, 10, 16).Radius(20).Background(t.Color.Surface)
		focused := !inputDisabled && composer.FocusWithin()
		borderCol := pick(focused, t.Color.Accent.Alpha(.58), t.Color.BorderDefault)
		if c.Preferences().HighContrast {
			borderCol = pick(focused, t.Color.Accent, t.Color.BorderStrong)
		}
		composer.Border(1, borderCol)
		applyShadow(composer, t.Elevation.XS)

		composer.Children(func() {
			box := studioTextBox(c.Key("chat-composer-input"), &st.draft, components.TextBoxOptions{
				Multiline: true,
			}).FillWidth().MinHeight(36).MaxHeight(160).Disabled(inputDisabled).
				Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).Padding(0, 2).
				Placeholder(tr(c, "preview.chat.composer.placeholder")).
				Label(tr(c, "preview.chat.composer.placeholder"))
			box.OnShortcut(ui.Cmd, ui.KeyEnter, func() {
				if canSend {
					p.chatSendPrompt(st.draft)
				}
			})

			toolbar := ui.Row(c.Key("chat-composer-toolbar")).FillWidth().AlignItems(ui.Center).Gap(8)
			studioTooltipGroup(c, toolbar, func() {
				if sess != nil {
					components.Switch(c.Key("chat-thinking-switch"), &sess.Params.ThinkingMode, tr(c, "preview.chat.thinking.label"))
					ui.Box(c).Width(1).Height(14).Shrink(0).Background(t.Color.BorderSubtle)
					summary := trf(c, "preview.chat.composer.params_chip",
						"temp", fmt.Sprintf("%.2g", sess.Params.Temperature),
						"max", sess.Params.MaxTokens)
					chip := ui.Row(c.Key("chat-composer-params")).Height(26).AlignItems(ui.Center).Gap(5).
						Padding(0, 8).Radius(t.Radius.Full).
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
							size: 26, rad: t.Radius.Full, iconSize: 13,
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
					bg := pick(canSend, t.Color.FgPrimary, t.Color.Sunken)
					fg := pick(canSend, t.Color.Surface, t.Color.FgTertiary)
					btn := ui.ButtonBase(c.Key("chat-send-circle")).Size(32, 32).Shrink(0).
						Radius(t.Radius.Full).AlignItems(ui.Center).Justify(ui.Center).
						Background(bg).Disabled(!canSend).Label(tr(c, "preview.chat.action.send"))
					if canSend && btn.Hovered() {
						btn.Opacity(0.86)
					}
					if canSend && btn.Clicked() {
						p.chatSendPrompt(st.draft)
					}
					btn.Children(func() {
						components.Icon(c, remixicon.ArrowUp).Size(15, 15).TextColor(fg).Role(ui.RoleNone)
					})
					studioTooltip(c, btn, sendTip)
				} else {
					stopTip := tr(c, "preview.chat.action.stop")
					btn := ui.ButtonBase(c.Key("chat-stop-circle")).Size(32, 32).Shrink(0).
						Radius(t.Radius.Full).AlignItems(ui.Center).Justify(ui.Center).
						Background(t.Color.FgPrimary).Label(stopTip)
					if btn.Hovered() {
						btn.Opacity(0.86)
					}
					if btn.Clicked() {
						p.chatStopStream()
					}
					btn.Children(func() {
						components.Icon(c, remixicon.Square).Size(12, 12).TextColor(t.Color.Surface).Role(ui.RoleNone)
					})
					studioTooltip(c, btn, stopTip)
				}
			})
		})
	})
}
