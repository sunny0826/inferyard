package pages

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func (s *viewState) renderChatNavRow(c *ui.Context) {
	if !s.hasRunningChatTargets() {
		return
	}
	t := tokens(c)
	active := !s.previewSubViewActive() && canonicalPageID(s.selected) == "chat"
	label := tr(c, "chat.nav.label")
	fg := pick(active, t.Color.FgPrimary, t.Color.FgSecondary)
	iconFg := pick(active, t.Color.Accent, t.Color.FgSecondary)
	row := ui.Row(c.Key("nav-chat")).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Inset, t.Density.Row).Radius(t.Radius.Control).
		Role(ui.RoleButton).Focusable().AccessSelected(active).Label(label)
	if active {
		row.Background(t.Color.AccentSelection)
	} else if row.Pressed() || row.Hovered() {
		row.Background(pick(row.Pressed(), t.Color.SurfacePressed, t.Color.SurfaceHover))
		fg, iconFg = t.Color.FgPrimary, t.Color.FgPrimary
	}
	if row.Clicked() {
		s.pendingDestructive = destructiveRequest{}
		s.selectPage("chat")
	}
	var txt ui.Element
	row.Children(func() {
		sidebarIconSlot(c, func() { remixicon.Icon(c, remixicon.MessageSquare, 15, iconFg, row) })
		txt = ui.Text(c, label).FontSize(t.Type.Body).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
		if active {
			txt.Bold()
		}
		if s.chatIsStreaming() {
			dotLoader(c, dots.PatternTyping, 12, t.Color.Accent, "")
		} else if len(s.chat.sessions) > 0 {
			renderSidebarCountPill(c, fmt.Sprintf("%d", len(s.chat.sessions)), false)
		}
	})
	tooltipOnParentIfTruncated(c, row, txt, label, label, t.Type.Body, pick(active, 700, 400))
}

func (s *viewState) chatPageHeader(c *ui.Context) pageHeaderSpec {
	targets := s.chatTargets()
	target := s.activeChatTarget()
	return pageHeaderSpec{
		title: tr(c, "chat.nav.label"),
		badges: func() {
			s.renderChatHeaderModelPicker(c, targets, target)
			switch {
			case s.chatActiveSessionStreaming():
				smBadge(c, tr(c, "chat.status.streaming"), stateActive, badgeDot)
			case target != nil && target.IsRemote && target.NeedsTunnel && !target.TunnelOpened:
				smBadge(c, tr(c, "chat.badge.unmapped"), stateWarning, badgeDot)
			}
		},
		actions: func() {
			if target != nil && target.ContextLength > 0 {
				s.renderChatContextPill(c, target.ContextLength)
			}
			headerPlainIconButton(c, remixicon.History, tr(c, "chat.action.history")).
				OnClick(func() { s.chat.historyOpen = true })
			headerPlainIconButton(c, remixicon.SlidersHorizontal, tr(c, "chat.action.params")).
				OnClick(func() {
					s.syncChatParamInputs()
					s.chat.paramsOpen = true
				})
			ui.Box(c).Width(1).Height(16).Shrink(0).Background(tokens(c).Color.BorderSubtle)
			headerPrimaryCTAButton(c, remixicon.Plus, tr(c, "chat.action.new_chat"), "").
				OnClick(s.chatNewSession)
		},
	}
}

func (s *viewState) renderChatHeaderModelPicker(c *ui.Context, targets []chatTarget, target *chatTarget) {
	if len(targets) == 0 || target == nil {
		return
	}
	t := tokens(c)
	chosen := s.chat.selectedTargetID
	currentLabel := target.displayLabel(c)
	sel := studioSelect(c.Key("chat-target-select"), &chosen)
	sel.Trigger.Height(t.Control.SM).MinHeight(t.Control.SM).MaxWidth(300).MinWidth(140).
		Padding(0, 26, 0, 10).Radius(t.Radius.Control).
		Label(tr(c, "chat.target.label")).Value(currentLabel).Children(func() {
		ui.Text(c, currentLabel).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
	})
	sel.Popup(func(ui.Element) {
		for _, cand := range targets {
			lbl := cand.displayLabel(c)
			sel.Item(cand.ID).Label(lbl).Children(func() {
				ui.Text(c, lbl).FontSize(t.Type.Caption).SingleLine()
			})
		}
	})
	if sel.Trigger.Changed() && chosen != s.chat.selectedTargetID {
		s.chatSelectTarget(chosen)
	}
}

func (s *viewState) renderChatContextPill(c *ui.Context, limit int) {
	t := tokens(c)
	used := s.chatEstimatedContextTokens()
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
	studioTooltip(c, meter, fmt.Sprintf("%s · %s (%.0f%%)", tr(c, "chat.context.label"), text, ratio*100))
}

func (s *viewState) chatView(c *ui.Context) {
	s.renderChatMessagesStage(c)
	s.renderChatComposer(c)
}

func (s *viewState) renderChatMessagesStage(c *ui.Context) {
	t := tokens(c)
	sess, target := s.activeChatSession(), s.activeChatTarget()
	if s.chat.autoFollow {
		s.chat.scroll.ScrollTo(0, math.MaxFloat32, ui.Animation{})
		s.chat.autoFollow = false
	}
	ui.Box(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Scroll(c.Key("chat-messages-scroll-"+s.chat.activeSessionID)).Fill().TrackScroll(&s.chat.scroll).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(760).AlignSelf(ui.Center).
				Padding(t.Density.Section, t.Density.Page, t.Density.Section+12, t.Density.Page).Gap(12).Children(func() {
				s.feedback(c)
				needTunnel := target != nil && target.IsRemote && target.NeedsTunnel && !target.TunnelOpened
				collapseReveal(c, "chat-remote-tunnel-reveal", needTunnel, t.Density.Tight, func() {
					if target != nil {
						s.renderChatRemoteTunnelNotice(c, target)
					}
				})
				compactNoticeReveal(c, "chat-bench-busy-reveal", target != nil && target.BusyBenchmark,
					t.Density.Tight, stateWarning, tr(c, "chat.notice.benchmark_busy"))

				if sess == nil || len(sess.Messages) == 0 {
					s.renderChatReadyEmpty(c, target)
					return
				}
				for idx := range sess.Messages {
					isLast := idx == len(sess.Messages)-1
					s.renderChatMessage(c, &sess.Messages[idx], idx, isLast)
				}
			})
		})

		if s.chat.scroll.Y > 4 {
			ui.Box(c).Absolute().Top(0).Left(0).Right(14).Height(18).PassThrough().
				Gradient(t.Color.Canvas, t.Color.Canvas.Alpha(0), 180)
		}

		awayFromBottom := s.chat.scroll.MaxY > 72 && (s.chat.scroll.MaxY-s.chat.scroll.Y) > 72
		if awayFromBottom {
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(10).Justify(ui.Center).PassThrough().Children(func() {
				btn := ui.ButtonBase(c.Key("chat-scroll-bottom")).Size(32, 32).AlignItems(ui.Center).Justify(ui.Center).
					Radius(t.Radius.Full).Background(t.Color.Elevated).Border(1, t.Color.BorderDefault).
					Label(tr(c, "chat.action.scroll_bottom"))
				applyShadow(btn, t.Elevation.XS)
				if btn.Hovered() {
					btn.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderStrong)
				}
				if btn.Clicked() {
					s.chatScrollToBottom()
				}
				btn.Children(func() {
					components.Icon(c, remixicon.ChevronDown).Size(15, 15).TextColor(t.Color.FgPrimary).Role(ui.RoleNone)
				})
				studioTooltip(c, btn, tr(c, "chat.action.scroll_bottom"))
			})
		}
	})
}

func (s *viewState) renderChatRemoteTunnelNotice(c *ui.Context, target *chatTarget) {
	t := tokens(c)
	sc := stateScale(c, stateWarning)
	ui.Row(c.Key("chat-remote-tunnel-banner")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack).Radius(12).
		Background(sc.SubtleBg).Border(1, sc.Border).Children(func() {
		components.Icon(c, remixicon.Link).Size(15, 15).Shrink(0).TextColor(sc.Fg).Role(ui.RoleNone)
		prettyText(c, trf(c, "chat.notice.remote_unmapped", "machine", target.MachineName)).
			FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(180)
		tactileLabeledButton(c, labeledActionPrimary, remixicon.Link, tr(c, "chat.action.open_tunnel")).
			OnClick(s.chatOpenRemoteTunnel)
	})
}

func (s *viewState) renderChatReadyEmpty(c *ui.Context, target *chatTarget) {
	t := tokens(c)
	ui.Column(c.Key("chat-empty-ready")).FillWidth().Gap(24).Padding(48, 0, 0, 0).Children(func() {
		if target != nil {
			headingKey := pick(target.ready(), "chat.empty.ready_heading", "chat.empty.pending_heading")
			vStack(c, 6, func() {
				ui.Text(c, trf(c, headingKey, "model", target.ModelName)).FontWeight(600).
					FontSize(t.Type.PageTitle).TextColor(t.Color.FgPrimary)
				ui.Text(c, trf(c, "chat.empty.ready_meta", "engine", target.EngineName, "ctx", formatContextK(target.ContextLength))).
					FontSize(t.Type.Body).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
			})
		}
		starters := []struct{ titleKey, promptKey string }{
			{"chat.starter.code_title", "chat.starter.code_prompt"},
			{"chat.starter.table_title", "chat.starter.table_prompt"},
			{"chat.starter.json_title", "chat.starter.json_prompt"},
			{"chat.starter.summary_title", "chat.starter.summary_prompt"},
		}
		cols := 2
		if w, _ := c.Size(); w > 0 && w < 620 {
			cols = 1
		}
		disabled := target == nil || !target.ready() || s.chatIsStreaming()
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
					s.chatSendPrompt(prompt)
				}
				card.Children(func() {
					ui.Text(c, tr(c, item.titleKey)).FontWeight(600).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
					ui.Text(c, prompt).FontSize(t.Type.Caption).LineHeight(1.45).TextColor(t.Color.FgSecondary)
				})
			}
		})
	})
}
