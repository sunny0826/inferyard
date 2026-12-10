package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func (s *viewState) renderChatMessage(c *ui.Context, msg *core.ChatMessage, idx int, isLast bool) {
	if msg.Role == "user" {
		s.renderChatUserMessage(c, msg, idx)
		return
	}
	s.renderChatAssistantMessage(c, msg, isLast)
}

func (s *viewState) renderChatUserMessage(c *ui.Context, msg *core.ChatMessage, idx int) {
	t := tokens(c)
	topPad := pick(idx > 0, float32(14), float32(0))
	msgTr := sizeHeightTransition(c)
	if motionAnimated(c) {
		msgTr.Position = true
	}
	ui.Column(c.Key("chat-msg-"+msg.ID)).FillWidth().MinWidth(0).Padding(topPad, 0, 0, 0).
		Transition(msgTr).Children(func() {
		if s.chat.editingMsgID == msg.ID {
			card := ui.Column(c.Key("chat-edit-"+msg.ID)).FillWidth().Gap(t.Density.Row).Padding(10, 12).Radius(16).
				Background(t.Color.Surface).Border(1, t.Color.Accent.Alpha(.55))
			applyShadow(card, t.Elevation.XS)
			card.Children(func() {
				studioTextBox(c.Key("chat-edit-input-"+msg.ID), &s.chat.editingDraft, components.TextBoxOptions{Multiline: true}).
					FillWidth().MinHeight(48).MaxHeight(140).Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).
					Label(tr(c, "chat.action.edit"))
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.End).Gap(t.Density.Row).Children(func() {
					outlineButton(c, tr(c, "common.cancel")).OnClick(s.chatCancelEdit)
					primaryButton(c, tr(c, "chat.action.save_send")).
						Disabled(strings.TrimSpace(s.chat.editingDraft) == "").OnClick(s.chatCommitEdit)
				})
			})
			return
		}

		bubbleBg := pick(c.Theme().Dark, t.Color.SurfaceHover, t.Color.Sunken)
		row := ui.Row(c.Key("chat-user-row-"+msg.ID)).FillWidth().MinWidth(0).AlignItems(ui.Center).Justify(ui.End).Gap(6)
		studioTooltipGroup(c, row, func() {
			streaming := s.chatIsStreaming()
			actions := ui.Row(c.Key("chat-user-actions-"+msg.ID)).Width(50).MinHeight(24).Shrink(0).
				AlignItems(ui.Center).Justify(ui.End).Gap(2)
			if streaming {
				actions.Opacity(0).PassThrough()
			} else {
				actions.Opacity(pick(row.Hovered(), float32(1), float32(0))).Children(func() {
					s.renderChatCopyAction(c, "user-"+msg.ID, tr(c, "chat.action.copy"), msg.Content, true)
					transparent := ui.RGBA(0, 0, 0, 0)
					if cardSquareIconButtonR(c, remixicon.SlidersHorizontal, tr(c, "chat.action.edit"), cardSquareButtonStyle{
						size: 24, rad: t.Radius.SM, iconSize: 12,
						bg: transparent, hoverBg: t.Color.SurfaceHover, pressedBg: t.Color.SurfacePressed,
						border: transparent, hoverBorder: transparent, pressedBorder: transparent,
						fg: t.Color.FgTertiary, hoverFg: t.Color.FgPrimary,
					}).Clicked() {
						s.chatStartEdit(msg.ID)
					}
				})
			}
			ui.Column(c).MinWidth(0).Shrink(1).MaxWidth(560).Padding(10, 16).Radius(18).Background(bubbleBg).Children(func() {
				ui.Text(c, msg.Content).FontSize(t.Type.Body).LineHeight(1.55).TextColor(t.Color.FgPrimary).MinWidth(0).Selectable()
			})
		})
	})
}

func (s *viewState) renderChatAssistantMessage(c *ui.Context, msg *core.ChatMessage, isLast bool) {
	t := tokens(c)
	msgTr := sizeHeightTransition(c)
	if motionAnimated(c) {
		msgTr.Position = true
	}
	ui.Column(c.Key("chat-msg-"+msg.ID)).FillWidth().Gap(10).Transition(msgTr).Children(func() {
		showStatus := msg.Status == core.ChatStatusThinking || msg.Status == core.ChatStatusStreaming || msg.Status == core.ChatStatusStopped
		collapseReveal(c, "chat-status-"+msg.ID, showStatus, 0, func() {
			ui.Row(c).FillWidth().MinHeight(badgeRowMinHeight(c)).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				switch msg.Status {
				case core.ChatStatusThinking:
					dotStatusMorph(c, "chat-msg-dot-"+msg.ID, dots.PatternOrbit, 13, t.Color.Accent, tr(c, "chat.status.thinking"))
					ui.Text(c, tr(c, "chat.status.thinking")).FontSize(t.Type.Caption).TextColor(t.Color.Accent).SingleLine()
				case core.ChatStatusStreaming:
					dotStatusMorph(c, "chat-msg-dot-"+msg.ID, dots.PatternTyping, 13, t.Color.Accent, tr(c, "chat.status.streaming"))
					ui.Text(c, tr(c, "chat.status.streaming")).FontSize(t.Type.Caption).TextColor(t.Color.Accent).SingleLine()
				case core.ChatStatusStopped:
					smBadge(c, tr(c, "chat.status.stopped"), stateNeutral, badgeSoft)
				}
			})
		})

		if msg.Thinking != "" || msg.Status == core.ChatStatusThinking {
			s.renderChatThinkingBlock(c, msg)
		}

		if strings.TrimSpace(msg.Content) != "" {
			ui.Column(c.Key("chat-content-"+msg.ID)).FillWidth().MinWidth(0).Gap(10).
				Transition(siblingPositionTransition(c)).Children(func() {
				s.renderChatMarkdownBlocks(c, msg.ID, msg.Content)
			})
		}

		collapseReveal(c, "chat-err-reveal-"+msg.ID, msg.Status == core.ChatStatusError, 0, func() {
			sc := stateScale(c, stateDanger)
			ui.Row(c.Key("chat-err-"+msg.ID)).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack).Radius(10).
				Background(sc.SubtleBg).Border(1, sc.Border).Children(func() {
				components.Icon(c, remixicon.CircleAlert).Size(15, 15).Shrink(0).TextColor(sc.Fg).Role(ui.RoleNone)
				ui.Text(c, msg.ErrorText).FontSize(t.Type.Caption).LineHeight(1.5).TextColor(sc.Fg).Grow(1).MinWidth(160).Selectable()
				if isLast && !s.chatIsStreaming() {
					inlineButton(c, components.ButtonSecondary, tr(c, "chat.action.retry")).
						OnClick(s.chatRegenerateLast)
				}
			})
		})

		if msg.Status != core.ChatStatusError {
			s.renderChatMessageFooter(c, msg, isLast)
		}
	})
}

func (s *viewState) renderChatThinkingBlock(c *ui.Context, msg *core.ChatMessage) {
	t := tokens(c)
	expanded := s.chatThinkingExpanded(msg.ID) || msg.Status == core.ChatStatusThinking
	title := tr(c, "chat.thinking.header")
	if msg.Metrics.ThinkingMs > 0 {
		title = trf(c, "chat.thinking.header_timed", "sec", fmt.Sprintf("%.1f", float64(msg.Metrics.ThinkingMs)/1000.0))
	}
	ui.Column(c.Key("chat-think-"+msg.ID)).FillWidth().Gap(4).Transition(siblingPositionTransition(c)).Children(func() {
		toggle := ui.Row(c.Key("chat-think-toggle-"+msg.ID)).AlignSelf(ui.Start).MinHeight(26).AlignItems(ui.Center).
			Gap(5).Padding(0, 6, 0, 2).Radius(t.Radius.SM).
			Role(ui.RoleButton).Focusable().Label(title)
		hovered := msg.Status != core.ChatStatusThinking && toggle.Hovered()
		if hovered {
			toggle.Background(t.Color.SurfaceHover)
		}
		if toggle.Clicked() && msg.Status != core.ChatStatusThinking {
			s.toggleChatThinkingExpanded(msg.ID)
		}
		fg := pick(hovered, t.Color.FgPrimary, t.Color.FgSecondary)
		toggle.Children(func() {
			ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if msg.Status == core.ChatStatusThinking {
					dotStatusMorph(c, "chat-think-dot-"+msg.ID, dots.PatternOrbit, 12, t.Color.Accent, "")
				} else {
					icon := pick(expanded, remixicon.ChevronDown, remixicon.ChevronRight)
					components.Icon(c, icon).Size(13, 13).Shrink(0).TextColor(fg).Role(ui.RoleNone)
				}
			})
			ui.Text(c, title).FontWeight(500).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(fg).SingleLine()
		})

		collapseReveal(c, "chat-think-body-"+msg.ID, expanded && strings.TrimSpace(msg.Thinking) != "", 4, func() {
			railCol := pick(msg.Status == core.ChatStatusThinking, t.Color.Accent, t.Color.BorderDefault)
			ui.Row(c).FillWidth().Gap(10).Padding(2, 4, 4, 8).Children(func() {
				ui.Box(c).Width(2).FillHeight().Shrink(0).Radius(1).Background(railCol)
				ui.Text(c, msg.Thinking).FontSize(t.Type.Caption).LineHeight(1.6).
					TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).Selectable()
			})
		})
	})
}

func (s *viewState) renderChatCopyAction(c *ui.Context, copyKey, label, text string, compact bool) {
	t := tokens(c)
	copied := s.chatIsCopied(copyKey)
	icon := pick(copied, remixicon.Check, remixicon.Copy)
	tip := pick(copied, tr(c, "chat.action.copied"), label)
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
		s.chatCopyText(c, copyKey, text)
	}
}

func (s *viewState) renderChatMessageFooter(c *ui.Context, msg *core.ChatMessage, isLast bool) {
	t := tokens(c)
	parts := make([]string, 0, 3)
	if msg.Metrics.TTFTMs != nil {
		parts = append(parts, trf(c, "chat.metric.ttft", "sec", fmt.Sprintf("%.2f", float64(*msg.Metrics.TTFTMs)/1000.0)))
	}
	if msg.Metrics.DecodeTokPerSec != nil {
		parts = append(parts, trf(c, "chat.metric.decode", "rate", fmt.Sprintf("%.1f", *msg.Metrics.DecodeTokPerSec)))
	} else if msg.Metrics.OutputThroughputTokPerSec != nil {
		parts = append(parts, trf(c, "chat.metric.throughput", "rate", fmt.Sprintf("%.1f", *msg.Metrics.OutputThroughputTokPerSec)))
	}
	if msg.Metrics.CompletionTokens > 0 {
		parts = append(parts, trf(c, "chat.metric.tokens", "count", msg.Metrics.CompletionTokens))
	}
	footer := ui.Row(c.Key("chat-footer-"+msg.ID)).FillWidth().MinWidth(0).MinHeight(26).
		AlignItems(ui.Center).Gap(4).Padding(2, 0, 0, 0).
		Transition(siblingPositionTransition(c))
	studioTooltipGroup(c, footer, func() {
		if msg.Content != "" {
			s.renderChatCopyAction(c, "msg-"+msg.ID, tr(c, "chat.action.copy"), msg.Content, true)
		}
		if isLast && !s.chatIsStreaming() {
			transparent := ui.RGBA(0, 0, 0, 0)
			if cardSquareIconButtonR(c, remixicon.RotateCw, tr(c, "chat.action.regenerate"), cardSquareButtonStyle{
				size: 24, rad: t.Radius.SM, iconSize: 13,
				bg: transparent, hoverBg: t.Color.SurfaceHover, pressedBg: t.Color.SurfacePressed,
				border: transparent, hoverBorder: transparent, pressedBorder: transparent,
				fg: t.Color.FgTertiary, hoverFg: t.Color.FgPrimary,
			}).Clicked() {
				s.chatRegenerateLast()
			}
		}
		ui.Spacer(c)
		if len(parts) > 0 {
			metricsText := strings.Join(parts, " · ")
			mEl := ui.Text(c, metricsText).FontSize(t.Type.ShellLabel).FontFeatures("tnum").
				TextColor(t.Color.FgTertiary).Shrink(1).MinWidth(0).SingleLine()
			studioTooltipIfTruncated(c, mEl, metricsText, metricsText, t.Type.ShellLabel, false)
		}
	})
}
