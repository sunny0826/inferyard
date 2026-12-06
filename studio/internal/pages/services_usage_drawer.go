package pages

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

const serviceUsageDefaultAPIKey = "not-needed"

type serviceUsageDrawerState struct {
	open        bool
	baseURL     string
	model       string
	engine      string
	tab         string
	testing     bool
	testResult  *core.ServiceTestResult
	testSeq     uint64
	testProbeFn func(ctx context.Context, baseURL, model string) core.ServiceTestResult
}

func normalizeOpenAIBaseURL(endpoint string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if trimmed == "" {
		return ""
	}
	if strings.HasSuffix(trimmed, "/v1") {
		return trimmed
	}
	return trimmed + "/v1"
}

func (s *viewState) openServiceUsageDrawer(endpoint, model, engine string) {
	s.serviceUsage.open = true
	s.serviceUsage.baseURL = normalizeOpenAIBaseURL(endpoint)
	s.serviceUsage.model = strings.TrimSpace(model)
	s.serviceUsage.engine = strings.TrimSpace(engine)
	if s.serviceUsage.tab == "" {
		s.serviceUsage.tab = "curl"
	}
	s.serviceUsage.testing = false
	s.serviceUsage.testResult = nil
	s.serviceUsage.testSeq++
}

func (s *viewState) serviceUsageDrawer(c *ui.Context) {
	drawer(c, &s.serviceUsage.open, drawerOptions{
		Title: tr(c, "services.usage.title"),
		Width: c.Theme().Space(140),
	}, func(_ ui.Element) {
		t := tokens(c)
		st := &s.serviceUsage
		if st.tab == "" {
			st.tab = "curl"
		}
		ui.Scroll(c.Key("service-usage-scroll")).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				s.usageCopyRow(c, "base-url", tr(c, "services.usage.base_url"), st.baseURL, "")
				s.usageCopyRow(c, "model", tr(c, "services.usage.model"), st.model, "")
				s.usageCopyRow(c, "api-key", tr(c, "services.usage.api_key"), serviceUsageDefaultAPIKey, tr(c, "services.usage.api_key_hint"))

				ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
					ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						segmentedControl(c, tr(c, "services.usage.snippet_label"), &st.tab, []components.NativeSelectOption[string]{
							{Value: "curl", Label: tr(c, "services.usage.tab.curl")},
							{Value: "python", Label: tr(c, "services.usage.tab.python")},
							{Value: "env", Label: tr(c, "services.usage.tab.env")},
						})
						ui.Box(c).Grow(1)
						snippet := buildUsageSnippet(st.tab, st.baseURL, st.model)
						if outlineIconButton(c, remixicon.Copy, tr(c, "services.usage.copy_code")).Clicked() {
							s.copyUsageText(c, snippet)
						}
					})
					snippet := buildUsageSnippet(st.tab, st.baseURL, st.model)
					tabIdx := 0
					switch st.tab {
					case "python":
						tabIdx = 1
					case "env":
						tabIdx = 2
					}
					tabPanel(c, "usage-snippet", tabIdx, 0, func() {
						ui.Column(c).FillWidth().MinHeight(260).Padding(t.Density.Stack).Radius(t.Radius.Control).
							Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Transition(sizeHeightTransition(c)).Children(func() {
							ui.Text(c, snippet).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
						})
					})
				})

				s.usageConnectivitySection(c)
			})
		})
	})
}

func (s *viewState) usageCopyRow(c *ui.Context, key, label, value, hint string) {
	t := tokens(c)
	ui.Column(c.Key("usage-row-"+key)).FillWidth().Gap(t.Density.Hairline).
		Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Control).
		Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, label).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgSecondary).SingleLine()
				ui.Text(c, nonEmptyOrMissing(c, value)).FontSize(t.Type.Body).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Selectable()
			})
			copyBtn := outlineIconButton(c, remixicon.Copy, tr(c, "services.usage.copy")).
				Label(tr(c, "services.usage.copy") + " " + label).
				Disabled(strings.TrimSpace(value) == "")
			if copyBtn.Clicked() {
				s.copyUsageText(c, value)
			}
		})
		if hint != "" {
			prettyText(c, hint).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		}
	})
}

func (s *viewState) usageConnectivitySection(c *ui.Context) {
	t := tokens(c)
	st := &s.serviceUsage
	applyMaterial(c, ui.Column(c.Key("service-usage-test")).FillWidth().Gap(t.Density.Row).
		Padding(t.Density.Stack), materialInset).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			balancedText(c, tr(c, "services.usage.test.title")).Bold().FontSize(t.Type.Section).Grow(1).MinWidth(0)
			btn := primaryActionButton(c, tr(c, "services.usage.test.action"), st.testing).
				Disabled(st.testing || strings.TrimSpace(st.baseURL) == "")
			if btn.Clicked() {
				s.runServiceConnectivityTest()
			}
		})
		ui.Column(c.Key("service-usage-test-result")).FillWidth().MinHeight(64).
			Gap(t.Density.Tight).Transition(sizeHeightTransition(c)).Children(func() {
			if !st.testing && st.testResult == nil {
				return
			}
			scale := t.Color.Active
			pat := dots.PatternRadar
			headline := tr(c, "services.usage.test.running")
			replyText := ""
			selectable := false
			bold := false
			if !st.testing && st.testResult != nil {
				res := *st.testResult
				if res.OK {
					scale = stateScale(c, stateSuccess)
					pat = dots.PatternCheck
					headline = trf(c, "services.usage.test.ok", "code", fmt.Sprintf("%d", res.StatusCode), "ms", fmt.Sprintf("%d", res.LatencyMs))
					replyText = strings.TrimSpace(res.Reply)
					bold = true
				} else {
					scale = stateScale(c, stateDanger)
					pat = dots.PatternCross
					headline = trf(c, "services.usage.test.failed", "error", res.Error)
					if res.StatusCode > 0 {
						headline = trf(c, "services.usage.test.failed_status",
							"code", fmt.Sprintf("%d", res.StatusCode),
							"ms", fmt.Sprintf("%d", res.LatencyMs),
							"error", res.Error,
						)
					}
					selectable = true
				}
			}
			ui.Column(c.Key(fmt.Sprintf("service-usage-probe-box-%d", st.testSeq))).FillWidth().Gap(t.Density.Hairline).
				Padding(t.Density.Row).Radius(t.Radius.Control).
				Background(scale.SubtleBg).Border(1, scale.Border).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					dotStatusMorph(c, fmt.Sprintf("service-usage-probe-dots-%d", st.testSeq), pat, 18, scale.Fg, "")
					txt := ui.Text(c.Key("service-usage-probe-status"), headline).Pretty().Role(ui.RoleStatus).FontSize(t.Type.Caption).TextColor(scale.Fg).Grow(1).MinWidth(0)
					if hasDigit(headline) {
						txt.FontFeatures("tnum")
					}
					if bold {
						txt.Bold()
					}
					if selectable {
						txt.Selectable()
					}
				})
				if replyText != "" {
					ui.Text(c, trf(c, "services.usage.test.reply", "reply", replyText)).
						FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
				}
			})
		})
	})
}

func (s *viewState) runServiceConnectivityTest() {
	st := &s.serviceUsage
	if st.testing || strings.TrimSpace(st.baseURL) == "" {
		return
	}
	st.testing = true
	st.testResult = nil
	st.testSeq++
	seq := st.testSeq
	baseURL := st.baseURL
	model := st.model

	if s.simulate(previewTestServiceEndpoint{baseURL: baseURL, model: model, seq: seq}) {
		return
	}

	probe := st.testProbeFn
	if probe == nil {
		if s.service != nil {
			probe = s.service.TestServiceEndpoint
		} else {
			probe = core.TestServiceEndpoint
		}
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		res := probe(ctx, baseURL, model)
		if ctx.Err() != nil {
			return
		}
		s.runOnUI(func() {
			if s.serviceUsage.testSeq != seq {
				return
			}
			s.serviceUsage.testing = false
			cp := res
			s.serviceUsage.testResult = &cp
		})
	}()
}

func (s *viewState) copyUsageText(c *ui.Context, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if s.preview != nil {
		s.enqueueStatusToast(tr(c, "services.usage.toast.copied_preview"))
		return
	}
	c.WriteClipboardThen(text, func(err error) {
		if err != nil {
			s.enqueueErrorToast(l10n.TR("services.usage.toast.copy_failed"))
			return
		}
		s.enqueueStatusToast(l10n.TR("services.usage.toast.copied"))
	})
}

func shellSingleQuote(raw string) string {
	return "'" + strings.ReplaceAll(raw, "'", `'\''`) + "'"
}

func marshalJSONNoEscape(v any, indent string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent != "" {
		enc.SetIndent("", indent)
	}
	if err := enc.Encode(v); err != nil {
		return `""`
	}
	return strings.TrimRight(buf.String(), "\n")
}

func buildUsageSnippet(tab, baseURL, model string) string {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "http://127.0.0.1:8080/v1"
	}
	if strings.TrimSpace(model) == "" {
		model = "local-model"
	}
	switch tab {
	case "python":
		return fmt.Sprintf(`from openai import OpenAI

client = OpenAI(
    base_url=%s,
    api_key=%s,
)

resp = client.chat.completions.create(
    model=%s,
    messages=[{"role": "user", "content": "Hello!"}],
)
print(resp.choices[0].message.content)`,
			marshalJSONNoEscape(baseURL, ""),
			marshalJSONNoEscape(serviceUsageDefaultAPIKey, ""),
			marshalJSONNoEscape(model, ""),
		)
	case "env":
		return fmt.Sprintf(`export OPENAI_BASE_URL=%s
export OPENAI_API_KEY=%s
export OPENAI_MODEL=%s`,
			shellSingleQuote(baseURL),
			shellSingleQuote(serviceUsageDefaultAPIKey),
			shellSingleQuote(model),
		)
	default:
		payload := struct {
			Model    string              `json:"model"`
			Messages []map[string]string `json:"messages"`
		}{
			Model:    model,
			Messages: []map[string]string{{"role": "user", "content": "Hello!"}},
		}
		body := marshalJSONNoEscape(payload, "  ")
		return fmt.Sprintf(`curl %s \
  -H "Content-Type: application/json" \
  -H %s \
  -d %s`,
			shellSingleQuote(baseURL+"/chat/completions"),
			shellSingleQuote("Authorization: Bearer "+serviceUsageDefaultAPIKey),
			shellSingleQuote(body),
		)
	}
}
