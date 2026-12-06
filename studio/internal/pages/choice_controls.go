package pages

import (
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
)

const selectSearchThreshold = 6

type selectSearchState struct {
	query string
}

func selectQueryMatches(query string, fields ...string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

func labeledCheckboxRow(c *ui.Context, label, description string, checked *bool) ui.Element {
	return labeledCheckboxRowDisabled(c, label, description, label, "", checked, false)
}

func labeledCheckboxRowDisabled(c *ui.Context, label, description, checkboxLabel, disabledReason string, checked *bool, disabled bool) ui.Element {
	t := tokens(c)
	row := ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.Hairline)
	row.Children(func() {
		cb := components.Checkbox(c, checked, label).Disabled(disabled)
		if checkboxLabel != "" && checkboxLabel != label {
			cb.Label(checkboxLabel)
		}
		if description != "" {
			desc := prettyText(c, description).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).
				Padding(0, 0, 0, c.Theme().Space(6))
			if !disabled && checked != nil && desc.Clicked() {
				*checked = !*checked
			}
		}
	})
	if disabled && disabledReason != "" {
		studioTooltip(c, row, disabledReason)
	}
	return row
}

func labeledSwitchRowDisabled(c *ui.Context, label, description, switchLabel, disabledReason string, on *bool, disabled bool) ui.Element {
	t := tokens(c)
	row := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Section)
	row.Children(func() {
		labelCol := ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Hairline)
		if !disabled && on != nil && labelCol.Clicked() {
			*on = !*on
		}
		titleColor := t.Color.FgPrimary
		if disabled {
			titleColor = t.Color.FgTertiary
		}
		labelCol.Children(func() {
			ui.Text(c, label).FontSize(t.Type.Body).TextColor(titleColor).Pretty()
			if description != "" {
				prettyText(c, description).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			}
		})
		components.Switch(c, on, switchLabel, components.SwitchOptions{HideLabel: true}).Disabled(disabled)
	})
	if disabled && disabledReason != "" {
		studioTooltip(c, row, disabledReason)
	}
	return row
}

func studioSelectItemRow(c *ui.Context, label string, active, disabled bool) {
	studioSelectItemRowEl(c, label, active, disabled)
}

func studioSelectItemRowEl(c *ui.Context, label string, active, disabled bool) ui.Element {
	t := tokens(c)
	fg := t.Color.FgPrimary
	if disabled {
		fg = t.Color.FgTertiary
	}
	var txt ui.Element
	ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		txt = ui.Text(c, label).TextColor(fg).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
		if active {
			txt.FontWeight(500)
			components.Icon(c, remixicon.Check).Size(14, 14).Shrink(0).TextColor(t.Color.Accent).Role(ui.RoleNone)
		}
	})
	return txt
}

func studioSelectNoMatch(c *ui.Context, query string, total int) {
	t := tokens(c)
	msg := tr(c, "common.select.empty")
	if total > 0 && strings.TrimSpace(query) != "" {
		msg = trf(c, "common.select.no_match", "query", strings.TrimSpace(query))
	}
	ui.Box(c).FillWidth().Padding(t.Density.Row, t.Density.Stack).Children(func() {
		prettyText(c, msg).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
	})
}

func studioSelectField[T comparable](c *ui.Context, key, name, description string, selected *T, options []components.NativeSelectOption[T], stableHint bool) {
	renderControl := func() {
		t := tokens(c)
		current := ""
		for _, option := range options {
			if option.Value == *selected {
				current = option.Label
				break
			}
		}
		ctx := c
		if key != "" {
			ctx = c.Key(key)
		}
		sel := studioSelect(ctx, selected)
		st := ui.Local(sel.Trigger, "select-search-query", func() selectSearchState { return selectSearchState{} })
		if !sel.Open() && st.query != "" {
			st.query = ""
		}
		var triggerEl ui.Element
		sel.Trigger.
			FillWidth().MinWidth(0).
			Disabled(len(options) == 0).
			Label(name).Value(current).
			Children(func() {
				triggerEl = ui.Text(c, current).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
			})
		if isElementTextTruncated(c, triggerEl, current, current, t.Type.Body, 400) {
			studioTooltip(c, sel.Trigger, current)
		}
		sel.Popup(func(panel ui.Element) {
			panel.MinWidth(220)
			if len(options) >= selectSearchThreshold {
				placeholder := tr(c, "common.select.search_placeholder")
				sel.SearchField(&st.query).Placeholder(placeholder).Label(name + " · " + placeholder)
			}
			matched := 0
			components.ScrollView(c, components.ScrollViewOptions{}).Label(name).MaxHeight(280).Children(func() {
				for _, opt := range options {
					if !selectQueryMatches(st.query, opt.Label) {
						continue
					}
					matched++
					active := opt.Value == *selected
					item := sel.Item(opt.Value).Label(opt.Label).Disabled(opt.Disabled)
					var optTxt ui.Element
					item.Children(func() {
						optTxt = studioSelectItemRowEl(c, opt.Label, active, opt.Disabled)
					})
					if isElementTextTruncated(c, optTxt, opt.Label, opt.Label, t.Type.Body, 400) {
						studioTooltip(c, item, opt.Label)
					}
				}
			})
			if matched == 0 {
				studioSelectNoMatch(c, st.query, len(options))
			}
		})
	}
	if stableHint {
		t := tokens(c)
		ui.Field(c, name, func() {
			ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
				renderControl()
				stableFieldMessageSlot(c, description, "")
			})
		})
		return
	}
	f := ui.Field(c, name, renderControl)
	if description != "" {
		f.Description(description)
	}
}

func segmentedControlNoClamp[T comparable](c *ui.Context, key, name string, selected *T, options []components.NativeSelectOption[T]) ui.Element {
	if len(options) == 0 {
		return ui.Element{}
	}
	t := tokens(c)
	trackRadius := t.Radius.Floating
	trackPad := c.Theme().Space(0.75)
	itemRadius := concentricRadius(trackRadius, trackPad)
	segHeight := max(float32(20), t.Control.MD-trackPad*2-2)
	ctx := c
	if key != "" {
		ctx = c.Key(key)
	}
	track := ui.RadioGroup(ctx, func() {
		for _, option := range options {
			active := *selected == option.Value
			numOpt := hasDigit(option.Label)
			span := ui.Span{Text: option.Label, Size: t.Type.Body, Weight: 600}
			if numOpt {
				span.Features = "tnum"
			}
			boldW, _ := c.MeasureText(0, span)
			item := ui.RadioBase(c, selected, option.Value).
				Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
				MinWidth(float32(math.Ceil(float64(boldW)))+t.Density.Stack*2+2).
				MinHeight(segHeight).
				Padding(0, t.Density.Stack).
				Radius(itemRadius).
				Label(option.Label).
				Disabled(option.Disabled)
			if active {
				border := t.Color.BorderSubtle
				if c.Preferences().HighContrast {
					border = stateColor(c, stateActive)
				}
				applyShadow(item.Background(t.Color.Surface).Border(1, border), t.Elevation.XS)
			} else if !option.Disabled && item.Pressed() {
				item.Background(t.Color.SurfacePressed).Border(1, ui.Color{})
			} else if !option.Disabled && item.Hovered() {
				item.Background(t.Color.Surface.Alpha(.6)).Border(1, ui.Color{})
			} else {
				item.Border(1, ui.Color{})
			}
			item.Children(func() {
				label := ui.Text(c, option.Label).SingleLine()
				if numOpt {
					label.FontFeatures("tnum")
				}
				if active {
					label.FontWeight(600).TextColor(t.Color.FgPrimary)
				} else {
					label.FontWeight(500).TextColor(t.Color.FgSecondary)
				}
			})
		}
	}).Row().Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).
		MinHeight(t.Control.MD).
		Padding(trackPad).Radius(trackRadius).
		Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Label(name)
	return track
}

func contextSpeedTierField(c *ui.Context, selected *int, maxContext *int64) {
	limit := int64(0)
	if maxContext != nil && *maxContext > 0 {
		limit = *maxContext
	}
	opts := []components.NativeSelectOption[int]{
		{Value: inferyard.ContextSpeed64K, Label: "64K", Disabled: limit > 0 && int64(inferyard.ContextSpeed64K) > limit},
		{Value: inferyard.ContextSpeed128K, Label: "128K", Disabled: limit > 0 && int64(inferyard.ContextSpeed128K) > limit},
		{Value: inferyard.ContextSpeed256K, Label: "256K", Disabled: limit > 0 && int64(inferyard.ContextSpeed256K) > limit},
	}
	desc := ""
	if limit > 0 && int64(inferyard.ContextSpeed256K) > limit {
		desc = trf(c, "models.serve.drawer.context_limit", "limit", formatContextTokens(limit))
	}
	segmentedField(c, tr(c, "speed.select.context_tier"), desc, selected, opts)
}

func multiSelectFilterToolbar(c *ui.Context, key, label string, query *string, total int, allSelected, noneSelected bool, onSelectAll, onClear func()) {
	if total <= 1 {
		return
	}
	t := tokens(c)
	ui.Row(c.Key(key)).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).
		Padding(t.Density.Tight, t.Density.Row, 0, t.Density.Row).Children(func() {
		if total >= selectSearchThreshold && query != nil {
			ph := tr(c, "common.select.search_placeholder")
			studioTextBox(c.Key(key+"-q"), query, components.TextBoxOptions{LeadingIcon: remixicon.Search()}).
				Grow(1).MinWidth(140).Placeholder(ph).Label(label + " · " + ph)
		} else {
			ui.Box(c).Grow(1)
		}
		if onSelectAll != nil {
			if inlineButton(c, components.ButtonGhost, tr(c, "common.select_all")).Disabled(allSelected).Clicked() {
				onSelectAll()
			}
		}
		if onClear != nil {
			if inlineButton(c, components.ButtonGhost, tr(c, "common.clear_selection")).Disabled(noneSelected).Clicked() {
				onClear()
			}
		}
	})
}
