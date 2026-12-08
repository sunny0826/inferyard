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
		Width: c.Theme().Space(92),
	}, func(_ ui.Element) {
		t := tokens(c)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			studioTextBox(c.Key("chat-history-search"), &st.historyQuery, components.TextBoxOptions{
				LeadingIcon: remixicon.Search(),
			}).Grow(1).MinWidth(0).Placeholder(tr(c, "preview.chat.history.search_placeholder")).Label(tr(c, "preview.chat.history.search_placeholder"))
			tactileLabeledButton(c, labeledActionPrimary, remixicon.Plus, tr(c, "preview.chat.action.new_chat")).
				OnClick(p.chatNewSession)
		})
		drawerScrollScaffold(c, "chat-history-list", func() {
			query := strings.ToLower(strings.TrimSpace(st.historyQuery))
			shown := 0
			vStack(c, t.Density.Tight, func() {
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
	row := ui.Row(c.Key("chat-sess-"+sess.ID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Control)
	if active {
		row.Background(t.Color.AccentSelection).Border(1, t.Color.Accent.Alpha(.35))
	} else {
		row.Background(t.Color.Surface).Border(1, t.Color.BorderSubtle)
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

func (p *previewSession) renderChatParamsDrawer(c *ui.Context, st *previewChatState) {
	sess := st.activeSession()
	if sess == nil {
		return
	}
	drawer(c, &st.paramsOpen, drawerOptions{
		Title: tr(c, "preview.chat.params.title"),
		Width: c.Theme().Space(100),
	}, func(_ ui.Element) {
		t := tokens(c)
		drawerScrollScaffold(c, "chat-params-scroll", func() {
			vStack(c, t.Density.Section, func() {
				groupedSection(c, tr(c, "preview.chat.params.section.system"), nil, func() {
					studioTextBox(c.Key("chat-system-prompt"), &sess.Params.SystemPrompt, components.TextBoxOptions{
						Multiline: true,
					}).FillWidth().MinHeight(84).MaxHeight(160).
						Placeholder(tr(c, "preview.chat.params.system_placeholder")).
						Label(tr(c, "preview.chat.params.section.system"))
				})

				groupedSection(c, tr(c, "preview.chat.params.section.sampling"), nil, func() {
					cardSettingRow(c, tr(c, "preview.chat.thinking.label"), tr(c, "preview.chat.params.thinking_desc"), func() {
						components.Switch(c, &sess.Params.ThinkingMode, tr(c, "preview.chat.thinking.label"), components.SwitchOptions{HideLabel: true})
					})
					cardDivider(c)

					ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
						ui.Text(c, tr(c, "preview.chat.params.preset_label")).FontWeight(600).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
						ui.Row(c).FillWidth().Wrap().Gap(t.Density.Tight).Children(func() {
							presets := []struct {
								labelKey string
								temp     float64
								topP     float64
							}{
								{"preview.chat.params.preset.precise", 0.2, 0.85},
								{"preview.chat.params.preset.balanced", 0.7, 0.9},
								{"preview.chat.params.preset.creative", 1.0, 0.95},
							}
							for _, pr := range presets {
								selected := fmt.Sprintf("%.2g", sess.Params.Temperature) == fmt.Sprintf("%.2g", pr.temp)
								variant := pick(selected, components.ButtonPrimary, components.ButtonSecondary)
								if inlineButton(c, variant, tr(c, pr.labelKey)).Clicked() {
									sess.Params.Temperature, sess.Params.TopP = pr.temp, pr.topP
									st.syncParamInputs()
								}
							}
						})
					})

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
				})
			})
		}, func() {
			button(c, tr(c, "preview.chat.params.reset")).OnClick(func() {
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
