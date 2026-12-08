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
	t := tokens(c)
	if msg.Role == "user" {
		topPad := float32(0)
		if idx > 0 {
			// Gestalt proximity: separate new Q&A turn from previous assistant footer.
			topPad = 12
		}
		ui.Row(c.Key("chat-msg-"+msg.ID)).FillWidth().Justify(ui.End).Padding(topPad, 0, 0, 0).Children(func() {
			ui.Column(c).MaxWidth(580).Padding(8, 13).Radius(14).
				Background(t.Color.AccentSelection).Border(1, t.Color.Accent.Alpha(.12)).Children(func() {
				ui.Text(c, msg.Content).FontSize(t.Type.Body).LineHeight(1.55).TextColor(t.Color.FgPrimary).Selectable()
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
			// motion-22: morph one persistent dot indicator across thinking -> streaming states.
			switch msg.Status {
			case chatStatusThinking:
				dotStatusMorph(c, "chat-msg-dot-"+msg.ID, dots.PatternOrbit, 13, t.Color.Accent, tr(c, "preview.chat.status.thinking"))
				ui.Text(c, tr(c, "preview.chat.status.thinking")).FontSize(t.Type.ShellLabel).TextColor(t.Color.Accent).SingleLine()
			case chatStatusStreaming:
				dotStatusMorph(c, "chat-msg-dot-"+msg.ID, dots.PatternTyping, 13, t.Color.Accent, tr(c, "preview.chat.status.streaming"))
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
				p.renderChatProseBlock(c, fmt.Sprintf("%s-%d", msg.ID, bIdx), blk.Text)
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

func (p *previewSession) renderChatProseBlock(c *ui.Context, key, raw string) {
	t := tokens(c)
	spans := parseChatInlineSpans(c, raw)
	ui.RichText(c.Key("chat-p-"+key), spans...).
		FontSize(t.Type.Body).LineHeight(1.6).TextColor(t.Color.FgPrimary).Selectable()
}

func parseChatInlineSpans(c *ui.Context, raw string) []ui.Span {
	t := tokens(c)
	codeBg := t.Color.Sunken
	if c.Theme().Dark {
		codeBg = t.Color.SurfaceHover
	}
	var spans []ui.Span
	var plain strings.Builder
	flushPlain := func() {
		if plain.Len() > 0 {
			spans = append(spans, ui.Span{Text: plain.String()})
			plain.Reset()
		}
	}
	i := 0
	for i < len(raw) {
		if raw[i] == '`' {
			end := strings.IndexByte(raw[i+1:], '`')
			if end > 0 {
				code := raw[i+1 : i+1+end]
				if !strings.ContainsRune(code, '\n') {
					flushPlain()
					spans = append(spans, ui.Span{
						Text:       code,
						Font:       "monospace",
						Size:       t.Type.Caption,
						Color:      t.Color.FgPrimary,
						Background: codeBg,
						Radius:     4,
						PaddingX:   4,
						PaddingY:   1,
					})
					i += end + 2
					continue
				}
			}
		}
		if i+1 < len(raw) && raw[i] == '*' && raw[i+1] == '*' {
			end := strings.Index(raw[i+2:], "**")
			if end > 0 {
				bold := raw[i+2 : i+2+end]
				if !strings.ContainsRune(bold, '\n') {
					flushPlain()
					spans = append(spans, ui.Span{Text: bold, Weight: 600})
					i += end + 4
					continue
				}
			}
		}
		plain.WriteByte(raw[i])
		i++
	}
	flushPlain()
	if len(spans) == 0 {
		return []ui.Span{{Text: raw}}
	}
	return spans
}

func (p *previewSession) renderChatThinkingBlock(c *ui.Context, msg *chatMessage) {
	t := tokens(c)
	expanded := msg.ThinkingExpanded || msg.Status == chatStatusThinking
	title := tr(c, "preview.chat.thinking.header")
	if msg.Metrics.ThinkingMs > 0 {
		title = trf(c, "preview.chat.thinking.header_timed", "sec", fmt.Sprintf("%.1f", float64(msg.Metrics.ThinkingMs)/1000.0))
	}
	// Compact hugging trigger eliminates the 650px empty bar when collapsed; expanded body uses a clean left quote rail.
	ui.Column(c.Key("chat-think-"+msg.ID)).FillWidth().Gap(t.Density.Tight).Children(func() {
		toggle := ui.Row(c.Key("chat-think-toggle-"+msg.ID)).AlignSelf(ui.Start).MinHeight(28).AlignItems(ui.Center).
			Gap(6).Padding(0, 10).Radius(t.Radius.Control).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
			Role(ui.RoleButton).Focusable().Label(title)
		if msg.Status != chatStatusThinking && toggle.Hovered() {
			toggle.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderDefault)
		}
		if toggle.Clicked() && msg.Status != chatStatusThinking {
			msg.ThinkingExpanded = !msg.ThinkingExpanded
		}
		toggle.Children(func() {
			if msg.Status == chatStatusThinking {
				dotStatusMorph(c, "chat-think-dot-"+msg.ID, dots.PatternOrbit, 12, t.Color.Accent, "")
			} else {
				icon := pick(expanded, remixicon.ChevronDown, remixicon.ChevronRight)
				components.Icon(c, icon).Size(13, 13).Shrink(0).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
			}
			ui.Text(c, title).FontWeight(500).FontSize(t.Type.Caption).FontFeatures("tnum").
				TextColor(t.Color.FgSecondary).SingleLine()
		})

		// motion-12: choreographed expand/collapse with subtle blockquote rail.
		collapseReveal(c, "chat-think-body-"+msg.ID, expanded && strings.TrimSpace(msg.Thinking) != "", 4, func() {
			railCol := pick(msg.Status == chatStatusThinking, t.Color.Accent, t.Color.BorderStrong)
			ui.Row(c).FillWidth().Gap(10).Padding(2, 4, 4, 6).Children(func() {
				ui.Box(c).Width(2).FillHeight().Shrink(0).Radius(1).Background(railCol)
				ui.Text(c, msg.Thinking).FontSize(t.Type.Caption).LineHeight(1.55).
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
	fg := pick(copied, stateScale(c, stateSuccess).Fg, t.Color.FgSecondary)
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

func (p *previewSession) renderChatCodeBlock(c *ui.Context, key string, blk chatContentBlock) {
	t := tokens(c)
	lang := strings.TrimSpace(blk.Lang)
	if lang == "" {
		lang = tr(c, "preview.chat.code.plain")
	}
	ui.Column(c.Key("chat-code-"+key)).FillWidth().Radius(t.Radius.Control).Clip().
		Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Background(t.Color.Sunken).
			Padding(0, 6, 0, 12).Gap(t.Density.Row).Children(func() {
			ui.Text(c, lang).Font("monospace").FontWeight(500).FontSize(t.Type.ShellLabel).
				TextColor(t.Color.FgSecondary).Grow(1).SingleLine()
			p.renderChatCopyAction(c, "code-"+key, tr(c, "preview.chat.action.copy_code"), true)
		})
		cardDivider(c)
		ui.Box(c).FillWidth().Padding(10, 12).Children(func() {
			ui.Text(c, formatChatCodeBody(blk.Text)).Font("monospace").FontSize(t.Type.Caption).
				LineHeight(1.55).TextColor(t.Color.FgPrimary).Selectable()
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
	footer := ui.Row(c.Key("chat-footer-"+msg.ID)).FillWidth().AlignItems(ui.Center).Gap(4)
	// motion-19: shared tooltip group across footer actions eliminates tooltip blink.
	studioTooltipGroup(c, footer, func() {
		if len(parts) > 0 {
			ui.Text(c, strings.Join(parts, " · ")).FontSize(t.Type.ShellLabel).FontFeatures("tnum").
				TextColor(t.Color.FgTertiary).Grow(1).MinWidth(0).SingleLine()
		} else {
			ui.Spacer(c)
		}
		if msg.Content != "" {
			p.renderChatCopyAction(c, "msg-"+msg.ID, tr(c, "preview.chat.action.copy"), true)
		}
		if isLast && !st.isStreaming() {
			transparent := ui.RGBA(0, 0, 0, 0)
			if cardSquareIconButtonR(c, remixicon.RotateCw, tr(c, "preview.chat.action.regenerate"), cardSquareButtonStyle{
				size: 24, rad: t.Radius.SM, iconSize: 13,
				bg: transparent, hoverBg: t.Color.SurfaceHover, pressedBg: t.Color.SurfacePressed,
				border: transparent, hoverBorder: transparent, pressedBorder: transparent,
				fg: t.Color.FgSecondary, hoverFg: t.Color.FgPrimary,
			}).Clicked() {
				p.chatRegenerateLast()
			}
		}
	})
}
