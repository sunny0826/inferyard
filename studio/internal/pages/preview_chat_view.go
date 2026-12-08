//go:build ui_debug && !release

package pages

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func (p *previewSession) renderPreviewChatNavRow(c *ui.Context) {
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
			switch {
			case st.activeSessionStreaming():
				smBadge(c, tr(c, "preview.chat.status.streaming"), stateActive, badgeDot)
			case target == nil:
				smBadge(c, tr(c, "preview.chat.badge.disconnected"), stateNeutral, badgeSoft)
			case target.IsRemote && target.NeedsTunnel && !target.TunnelOpened:
				smBadge(c, tr(c, "preview.chat.badge.unmapped"), stateWarning, badgeDot)
			default:
				smBadge(c, target.ModelName, stateSuccess, badgeDot)
			}
		},
		actions: func() {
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

func (p *previewSession) chatView(c *ui.Context) {
	st := p.ensureChatState()
	if p.state != nil {
		defer p.state.bindFrameViewState(c)()
		p.state.consumeFeedback(c)
	}
	root := ui.Column(c.Key("chat-preview-root")).Lang(uiLang(c)).Grow(1).MinWidth(0).Fill().
		Padding(sidebar.HeaderHeight(c), 0, 0, 0)
	root.Children(func() {
		p.renderChatTopStrip(c, st)
		p.renderChatMessagesStage(c, st)
		p.renderChatComposer(c, st)
	})
	p.renderChatDrawers(c, st)
	studioToasts(c)
	applyRecede(c, root)
}

func (p *previewSession) renderChatTopStrip(c *ui.Context, st *previewChatState) {
	if len(st.targets) == 0 {
		return
	}
	t := tokens(c)
	sess, target := st.activeSession(), st.activeTarget()
	ui.Column(c).FillWidth().Shrink(0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Wrap().Gap(t.Density.Row).
			Padding(t.Density.Tight, t.Density.Page, t.Density.Row, t.Density.Page).Children(func() {
			ui.Box(c).Grow(1).MinWidth(220).MaxWidth(440).Children(func() {
				chosen := st.selectedTargetID
				currentLabel := ""
				if target != nil {
					currentLabel = target.displayLabel(c)
				}
				sel := studioSelect(c.Key("chat-target-select"), &chosen)
				sel.Trigger.FillWidth().MinWidth(0).Label(tr(c, "preview.chat.target.label")).Value(currentLabel).Children(func() {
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
			})

			ui.Spacer(c)

			if sess != nil {
				p.renderChatThinkingToggle(c, sess)
			}
			if target != nil && target.ContextLength > 0 {
				p.renderChatContextMeter(c, st, target.ContextLength)
			}
		})
		cardDivider(c)
	})
}

func (p *previewSession) renderChatThinkingToggle(c *ui.Context, sess *chatSession) {
	t := tokens(c)
	on := sess.Params.ThinkingMode
	label := tr(c, pick(on, "preview.chat.thinking.on", "preview.chat.thinking.off"))
	btn := ui.Row(c.Key("chat-thinking-toggle")).Shrink(0).Height(t.Control.SM).AlignItems(ui.Center).
		Gap(6).Padding(0, 10).Radius(t.Radius.Control).Role(ui.RoleButton).Focusable().AccessSelected(on).Label(label)
	if on {
		btn.Background(t.Color.AccentSelection).Border(1, t.Color.Accent.Alpha(.38))
	} else {
		btn.Background(t.Color.Surface).Border(1, t.Color.BorderDefault)
		if btn.Hovered() {
			btn.Background(t.Color.SurfaceHover)
		}
	}
	if btn.Clicked() {
		sess.Params.ThinkingMode = !sess.Params.ThinkingMode
	}
	btn.Children(func() {
		dotCol := pick(on, t.Color.Accent, t.Color.FgTertiary)
		ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(dotCol)
		txt := ui.Text(c, label).FontSize(t.Type.Caption).SingleLine().TextColor(pick(on, t.Color.FgPrimary, t.Color.FgSecondary))
		if on {
			txt.FontWeight(600)
		}
	})
}

func (p *previewSession) renderChatContextMeter(c *ui.Context, st *previewChatState, limit int) {
	t := tokens(c)
	used := st.estimatedContextTokens()
	ratio := min(1.0, float64(used)/float64(max(1, limit)))
	barCol := t.Color.Accent
	switch {
	case ratio >= 0.9:
		barCol = stateScale(c, stateDanger).Solid
	case ratio >= 0.75:
		barCol = stateScale(c, stateWarning).Solid
	}
	text := fmt.Sprintf("%s / %s", formatContextK(used), formatContextK(limit))
	meter := ui.Row(c.Key("chat-context-meter")).Shrink(0).Height(t.Control.SM).AlignItems(ui.Center).
		Gap(8).Padding(0, 10).Radius(t.Radius.Control).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle)
	meter.Children(func() {
		ui.Text(c, text).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
		ui.Box(c).Width(44).Shrink(0).Children(func() {
			miniProgressBar(c, ratio, barCol, 44)
		})
	})
	studioTooltip(c, meter, tr(c, "preview.chat.context.label")+" · "+text)
}

func (p *previewSession) renderChatMessagesStage(c *ui.Context, st *previewChatState) {
	t := tokens(c)
	sess, target := st.activeSession(), st.activeTarget()
	if st.autoFollow {
		st.scroll.ScrollTo(0, math.MaxFloat32, ui.Animation{})
		st.autoFollow = false
	}
	ui.Scroll(c.Key("chat-messages-scroll-"+st.activeSessionID)).Grow(1).MinHeight(0).FillWidth().TrackScroll(&st.scroll).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(820).AlignSelf(ui.Center).
			Padding(t.Density.Section, t.Density.Page, t.Density.Section, t.Density.Page).Gap(t.Density.Section).Children(func() {
			if target != nil && target.IsRemote && target.NeedsTunnel && !target.TunnelOpened {
				p.renderChatRemoteTunnelNotice(c, target)
			}
			if target != nil && target.BusyBenchmark {
				compactNotice(c, stateWarning, tr(c, "preview.chat.notice.benchmark_busy"))
			}

			switch {
			case len(st.targets) == 0:
				p.renderChatNoServiceEmpty(c)
			case sess == nil || len(sess.Messages) == 0:
				p.renderChatReadyEmpty(c, target)
			default:
				for idx := range sess.Messages {
					isLast := idx == len(sess.Messages)-1
					p.renderChatMessage(c, st, &sess.Messages[idx], isLast)
				}
			}
		})
	})
}

func (p *previewSession) renderChatRemoteTunnelNotice(c *ui.Context, target *chatTarget) {
	t := tokens(c)
	sc := stateScale(c, stateWarning)
	ui.Row(c.Key("chat-remote-tunnel-banner")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Floating).
		Background(sc.SubtleBg).Border(1, sc.Border).Children(func() {
		components.Icon(c, remixicon.Link).Size(15, 15).Shrink(0).TextColor(sc.Fg).Role(ui.RoleNone)
		prettyText(c, trf(c, "preview.chat.notice.remote_unmapped", "machine", target.MachineName)).
			FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(180)
		tactileLabeledButton(c, labeledActionPrimary, remixicon.Link, tr(c, "preview.chat.action.open_tunnel")).
			OnClick(p.chatOpenRemoteTunnel)
	})
}

func (p *previewSession) renderChatNoServiceEmpty(c *ui.Context) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c.Key("chat-empty-no-service")).FillWidth().MaxWidth(480).AlignSelf(ui.Center).
		Gap(t.Density.Stack).Padding(t.Density.Page), materialCard).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Box(c).Size(32, 32).Radius(t.Radius.Control).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
				AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
				components.Icon(c, remixicon.Server).Size(16, 16).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
			})
			heading(c, tr(c, "preview.chat.empty.no_service_title"), 2)
		})
		prettyText(c, tr(c, "preview.chat.empty.no_service_desc")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		ui.Row(c).FillWidth().Wrap().Gap(t.Density.Row).Children(func() {
			tactileLabeledButton(c, labeledActionPrimary, remixicon.Server, tr(c, "preview.chat.action.go_services")).
				OnClick(func() { p.state.selectPage("services") })
			tactileLabeledButton(c, labeledActionSecondary, remixicon.Star, tr(c, "preview.chat.action.go_overview")).
				OnClick(func() { p.state.selectPage("overview") })
		})
	})
}

func (p *previewSession) renderChatReadyEmpty(c *ui.Context, target *chatTarget) {
	t := tokens(c)
	ui.Column(c.Key("chat-empty-ready")).FillWidth().Gap(t.Density.Section).Padding(t.Density.Section, 0, 0, 0).Children(func() {
		if target != nil {
			headingKey := pick(target.ready(), "preview.chat.empty.ready_heading", "preview.chat.empty.pending_heading")
			vStack(c, t.Density.Tight, func() {
				heading(c, trf(c, headingKey, "model", target.ModelName), 2)
				ui.Text(c, trf(c, "preview.chat.empty.ready_meta", "engine", target.EngineName, "ctx", formatContextK(target.ContextLength))).
					FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
			})
		}
		starters := []struct{ titleKey, promptKey string }{
			{"preview.chat.starter.code_title", "preview.chat.starter.code_prompt"},
			{"preview.chat.starter.json_title", "preview.chat.starter.json_prompt"},
			{"preview.chat.starter.summary_title", "preview.chat.starter.summary_prompt"},
		}
		cols := 3
		if w, _ := c.Size(); w > 0 && w < 720 {
			cols = 1
		}
		disabled := target == nil || !target.ready()
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.CardGap).Children(func() {
			for i, item := range starters {
				prompt := tr(c, item.promptKey)
				card := ui.Column(c.Key(fmt.Sprintf("chat-starter-%d", i))).FillWidth().MinWidth(0).
					Gap(t.Density.Tight).Padding(12, 14).Radius(t.Radius.Floating).
					Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).
					Role(ui.RoleButton).Focusable().Disabled(disabled).Label(tr(c, item.titleKey))
				if !disabled && card.Hovered() {
					card.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderStrong)
				}
				if !disabled && card.Clicked() {
					p.chatSendPrompt(prompt)
				}
				card.Children(func() {
					ui.Text(c, tr(c, item.titleKey)).FontWeight(600).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
					ui.Text(c, prompt).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				})
			}
		})
	})
}

func (p *previewSession) renderChatComposer(c *ui.Context, st *previewChatState) {
	if len(st.targets) == 0 {
		return
	}
	t := tokens(c)
	sess, target := st.activeSession(), st.activeTarget()
	canSend := target != nil && target.ready() && strings.TrimSpace(st.draft) != "" && !st.isStreaming()
	inputDisabled := target == nil || !target.ready()

	ui.Box(c).FillWidth().Shrink(0).Padding(t.Density.Tight, t.Density.Page, t.Density.Stack, t.Density.Page).Children(func() {
		composer := applyMaterial(c, ui.Column(c.Key("chat-composer")).FillWidth().MaxWidth(820).AlignSelf(ui.Center).
			Gap(t.Density.Tight).Padding(10, 12), materialCard)
		composer.Children(func() {
			box := studioTextBox(c.Key("chat-composer-input"), &st.draft, components.TextBoxOptions{
				Multiline: true,
			}).FillWidth().MinHeight(50).MaxHeight(140).Disabled(inputDisabled).
				Background(ui.Transparent).Border(0, ui.Transparent).Padding(4, 2).
				Placeholder(tr(c, "preview.chat.composer.placeholder")).
				Label(tr(c, "preview.chat.composer.placeholder"))
			box.OnShortcut(ui.Cmd, ui.KeyEnter, func() {
				if canSend {
					p.chatSendPrompt(st.draft)
				}
			})

			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if sess != nil {
					summary := trf(c, "preview.chat.composer.params_chip",
						"temp", fmt.Sprintf("%.2g", sess.Params.Temperature),
						"max", sess.Params.MaxTokens)
					if inlineButton(c, components.ButtonGhost, summary).Clicked() {
						st.syncParamInputs()
						st.paramsOpen = true
					}
					if len(sess.Messages) > 0 && !st.isStreaming() {
						if cardGhostIconButton(c, remixicon.Trash, tr(c, "preview.chat.action.clear")).Clicked() {
							p.chatClearActiveSession()
						}
					}
				}
				ui.Spacer(c)
				if !st.isStreaming() {
					ui.Text(c, ui.ShortcutText(ui.Cmd, ui.KeyEnter)).FontSize(t.Type.ShellDetail).
						TextColor(t.Color.FgTertiary).SingleLine()
					tactileLabeledButton(c, labeledActionPrimary, remixicon.ArrowUp, tr(c, "preview.chat.action.send")).
						Disabled(!canSend).OnClick(func() { p.chatSendPrompt(st.draft) })
				} else {
					tactileLabeledButton(c, labeledActionQuietDanger, remixicon.Square, tr(c, "preview.chat.action.stop")).
						OnClick(p.chatStopStream)
				}
			})
		})
	})
}
