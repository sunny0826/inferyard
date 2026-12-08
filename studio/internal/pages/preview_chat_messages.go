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

func (p *previewSession) renderChatMessage(c *ui.Context, st *previewChatState, msg *chatMessage, isLast bool) {
	t := tokens(c)
	if msg.Role == "user" {
		ui.Row(c.Key("chat-msg-"+msg.ID)).FillWidth().Justify(ui.End).Children(func() {
			ui.Column(c).MaxWidth(600).Padding(10, 14).Radius(t.Radius.Surface).
				Background(t.Color.AccentSelection).Border(1, t.Color.Accent.Alpha(.22)).Children(func() {
				ui.Text(c, msg.Content).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Selectable()
			})
		})
		return
	}

	ui.Column(c.Key("chat-msg-"+msg.ID)).FillWidth().Gap(t.Density.Row).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Text(c, msg.ModelLabel).FontWeight(600).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
			if msg.EngineLabel != "" {
				ui.Text(c, msg.EngineLabel).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
			}
			switch msg.Status {
			case chatStatusThinking:
				dotLoader(c, dots.PatternOrbit, 13, t.Color.Accent, tr(c, "preview.chat.status.thinking"))
				ui.Text(c, tr(c, "preview.chat.status.thinking")).FontSize(t.Type.ShellLabel).TextColor(t.Color.Accent).SingleLine()
			case chatStatusStreaming:
				dotLoader(c, dots.PatternTyping, 13, t.Color.Accent, tr(c, "preview.chat.status.streaming"))
				ui.Text(c, tr(c, "preview.chat.status.streaming")).FontSize(t.Type.ShellLabel).TextColor(t.Color.Accent).SingleLine()
			case chatStatusStopped:
				smBadge(c, tr(c, "preview.chat.status.stopped"), stateNeutral, badgeSoft)
			}
		})

		if msg.Thinking != "" || msg.Status == chatStatusThinking {
			p.renderChatThinkingBlock(c, msg)
		}

		for bIdx, blk := range parseChatBlocks(msg.Content) {
			if !blk.IsCode {
				ui.Text(c.Key(fmt.Sprintf("chat-p-%s-%d", msg.ID, bIdx)), blk.Text).
					FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Selectable()
				continue
			}
			p.renderChatCodeBlock(c, fmt.Sprintf("%s-%d", msg.ID, bIdx), blk)
		}

		if msg.Status == chatStatusError {
			sc := stateScale(c, stateDanger)
			ui.Row(c.Key("chat-err-"+msg.ID)).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Control).
				Background(sc.SubtleBg).Border(1, sc.Border).Children(func() {
				components.Icon(c, remixicon.CircleAlert).Size(15, 15).Shrink(0).TextColor(sc.Fg).Role(ui.RoleNone)
				ui.Text(c, msg.ErrorText).FontSize(t.Type.Caption).TextColor(sc.Fg).Grow(1).MinWidth(160).Selectable()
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
	sunkenColumn(c.Key("chat-think-"+msg.ID), t.Density.Tight, t.Density.Stack, t.Density.Tight, func() {
		toggle := ui.Row(c.Key("chat-think-toggle-"+msg.ID)).FillWidth().AlignItems(ui.Center).Gap(6).
			Role(ui.RoleButton).Focusable().Label(title)
		if toggle.Clicked() && msg.Status != chatStatusThinking {
			msg.ThinkingExpanded = !msg.ThinkingExpanded
		}
		toggle.Children(func() {
			if msg.Status == chatStatusThinking {
				dotLoader(c, dots.PatternOrbit, 12, t.Color.Accent, "")
			} else {
				icon := pick(expanded, remixicon.ChevronDown, remixicon.ChevronRight)
				components.Icon(c, icon).Size(13, 13).Shrink(0).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
			}
			ui.Text(c, title).FontWeight(500).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
			if msg.Status != chatStatusThinking {
				hint := tr(c, pick(expanded, "preview.chat.thinking.collapse", "preview.chat.thinking.expand"))
				ui.Text(c, hint).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
			}
		})
		if expanded && strings.TrimSpace(msg.Thinking) != "" {
			cardDivider(c)
			ui.Text(c, msg.Thinking).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Selectable()
		}
	})
}

func (p *previewSession) renderChatCodeBlock(c *ui.Context, key string, blk chatContentBlock) {
	t := tokens(c)
	lang := strings.TrimSpace(blk.Lang)
	if lang == "" {
		lang = tr(c, "preview.chat.code.plain")
	}
	ui.Column(c.Key("chat-code-"+key)).FillWidth().Radius(t.Radius.Control).Clip().
		Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Background(t.Color.Sunken).Padding(5, 10, 5, 12).Gap(t.Density.Row).Children(func() {
			ui.Text(c, lang).FontWeight(600).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgSecondary).Grow(1).SingleLine()
			if cardGhostIconButton(c, remixicon.Copy, tr(c, "preview.chat.action.copy_code")).Clicked() {
				p.state.enqueueStatusToast(tr(c, "preview.chat.toast.copied"))
			}
		})
		cardDivider(c)
		ui.Box(c).FillWidth().Padding(10, 12).Children(func() {
			ui.Text(c, blk.Text).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Selectable()
		})
	})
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
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		if len(parts) > 0 {
			ui.Text(c, strings.Join(parts, " · ")).FontSize(t.Type.ShellLabel).FontFeatures("tnum").
				TextColor(t.Color.FgTertiary).Grow(1).MinWidth(0).SingleLine()
		} else {
			ui.Spacer(c)
		}
		if msg.Content != "" && cardGhostIconButton(c, remixicon.Copy, tr(c, "preview.chat.action.copy")).Clicked() {
			p.state.enqueueStatusToast(tr(c, "preview.chat.toast.copied"))
		}
		if isLast && !st.isStreaming() && cardGhostIconButton(c, remixicon.RotateCw, tr(c, "preview.chat.action.regenerate")).Clicked() {
			p.chatRegenerateLast()
		}
	})
}
