//go:build ui_debug && !release

package pages

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func (p *previewSession) renderPreviewChatNavRow(c *ui.Context) {
	if !p.hasRunningChatTargets() {
		return
	}
	t := tokens(c)
	active := p.previewChatSelected()
	label := tr(c, "preview.chat.nav.label")
	fg := pick(active, t.Color.FgPrimary, t.Color.FgSecondary)
	iconFg := pick(active, t.Color.Accent, t.Color.FgSecondary)
	row := ui.Row(c.Key("nav-chat-preview")).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Inset, t.Density.Row).Radius(t.Radius.Control).
		Role(ui.RoleButton).Focusable().AccessSelected(active).Label(label)
	if active {
		row.Background(t.Color.AccentSelection)
	} else if row.Pressed() || row.Hovered() {
		row.Background(pick(row.Pressed(), t.Color.SurfacePressed, t.Color.SurfaceHover))
		fg, iconFg = t.Color.FgPrimary, t.Color.FgPrimary
	}
	if row.Clicked() {
		p.openChatPreview()
	}
	var txt ui.Element
	row.Children(func() {
		sidebarIconSlot(c, func() { remixicon.Icon(c, remixicon.MessageSquare, 15, iconFg, row) })
		txt = ui.Text(c, label).FontSize(t.Type.Body).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
		if active {
			txt.Bold()
		}
		if p.chat != nil && p.chat.isStreaming() {
			dotLoader(c, dots.PatternTyping, 12, t.Color.Accent, "")
		} else if p.chat != nil && len(p.chat.sessions) > 0 {
			renderSidebarCountPill(c, fmt.Sprintf("%d", len(p.chat.sessions)), false)
		}
	})
	tooltipOnParentIfTruncated(c, row, txt, label, label, t.Type.Body, pick(active, 700, 400))
}

func (p *previewSession) chatHeaderSpec(c *ui.Context) pageHeaderSpec {
	st := p.ensureChatState()
	target := st.activeTarget()
	return pageHeaderSpec{
		title: tr(c, "preview.chat.nav.label"),
		badges: func() {
			// Single unified top chrome: compact model selector right inside header — eliminates second toolbar!
			p.renderChatHeaderModelPicker(c, st, target)
			switch {
			case st.activeSessionStreaming():
				smBadge(c, tr(c, "preview.chat.status.streaming"), stateActive, badgeDot)
			case target != nil && target.IsRemote && target.NeedsTunnel && !target.TunnelOpened:
				smBadge(c, tr(c, "preview.chat.badge.unmapped"), stateWarning, badgeDot)
			}
		},
		actions: func() {
			if target != nil && target.ContextLength > 0 {
				p.renderChatContextPill(c, st, target.ContextLength)
			}
			headerPlainIconButton(c, remixicon.History, tr(c, "preview.chat.action.history")).
				OnClick(func() { st.historyOpen = true })
			headerPlainIconButton(c, remixicon.SlidersHorizontal, tr(c, "preview.chat.action.params")).
				OnClick(func() {
					st.syncParamInputs()
					st.paramsOpen = true
				})
			ui.Box(c).Width(1).Height(16).Shrink(0).Background(tokens(c).Color.BorderSubtle)
			headerPrimaryCTAButton(c, remixicon.Plus, tr(c, "preview.chat.action.new_chat"), "").
				OnClick(p.chatNewSession)
		},
	}
}

func (p *previewSession) renderChatHeaderModelPicker(c *ui.Context, st *previewChatState, target *chatTarget) {
	if len(st.targets) == 0 || target == nil {
		return
	}
	t := tokens(c)
	chosen := st.selectedTargetID
	currentLabel := target.displayLabel(c)
	sel := studioSelect(c.Key("chat-target-select"), &chosen)
	sel.Trigger.Height(t.Control.SM).MinHeight(t.Control.SM).MaxWidth(300).MinWidth(140).
		Padding(0, 26, 0, 10).Radius(t.Radius.Control).
		Label(tr(c, "preview.chat.target.label")).Value(currentLabel).Children(func() {
		ui.Text(c, currentLabel).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
	})
	sel.Popup(func(ui.Element) {
		for _, cand := range st.targets {
			lbl := cand.displayLabel(c)
			sel.Item(cand.ID).Label(lbl).Children(func() {
				ui.Text(c, lbl).FontSize(t.Type.Caption).SingleLine()
			})
		}
	})
	if sel.Trigger.Changed() && chosen != st.selectedTargetID {
		p.chatSelectTarget(chosen)
	}
}

func (p *previewSession) renderChatContextPill(c *ui.Context, st *previewChatState, limit int) {
	t := tokens(c)
	used := st.estimatedContextTokens()
	ratio := min(1.0, float64(used)/float64(max(1, limit)))
	bg, border, fg := t.Color.Sunken, t.Color.BorderSubtle, t.Color.FgSecondary
	switch {
	case ratio >= 0.9:
		sc := stateScale(c, stateDanger)
		bg, border, fg = sc.SubtleBg, sc.Border, sc.Fg
	case ratio >= 0.75:
		sc := stateScale(c, stateWarning)
		bg, border, fg = sc.SubtleBg, sc.Border, sc.Fg
	}
	text := fmt.Sprintf("%s / %s", formatContextK(used), formatContextK(limit))
	meter := ui.Row(c.Key("chat-context-meter")).Shrink(0).Height(24).AlignItems(ui.Center).
		Padding(0, 8).Radius(t.Radius.Full).Background(bg).Border(1, border)
	meter.Children(func() {
		ui.Text(c, text).FontSize(t.Type.ShellDetail).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
	studioTooltip(c, meter, fmt.Sprintf("%s · %s (%.0f%%)", tr(c, "preview.chat.context.label"), text, ratio*100))
}

func (p *previewSession) chatView(c *ui.Context) {
	if !p.hasRunningChatTargets() {
		if p.state != nil {
			p.state.selected = "services"
			p.state.contentView(c)
		}
		return
	}
	st := p.ensureChatState()
	if p.state != nil {
		defer p.state.bindFrameViewState(c)()
		p.state.consumeFeedback(c)
	}
	root := ui.Column(c.Key("chat-preview-root")).Lang(uiLang(c)).Grow(1).MinWidth(0).Fill().
		Padding(sidebar.HeaderHeight(c), 0, 0, 0)
	root.Children(func() {
		p.renderChatMessagesStage(c, st)
		p.renderChatComposer(c, st)
	})
	p.renderChatDrawers(c, st)
	studioToasts(c)
	applyRecede(c, root)
}

func (p *previewSession) renderChatMessagesStage(c *ui.Context, st *previewChatState) {
	t := tokens(c)
	sess, target := st.activeSession(), st.activeTarget()
	if st.autoFollow {
		st.scroll.ScrollTo(0, math.MaxFloat32, ui.Animation{})
		st.autoFollow = false
	}
	ui.Box(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Scroll(c.Key("chat-messages-scroll-"+st.activeSessionID)).Fill().TrackScroll(&st.scroll).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(760).AlignSelf(ui.Center).
				Padding(t.Density.Section, t.Density.Page, t.Density.Section+12, t.Density.Page).Gap(12).Children(func() {
				needTunnel := target != nil && target.IsRemote && target.NeedsTunnel && !target.TunnelOpened
				collapseReveal(c, "chat-remote-tunnel-reveal", needTunnel, t.Density.Tight, func() {
					if target != nil {
						p.renderChatRemoteTunnelNotice(c, target)
					}
				})
				compactNoticeReveal(c, "chat-bench-busy-reveal", target != nil && target.BusyBenchmark,
					t.Density.Tight, stateWarning, tr(c, "preview.chat.notice.benchmark_busy"))

				if sess == nil || len(sess.Messages) == 0 {
					p.renderChatReadyEmpty(c, target)
					return
				}
				for idx := range sess.Messages {
					isLast := idx == len(sess.Messages)-1
					p.renderChatMessage(c, st, &sess.Messages[idx], idx, isLast)
				}
			})
		})

		// design-7: subtle top fade inset from scrollbar when scrolled down.
		if st.scroll.Y > 4 {
			ui.Box(c).Absolute().Top(0).Left(0).Right(14).Height(18).PassThrough().
				Gradient(t.Color.Canvas, t.Color.Canvas.Alpha(0), 180)
		}

		// assistant-ui ThreadScrollToBottom: compact 32x32 floating circle above composer.
		awayFromBottom := st.scroll.MaxY > 72 && (st.scroll.MaxY-st.scroll.Y) > 72
		if awayFromBottom {
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(10).Justify(ui.Center).PassThrough().Children(func() {
				btn := ui.ButtonBase(c.Key("chat-scroll-bottom")).Size(32, 32).AlignItems(ui.Center).Justify(ui.Center).
					Radius(t.Radius.Full).Background(t.Color.Elevated).Border(1, t.Color.BorderDefault).
					Label(tr(c, "preview.chat.action.scroll_bottom"))
				applyShadow(btn, t.Elevation.XS)
				if btn.Hovered() {
					btn.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderStrong)
				}
				if btn.Clicked() {
					p.chatScrollToBottom()
				}
				btn.Children(func() {
					components.Icon(c, remixicon.ChevronDown).Size(15, 15).TextColor(t.Color.FgPrimary).Role(ui.RoleNone)
				})
				studioTooltip(c, btn, tr(c, "preview.chat.action.scroll_bottom"))
			})
		}
	})
}

func (p *previewSession) renderChatRemoteTunnelNotice(c *ui.Context, target *chatTarget) {
	t := tokens(c)
	sc := stateScale(c, stateWarning)
	ui.Row(c.Key("chat-remote-tunnel-banner")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack).Radius(12).
		Background(sc.SubtleBg).Border(1, sc.Border).Children(func() {
		components.Icon(c, remixicon.Link).Size(15, 15).Shrink(0).TextColor(sc.Fg).Role(ui.RoleNone)
		prettyText(c, trf(c, "preview.chat.notice.remote_unmapped", "machine", target.MachineName)).
			FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(180)
		tactileLabeledButton(c, labeledActionPrimary, remixicon.Link, tr(c, "preview.chat.action.open_tunnel")).
			OnClick(p.chatOpenRemoteTunnel)
	})
}

func (p *previewSession) renderChatReadyEmpty(c *ui.Context, target *chatTarget) {
	t := tokens(c)
	// assistant-ui ThreadWelcome: spacious greeting + 2x2 suggestion cards.
	ui.Column(c.Key("chat-empty-ready")).FillWidth().Gap(24).Padding(48, 0, 0, 0).Children(func() {
		if target != nil {
			headingKey := pick(target.ready(), "preview.chat.empty.ready_heading", "preview.chat.empty.pending_heading")
			vStack(c, 6, func() {
				ui.Text(c, trf(c, headingKey, "model", target.ModelName)).FontWeight(600).
					FontSize(t.Type.PageTitle).TextColor(t.Color.FgPrimary)
				ui.Text(c, trf(c, "preview.chat.empty.ready_meta", "engine", target.EngineName, "ctx", formatContextK(target.ContextLength))).
					FontSize(t.Type.Body).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
			})
		}
		starters := []struct{ titleKey, promptKey string }{
			{"preview.chat.starter.code_title", "preview.chat.starter.code_prompt"},
			{"preview.chat.starter.table_title", "preview.chat.starter.table_prompt"},
			{"preview.chat.starter.json_title", "preview.chat.starter.json_prompt"},
			{"preview.chat.starter.summary_title", "preview.chat.starter.summary_prompt"},
		}
		cols := 2
		if w, _ := c.Size(); w > 0 && w < 620 {
			cols = 1
		}
		disabled := target == nil || !target.ready() || p.chat.isStreaming()
		ui.Grid(c).FillWidth().Columns(cols).Gap(10).Children(func() {
			for i, item := range starters {
				prompt := tr(c, item.promptKey)
				card := ui.Column(c.Key(fmt.Sprintf("chat-starter-%d", i))).FillWidth().MinWidth(0).
					Gap(4).Padding(13, 15).Radius(14).
					Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).
					Role(ui.RoleButton).Focusable().Disabled(disabled).Label(tr(c, item.titleKey))
				if !disabled && card.Pressed() {
					card.Background(t.Color.SurfacePressed).Border(1, t.Color.BorderStrong)
				} else if !disabled && card.Hovered() {
					card.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderDefault)
				}
				if !disabled && card.Clicked() {
					p.chatSendPrompt(prompt)
				}
				card.Children(func() {
					ui.Text(c, tr(c, item.titleKey)).FontWeight(600).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
					ui.Text(c, prompt).FontSize(t.Type.Caption).LineHeight(1.45).TextColor(t.Color.FgSecondary)
				})
			}
		})
	})
}
