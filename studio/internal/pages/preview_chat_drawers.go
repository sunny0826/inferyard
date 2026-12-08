//go:build ui_debug && !release

package pages

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func (p *previewSession) renderChatDrawers(c *ui.Context, st *previewChatState) {
	p.renderChatHistoryDrawer(c, st)
	p.renderChatParamsDrawer(c, st)
}

func (p *previewSession) renderChatHistoryDrawer(c *ui.Context, st *previewChatState) {
	drawer(c, &st.historyOpen, drawerOptions{
		Title: tr(c, "preview.chat.history.title"),
		Width: c.Theme().Space(94),
	}, func(_ ui.Element) {
		t := tokens(c)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			studioTextBox(c.Key("chat-history-search"), &st.historyQuery, components.TextBoxOptions{
				LeadingIcon: remixicon.Search(),
			}).Grow(1).MinWidth(0).Placeholder(tr(c, "preview.chat.history.search_placeholder")).
				Label(tr(c, "preview.chat.history.search_placeholder"))
			tactileLabeledButton(c, labeledActionPrimary, remixicon.Plus, tr(c, "preview.chat.action.new_chat")).
				OnClick(p.chatNewSession)
		})
		drawerScrollScaffold(c, "chat-history-list", func() {
			query := strings.ToLower(strings.TrimSpace(st.historyQuery))
			shown := 0
			list := ui.Column(c.Key("chat-history-rows")).FillWidth().Gap(2)
			studioTooltipGroup(c, list, func() {
				for _, sess := range st.sessions {
					if query != "" && !strings.Contains(strings.ToLower(sess.Title), query) {
						continue
					}
					shown++
					p.renderChatHistoryRow(c, st, sess)
				}
				if shown == 0 {
					sunkenColumn(c, t.Density.Section, t.Density.Stack, t.Density.Tight, func() {
						ui.Text(c, tr(c, "preview.chat.history.empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					})
				}
			})
		}, nil)
	})
}

func (p *previewSession) renderChatHistoryRow(c *ui.Context, st *previewChatState, sess chatSession) {
	t := tokens(c)
	active := sess.ID == st.activeSessionID
	targetModel := ""
	for _, tgt := range st.targets {
		if tgt.ID == sess.TargetID {
			targetModel = tgt.ModelName
			break
		}
	}
	// Flat native list rows directly on the drawer surface — no nested card-in-drawer borders.
	row := ui.Row(c.Key("chat-sess-"+sess.ID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Control)
	if active {
		row.Background(t.Color.AccentSelection)
	} else if row.Pressed() {
		row.Background(t.Color.SurfacePressed)
	} else if row.Hovered() {
		row.Background(t.Color.SurfaceHover)
	}
	row.Children(func() {
		selectBtn := ui.Column(c.Key("chat-sess-open-"+sess.ID)).Grow(1).MinWidth(0).Gap(3).
			Role(ui.RoleButton).Focusable().AccessSelected(active).Label(sess.Title)
		if selectBtn.Clicked() {
			p.chatSelectSession(sess.ID)
		}
		selectBtn.Children(func() {
			titleEl := ui.Text(c, sess.Title).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).SingleLine()
			if active {
				titleEl.FontWeight(600)
			}
			metaParts := make([]string, 0, 3)
			if targetModel != "" {
				metaParts = append(metaParts, targetModel)
			}
			metaParts = append(metaParts, trf(c, "preview.chat.history.turns", "count", len(sess.Messages)))
			if rel := formatChatRelativeTime(c, p.now(), sess.UpdatedAt); rel != "" {
				metaParts = append(metaParts, rel)
			}
			ui.Text(c, strings.Join(metaParts, " · ")).FontSize(t.Type.ShellLabel).FontFeatures("tnum").
				TextColor(t.Color.FgTertiary).SingleLine()
		})
		if st.streamingSessionID == sess.ID && st.isStreaming() {
			dotLoader(c, dots.PatternTyping, 12, t.Color.Accent, tr(c, "preview.chat.status.streaming"))
		}
		delBtn := cardGhostIconButton(c, remixicon.Trash, tr(c, "preview.chat.history.delete"))
		delBtn.Label(tr(c, "preview.chat.history.delete") + " · " + sess.Title)
		if delBtn.Clicked() {
			p.chatDeleteSession(sess.ID)
		}
	})
}

const (
	chatPresetPrecise  = "precise"
	chatPresetBalanced = "balanced"
	chatPresetCreative = "creative"
	chatPresetCustom   = "custom"
)

func detectChatSamplingPreset(p chatParams) string {
	t := fmt.Sprintf("%.2g", p.Temperature)
	tp := fmt.Sprintf("%.2g", p.TopP)
	switch {
	case t == "0.2" && tp == "0.85":
		return chatPresetPrecise
	case t == "0.7" && tp == "0.9":
		return chatPresetBalanced
	case t == "1" && tp == "0.95":
		return chatPresetCreative
	default:
		return chatPresetCustom
	}
}

func (p *previewSession) renderChatParamsDrawer(c *ui.Context, st *previewChatState) {
	sess := st.activeSession()
	if sess == nil {
		return
	}
	target := st.activeTarget()
	drawer(c, &st.paramsOpen, drawerOptions{
		Title: tr(c, "preview.chat.params.title"),
		Width: c.Theme().Space(108),
	}, func(_ ui.Element) {
		t := tokens(c)
		// Flat drawer rhythm matching serviceParamsDrawer — zero nested white cards inside drawer.
		drawerScrollScaffold(c, "chat-params-scroll", func() {
			if target != nil {
				sunkenColumn(c.Key("chat-params-target"), t.Density.Row, t.Density.Stack, 3, func() {
					ui.Text(c, tr(c, "preview.chat.params.active_target")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine()
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						ui.Text(c, target.ModelName).FontWeight(600).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
						ui.Text(c, target.EngineName+" · "+formatContextK(target.ContextLength)).FontSize(t.Type.Caption).FontFeatures("tnum").
							TextColor(t.Color.FgSecondary).Shrink(0).SingleLine()
					})
				})
			}

			vStack(c, t.Density.Tight, func() {
				ui.Text(c, tr(c, "preview.chat.params.section.system")).FontWeight(600).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine()
				studioTextBox(c.Key("chat-system-prompt"), &sess.Params.SystemPrompt, components.TextBoxOptions{
					Multiline: true,
				}).FillWidth().MinHeight(88).MaxHeight(168).
					Placeholder(tr(c, "preview.chat.params.system_placeholder")).
					Label(tr(c, "preview.chat.params.section.system"))
			})

			cardDivider(c)

			cardSettingRow(c, tr(c, "preview.chat.thinking.label"), tr(c, "preview.chat.params.thinking_desc"), func() {
				components.Switch(c.Key("chat-params-thinking-switch"), &sess.Params.ThinkingMode,
					tr(c, "preview.chat.thinking.label"), components.SwitchOptions{HideLabel: true})
			})

			cardDivider(c)

			presetVal := detectChatSamplingPreset(sess.Params)
			prevPreset := presetVal
			presetOpts := []components.NativeSelectOption[string]{
				{Value: chatPresetPrecise, Label: tr(c, "preview.chat.params.preset.precise")},
				{Value: chatPresetBalanced, Label: tr(c, "preview.chat.params.preset.balanced")},
				{Value: chatPresetCreative, Label: tr(c, "preview.chat.params.preset.creative")},
			}
			vStack(c, t.Density.Tight, func() {
				hRow(c, t.Density.Row, func() {
					secondaryCaption(c, tr(c, "preview.chat.params.preset_label")).FontWeight(600).Shrink(0).SingleLine()
					if presetVal == chatPresetCustom {
						smBadge(c, tr(c, "preview.chat.params.custom"), stateNeutral, badgeSoft)
					}
				}).MinHeight(badgeRowMinHeight(c))
				// motion-17 + design-1: single recessed segmented track with concentric active pill.
				segmentedControlNoClamp(c, "chat-sampling-preset", tr(c, "preview.chat.params.preset_label"), &presetVal, presetOpts).AlignSelf(ui.Start)
			})
			if presetVal != prevPreset && presetVal != chatPresetCustom {
				switch presetVal {
				case chatPresetPrecise:
					sess.Params.Temperature, sess.Params.TopP = 0.2, 0.85
				case chatPresetBalanced:
					sess.Params.Temperature, sess.Params.TopP = 0.7, 0.9
				case chatPresetCreative:
					sess.Params.Temperature, sess.Params.TopP = 1.0, 0.95
				}
				st.syncParamInputs()
			}

			ui.Grid(c).FillWidth().Columns(3).Gap(t.Density.Row).Children(func() {
				ui.Field(c, tr(c, "preview.chat.params.temperature"), func() {
					el := studioTextBox(c.Key("chat-param-temp"), &st.tempInput).FillWidth().Label(tr(c, "preview.chat.params.temperature"))
					if el.Changed() {
						if v, err := strconv.ParseFloat(strings.TrimSpace(st.tempInput), 64); err == nil && v >= 0 && v <= 2 {
							sess.Params.Temperature = v
						}
					}
				})
				ui.Field(c, tr(c, "preview.chat.params.top_p"), func() {
					el := studioTextBox(c.Key("chat-param-topp"), &st.topPInput).FillWidth().Label(tr(c, "preview.chat.params.top_p"))
					if el.Changed() {
						if v, err := strconv.ParseFloat(strings.TrimSpace(st.topPInput), 64); err == nil && v > 0 && v <= 1 {
							sess.Params.TopP = v
						}
					}
				})
				ui.Field(c, tr(c, "preview.chat.params.max_tokens"), func() {
					el := studioTextBox(c.Key("chat-param-maxtok"), &st.maxTokensInput).FillWidth().Label(tr(c, "preview.chat.params.max_tokens"))
					if el.Changed() {
						if v, err := strconv.Atoi(strings.TrimSpace(st.maxTokensInput)); err == nil && v >= 64 && v <= 65536 {
							sess.Params.MaxTokens = v
						}
					}
				})
			})
		}, func() {
			outlineButton(c, tr(c, "preview.chat.params.reset")).OnClick(func() {
				sess.Params = defaultChatParams()
				st.syncParamInputs()
			})
			ui.Spacer(c)
			primaryButton(c, tr(c, "preview.chat.action.done")).OnClick(func() { st.paramsOpen = false })
		})
	})
}

func formatChatRelativeTime(c *ui.Context, now, ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	diff := max(0, now.Sub(ts))
	switch {
	case diff < time.Minute:
		return tr(c, "preview.chat.time.just_now")
	case diff < time.Hour:
		return trf(c, "preview.chat.time.minutes_ago", "count", int(diff/time.Minute))
	default:
		return trf(c, "preview.chat.time.hours_ago", "count", int(diff/time.Hour))
	}
}
