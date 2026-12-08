//go:build ui_debug && !release

package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func (p *previewSession) renderChatMessage(c *ui.Context, st *previewChatState, msg *chatMessage, idx int, isLast bool) {
	if msg.Role == "user" {
		p.renderChatUserMessage(c, st, msg, idx)
		return
	}
	p.renderChatAssistantMessage(c, st, msg, isLast)
}

func (p *previewSession) renderChatUserMessage(c *ui.Context, st *previewChatState, msg *chatMessage, idx int) {
	t := tokens(c)
	topPad := pick(idx > 0, float32(14), float32(0))
	if st.editingMsgID == msg.ID {
		// assistant-ui EditComposer: inline in-place message editing card.
		ui.Box(c.Key("chat-edit-"+msg.ID)).FillWidth().Padding(topPad, 0, 0, 0).Children(func() {
			card := ui.Column(c).FillWidth().Gap(t.Density.Row).Padding(10, 12).Radius(16).
				Background(t.Color.Surface).Border(1, t.Color.Accent.Alpha(.55))
			applyShadow(card, t.Elevation.XS)
			card.Children(func() {
				studioTextBox(c.Key("chat-edit-input-"+msg.ID), &st.editingDraft, components.TextBoxOptions{Multiline: true}).
					FillWidth().MinHeight(48).MaxHeight(140).Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).
					Label(tr(c, "preview.chat.action.edit"))
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.End).Gap(t.Density.Row).Children(func() {
					outlineButton(c, tr(c, "common.cancel")).OnClick(p.chatCancelEdit)
					primaryButton(c, tr(c, "preview.chat.action.save_send")).
						Disabled(strings.TrimSpace(st.editingDraft) == "").OnClick(p.chatCommitEdit)
				})
			})
		})
		return
	}

	// assistant-ui UserMessage: calm borderless neutral muted pill (bg-muted) with quiet inline actions.
	bubbleBg := pick(c.Theme().Dark, t.Color.SurfaceHover, t.Color.Sunken)
	row := ui.Row(c.Key("chat-msg-"+msg.ID)).FillWidth().AlignItems(ui.Center).Justify(ui.End).
		Gap(6).Padding(topPad, 0, 0, 0)
	studioTooltipGroup(c, row, func() {
		if !st.isStreaming() {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(2).Opacity(pick(row.Hovered(), float32(1), float32(0))).Children(func() {
				p.renderChatCopyAction(c, "user-"+msg.ID, tr(c, "preview.chat.action.copy"), true)
				transparent := ui.RGBA(0, 0, 0, 0)
				if cardSquareIconButtonR(c, remixicon.SlidersHorizontal, tr(c, "preview.chat.action.edit"), cardSquareButtonStyle{
					size: 24, rad: t.Radius.SM, iconSize: 12,
					bg: transparent, hoverBg: t.Color.SurfaceHover, pressedBg: t.Color.SurfacePressed,
					border: transparent, hoverBorder: transparent, pressedBorder: transparent,
					fg: t.Color.FgTertiary, hoverFg: t.Color.FgPrimary,
				}).Clicked() {
					p.chatStartEdit(msg.ID)
				}
			})
		}
		ui.Column(c).MaxWidth(560).Padding(10, 16).Radius(18).Background(bubbleBg).Children(func() {
			ui.Text(c, msg.Content).FontSize(t.Type.Body).LineHeight(1.55).TextColor(t.Color.FgPrimary).Selectable()
		})
	})
}

func (p *previewSession) renderChatAssistantMessage(c *ui.Context, st *previewChatState, msg *chatMessage, isLast bool) {
	t := tokens(c)
	ui.Column(c.Key("chat-msg-"+msg.ID)).FillWidth().Gap(10).Children(func() {
		// Subtle editorial meta line: only prominent while thinking/streaming or when stopped.
		if msg.Status == chatStatusThinking || msg.Status == chatStatusStreaming || msg.Status == chatStatusStopped {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				switch msg.Status {
				case chatStatusThinking:
					dotStatusMorph(c, "chat-msg-dot-"+msg.ID, dots.PatternOrbit, 13, t.Color.Accent, tr(c, "preview.chat.status.thinking"))
					ui.Text(c, tr(c, "preview.chat.status.thinking")).FontSize(t.Type.Caption).TextColor(t.Color.Accent).SingleLine()
				case chatStatusStreaming:
					dotStatusMorph(c, "chat-msg-dot-"+msg.ID, dots.PatternTyping, 13, t.Color.Accent, tr(c, "preview.chat.status.streaming"))
					ui.Text(c, tr(c, "preview.chat.status.streaming")).FontSize(t.Type.Caption).TextColor(t.Color.Accent).SingleLine()
				case chatStatusStopped:
					smBadge(c, tr(c, "preview.chat.status.stopped"), stateNeutral, badgeSoft)
				}
			})
		}

		if msg.Thinking != "" || msg.Status == chatStatusThinking {
			p.renderChatThinkingBlock(c, msg)
		}

		if strings.TrimSpace(msg.Content) != "" {
			p.renderMarkdownBlocks(c, msg.ID, msg.Content)
		}

		if msg.Status == chatStatusError {
			sc := stateScale(c, stateDanger)
			ui.Row(c.Key("chat-err-"+msg.ID)).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack).Radius(10).
				Background(sc.SubtleBg).Border(1, sc.Border).Children(func() {
				components.Icon(c, remixicon.CircleAlert).Size(15, 15).Shrink(0).TextColor(sc.Fg).Role(ui.RoleNone)
				ui.Text(c, msg.ErrorText).FontSize(t.Type.Caption).LineHeight(1.5).TextColor(sc.Fg).Grow(1).MinWidth(160).Selectable()
				inlineButton(c, components.ButtonSecondary, tr(c, "preview.chat.action.retry")).
					OnClick(p.chatRegenerateLast)
			})
		}

		if msg.Status != chatStatusError {
			p.renderChatMessageFooter(c, st, msg, isLast)
		}
	})
}

func (p *previewSession) renderChatThinkingBlock(c *ui.Context, msg *chatMessage) {
	t := tokens(c)
	expanded := msg.ThinkingExpanded || msg.Status == chatStatusThinking
	title := tr(c, "preview.chat.thinking.header")
	if msg.Metrics.ThinkingMs > 0 {
		title = trf(c, "preview.chat.thinking.header_timed", "sec", fmt.Sprintf("%.1f", float64(msg.Metrics.ThinkingMs)/1000.0))
	}
	// assistant-ui Reasoning: borderless calm ghost trigger + thin vertical thread line when expanded.
	ui.Column(c.Key("chat-think-"+msg.ID)).FillWidth().Gap(4).Children(func() {
		toggle := ui.Row(c.Key("chat-think-toggle-"+msg.ID)).AlignSelf(ui.Start).MinHeight(26).AlignItems(ui.Center).
			Gap(5).Padding(0, 6, 0, 2).Radius(t.Radius.SM).
			Role(ui.RoleButton).Focusable().Label(title)
		hovered := msg.Status != chatStatusThinking && toggle.Hovered()
		if hovered {
			toggle.Background(t.Color.SurfaceHover)
		}
		if toggle.Clicked() && msg.Status != chatStatusThinking {
			msg.ThinkingExpanded = !msg.ThinkingExpanded
		}
		fg := pick(hovered, t.Color.FgPrimary, t.Color.FgSecondary)
		toggle.Children(func() {
			if msg.Status == chatStatusThinking {
				dotStatusMorph(c, "chat-think-dot-"+msg.ID, dots.PatternOrbit, 12, t.Color.Accent, "")
			} else {
				icon := pick(expanded, remixicon.ChevronDown, remixicon.ChevronRight)
				components.Icon(c, icon).Size(13, 13).Shrink(0).TextColor(fg).Role(ui.RoleNone)
			}
			ui.Text(c, title).FontWeight(500).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(fg).SingleLine()
		})

		collapseReveal(c, "chat-think-body-"+msg.ID, expanded && strings.TrimSpace(msg.Thinking) != "", 4, func() {
			railCol := pick(msg.Status == chatStatusThinking, t.Color.Accent, t.Color.BorderDefault)
			ui.Row(c).FillWidth().Gap(10).Padding(2, 4, 4, 8).Children(func() {
				ui.Box(c).Width(2).FillHeight().Shrink(0).Radius(1).Background(railCol)
				ui.Text(c, msg.Thinking).FontSize(t.Type.Caption).LineHeight(1.6).
					TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).Selectable()
			})
		})
	})
}

func (p *previewSession) renderChatCopyAction(c *ui.Context, copyKey, label string, compact bool) {
	t := tokens(c)
	copied := p.chatIsCopied(copyKey)
	icon := pick(copied, remixicon.Check, remixicon.Copy)
	tip := pick(copied, tr(c, "preview.chat.action.copied"), label)
	fg := pick(copied, stateScale(c, stateSuccess).Fg, t.Color.FgTertiary)
	var btn ui.Element
	if compact {
		transparent := ui.RGBA(0, 0, 0, 0)
		btn = cardSquareIconButtonR(c, icon, tip, cardSquareButtonStyle{
			size: 24, rad: t.Radius.SM, iconSize: 13,
			bg: transparent, hoverBg: t.Color.SurfaceHover, pressedBg: t.Color.SurfacePressed,
			border: transparent, hoverBorder: transparent, pressedBorder: transparent,
			fg: fg, hoverFg: pick(copied, fg, t.Color.FgPrimary),
		})
	} else {
		btn = cardGhostIconButton(c, icon, tip)
		if copied {
			btn.TextColor(fg)
		}
	}
	if btn.Clicked() {
		p.chatMarkCopied(copyKey)
	}
}

func formatChatCodeBody(raw string) string {
	return strings.ReplaceAll(raw, "\t", "    ")
}

func (p *previewSession) renderChatMessageFooter(c *ui.Context, st *previewChatState, msg *chatMessage, isLast bool) {
	t := tokens(c)
	parts := make([]string, 0, 3)
	if msg.Metrics.TTFTMs != nil {
		parts = append(parts, trf(c, "preview.chat.metric.ttft", "sec", fmt.Sprintf("%.2f", float64(*msg.Metrics.TTFTMs)/1000.0)))
	}
	if msg.Metrics.DecodeTokPerSec != nil {
		parts = append(parts, trf(c, "preview.chat.metric.decode", "rate", fmt.Sprintf("%.1f", *msg.Metrics.DecodeTokPerSec)))
	} else if msg.Metrics.OutputThroughputTokPerSec != nil {
		parts = append(parts, trf(c, "preview.chat.metric.throughput", "rate", fmt.Sprintf("%.1f", *msg.Metrics.OutputThroughputTokPerSec)))
	}
	if msg.Metrics.CompletionTokens > 0 {
		parts = append(parts, trf(c, "preview.chat.metric.tokens", "count", msg.Metrics.CompletionTokens))
	}
	if len(parts) == 0 && msg.Status != chatStatusDone && msg.Status != chatStatusStopped {
		return
	}
	// assistant-ui ActionBar: icons tucked cleanly under the left edge of the reply, telemetry quiet on the right.
	footer := ui.Row(c.Key("chat-footer-"+msg.ID)).FillWidth().AlignItems(ui.Center).Gap(4).Padding(2, 0, 0, 0)
	studioTooltipGroup(c, footer, func() {
		if msg.Content != "" {
			p.renderChatCopyAction(c, "msg-"+msg.ID, tr(c, "preview.chat.action.copy"), true)
		}
		if isLast && !st.isStreaming() {
			transparent := ui.RGBA(0, 0, 0, 0)
			if cardSquareIconButtonR(c, remixicon.RotateCw, tr(c, "preview.chat.action.regenerate"), cardSquareButtonStyle{
				size: 24, rad: t.Radius.SM, iconSize: 13,
				bg: transparent, hoverBg: t.Color.SurfaceHover, pressedBg: t.Color.SurfacePressed,
				border: transparent, hoverBorder: transparent, pressedBorder: transparent,
				fg: t.Color.FgTertiary, hoverFg: t.Color.FgPrimary,
			}).Clicked() {
				p.chatRegenerateLast()
			}
		}
		ui.Spacer(c)
		if len(parts) > 0 {
			ui.Text(c, strings.Join(parts, " · ")).FontSize(t.Type.ShellLabel).FontFeatures("tnum").
				TextColor(t.Color.FgTertiary).SingleLine()
		}
	})
}
