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
			switch {
			case st.activeSessionStreaming():
				smBadge(c, tr(c, "preview.chat.status.streaming"), stateActive, badgeDot)
			case target != nil && target.IsRemote && target.NeedsTunnel && !target.TunnelOpened:
				smBadge(c, tr(c, "preview.chat.badge.unmapped"), stateWarning, badgeDot)
			case target != nil:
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
		row := ui.Row(c.Key("chat-top-strip")).FillWidth().AlignItems(ui.Center).Wrap().Gap(t.Density.Section).
			Padding(t.Density.Tight, t.Density.Page, t.Density.Row, t.Density.Page)
		studioTooltipGroup(c, row, func() {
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

			hShrink(c, t.Density.CardGap, func() {
				if sess != nil {
					p.renderChatThinkingSwitch(c, sess)
				}
				if target != nil && target.ContextLength > 0 {
					p.renderChatContextMeter(c, st, target.ContextLength)
				}
			})
		})
		cardDivider(c)
	})
}

func (p *previewSession) renderChatThinkingSwitch(c *ui.Context, sess *chatSession) {
	t := tokens(c)
	label := tr(c, "preview.chat.thinking.label")
	// interactivity-3: native Switch with integrated label gives one generous hit target and RoleSwitch semantics.
	ui.Row(c.Key("chat-thinking-control")).Shrink(0).MinHeight(t.Control.SM).AlignItems(ui.Center).Children(func() {
		components.Switch(c.Key("chat-thinking-switch"), &sess.Params.ThinkingMode, label)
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
	ui.Box(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Scroll(c.Key("chat-messages-scroll-"+st.activeSessionID)).Fill().TrackScroll(&st.scroll).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(820).AlignSelf(ui.Center).
				Padding(t.Density.Section, t.Density.Page, t.Density.Section+8, t.Density.Page).Gap(t.Density.Section).Children(func() {
				// motion-12: choreograph contextual notices instead of snapping layout.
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
					p.renderChatMessage(c, st, &sess.Messages[idx], isLast)
				}
			})
		})

		// interactivity-16: floating scroll-to-latest landmark when scrolled away from bottom.
		awayFromBottom := st.scroll.MaxY > 72 && (st.scroll.MaxY-st.scroll.Y) > 72
		if awayFromBottom {
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(10).Justify(ui.Center).PassThrough().Children(func() {
				pill := ui.Row(c.Key("chat-scroll-bottom")).AlignItems(ui.Center).Gap(5).
					Height(t.Control.SM).Padding(0, 12).Radius(t.Radius.Full).
					Background(t.Color.Elevated).Border(1, t.Color.BorderDefault).
					Role(ui.RoleButton).Focusable().Label(tr(c, "preview.chat.action.scroll_bottom"))
				applyShadow(pill, t.Elevation.XS)
				if pill.Hovered() {
					pill.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderStrong)
				}
				if pill.Clicked() {
					p.chatScrollToBottom()
				}
				pill.Children(func() {
					components.Icon(c, remixicon.ChevronDown).Size(13, 13).Shrink(0).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
					ui.Text(c, tr(c, "preview.chat.action.scroll_bottom")).FontWeight(500).FontSize(t.Type.ShellLabel).
						TextColor(t.Color.FgPrimary).SingleLine()
				})
			})
		}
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
		disabled := target == nil || !target.ready() || p.chat.isStreaming()
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.CardGap).Children(func() {
			for i, item := range starters {
				prompt := tr(c, item.promptKey)
				card := ui.Column(c.Key(fmt.Sprintf("chat-starter-%d", i))).FillWidth().MinWidth(0).
					Gap(t.Density.Tight).Padding(12, 14).Radius(t.Radius.Floating).
					Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).
					Role(ui.RoleButton).Focusable().Disabled(disabled).Label(tr(c, item.titleKey))
				if !disabled && card.Pressed() {
					card.Background(t.Color.SurfacePressed).Border(1, t.Color.BorderStrong)
				} else if !disabled && card.Hovered() {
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
		// design-1 + design-2: unified outer composer surface with focus-within accent ring and concentric inner controls.
		composer := ui.Column(c.Key("chat-composer")).FillWidth().MaxWidth(820).AlignSelf(ui.Center).
			Gap(t.Density.Tight).Padding(10, 12, 8, 12).Radius(t.Radius.Surface).Background(t.Color.Surface)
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
			}).FillWidth().MinHeight(46).MaxHeight(140).Disabled(inputDisabled).
				Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).Padding(2, 2).
				Placeholder(tr(c, "preview.chat.composer.placeholder")).
				Label(tr(c, "preview.chat.composer.placeholder"))
			box.OnShortcut(ui.Cmd, ui.KeyEnter, func() {
				if canSend {
					p.chatSendPrompt(st.draft)
				}
			})

			toolbar := ui.Row(c.Key("chat-composer-toolbar")).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row)
			// motion-19: share one tooltip surface across adjacent composer controls.
			studioTooltipGroup(c, toolbar, func() {
				if sess != nil {
					summary := trf(c, "preview.chat.composer.params_chip",
						"temp", fmt.Sprintf("%.2g", sess.Params.Temperature),
						"max", sess.Params.MaxTokens)
					chip := inlineButton(c, components.ButtonGhost, summary)
					chip.Radius(concentricRadius(t.Radius.Surface, 4))
					if chip.Clicked() {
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
