package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
	"inferyard/studio/internal/inferyard"
)

const selectSearchThreshold = 6

type selectSearchState struct {
	query string
}

type richSelectOption[T comparable] struct {
	Value    T
	Label    string
	Display  string
	Disabled bool
	Leading  func()
	Trailing func()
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
	txt, _ := studioSelectItemRowFaded(c, label, active, disabled)
	return txt
}

func studioSelectItemRowFaded(c *ui.Context, label string, active, disabled bool) (ui.Element, bool) {
	t := tokens(c)
	fg := t.Color.FgPrimary
	if disabled {
		fg = t.Color.FgTertiary
	}
	weight := pick(active, 500, 400)
	var txt ui.Element
	var overflowed bool
	ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		txt, overflowed = fadedMenuText(c, label, t.Type.Body, weight, fg)
		if active {
			components.Icon(c, remixicon.Check).Size(14, 14).Shrink(0).TextColor(t.Color.Accent).Role(ui.RoleNone)
		}
	})
	return txt, overflowed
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

func renderStudioSelect[T comparable](c *ui.Context, key, name string, selected *T, options []richSelectOption[T], minPopupW float32, rich bool) {
	t := tokens(c)
	var currentOpt *richSelectOption[T]
	for i := range options {
		if options[i].Value == *selected {
			currentOpt = &options[i]
			break
		}
	}
	currentValue, currentDisplay := "", ""
	if currentOpt != nil {
		currentValue = currentOpt.Label
		currentDisplay = currentOpt.Display
		if currentDisplay == "" {
			currentDisplay = currentOpt.Label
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
	var triggerTxt ui.Element
	sel.Trigger.FillWidth().MinWidth(0).Disabled(len(options) == 0).Label(name).Value(currentValue).Children(func() {
		if !rich {
			triggerTxt = ui.Text(c, currentDisplay).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
			return
		}
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if currentOpt != nil && currentOpt.Leading != nil {
				currentOpt.Leading()
			}
			fg := t.Color.FgPrimary
			if currentOpt != nil && currentOpt.Leading == nil && currentOpt.Trailing == nil {
				if zero, ok := any(*selected).(string); ok && zero == "" {
					fg = t.Color.FgSecondary
				}
			}
			triggerTxt = ui.Text(c, currentDisplay).TextColor(fg).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
			if currentOpt != nil && currentOpt.Trailing != nil {
				currentOpt.Trailing()
			}
		})
	})
	tooltipOnParentIfTruncated(c, sel.Trigger, triggerTxt, currentDisplay, currentValue, t.Type.Body, 400)
	sel.Popup(func(panel ui.Element) {
		winW, _ := c.Size()
		triggerW := sel.Trigger.LayoutBounds().W
		maxPopupW := max(minPopupW, min(max(triggerW, float32(420)), max(float32(280), winW-32)))
		panel.MinWidth(minPopupW).MaxWidth(maxPopupW)
		if len(options) >= selectSearchThreshold {
			ph := tr(c, "common.select.search_placeholder")
			sel.SearchField(&st.query).Placeholder(ph).Label(name + " · " + ph)
		}
		matched := 0
		verticalFadeScroll(c, "sel-"+key+"-"+name, 280, name, func() {
			for _, opt := range options {
				opt := opt
				display := opt.Display
				if display == "" {
					display = opt.Label
				}
				if !selectQueryMatches(st.query, opt.Label, display) {
					continue
				}
				matched++
				active := opt.Value == *selected
				item := sel.Item(opt.Value).Label(opt.Label).Disabled(opt.Disabled)
				var overflowed bool
				item.Children(func() {
					if !rich {
						_, overflowed = studioSelectItemRowFaded(c, display, active, opt.Disabled)
						return
					}
					ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						if opt.Leading != nil {
							opt.Leading()
						}
						fg := t.Color.FgPrimary
						if opt.Disabled {
							fg = t.Color.FgTertiary
						}
						_, overflowed = fadedMenuText(c, display, t.Type.Body, pick(active, 500, 400), fg)
						if opt.Trailing != nil {
							opt.Trailing()
						}
						if active {
							components.Icon(c, remixicon.Check).Size(14, 14).Shrink(0).TextColor(t.Color.Accent).Role(ui.RoleNone)
						}
					})
				})
				if overflowed || display != opt.Label {
					studioTooltip(c, item, opt.Label)
				}
			}
		})
		if matched == 0 {
			studioSelectNoMatch(c, st.query, len(options))
		}
	})
}

func studioSelectField[T comparable](c *ui.Context, key, name, description string, selected *T, options []components.NativeSelectOption[T], stableHint bool) {
	rich := make([]richSelectOption[T], len(options))
	for i, opt := range options {
		rich[i] = richSelectOption[T]{Value: opt.Value, Label: opt.Label, Disabled: opt.Disabled}
	}
	renderControl := func() { renderStudioSelect(c, key, name, selected, rich, 220, false) }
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

func richSelectField[T comparable](c *ui.Context, key, name, description string, selected *T, options []richSelectOption[T]) {
	f := ui.Field(c, name, func() { renderStudioSelect(c, key, name, selected, options, 240, true) })
	if description != "" {
		f.Description(description)
	}
}

func stripComputeBackendPrefix(label, backend string) string {
	badgeLabel := core.ComputeBackendLabel(backend)
	if badgeLabel == "" {
		return label
	}
	return strings.TrimPrefix(label, "["+badgeLabel+"] ")
}

func (s *viewState) engineSelectField(c *ui.Context, key, name, description string, selected *string, options []components.NativeSelectOption[string]) {
	t := tokens(c)
	rich := make([]richSelectOption[string], len(options))
	for i, opt := range options {
		opt := opt
		item := richSelectOption[string]{Value: opt.Value, Label: opt.Label, Display: opt.Label, Disabled: opt.Disabled}
		if strings.TrimSpace(opt.Value) != "" {
			hint, backend := s.engineIconHint(opt.Value), s.engineComputeBackendByName(opt.Value)
			item.Leading = func() {
				ui.Box(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					renderBrandEngineIcon(c, hint, 15, t.Color.FgPrimary)
				})
			}
			if core.ComputeBackendLabel(backend) != "" {
				item.Display = stripComputeBackendPrefix(opt.Label, backend)
				item.Trailing = func() { computeBackendBadge(c, backend) }
			}
		}
		rich[i] = item
	}
	richSelectField(c, key, name, description, selected, rich)
}

func (s *viewState) modelSelectField(c *ui.Context, key, name, description string, selected *string, options []components.NativeSelectOption[string]) {
	rich := make([]richSelectOption[string], len(options))
	for i, opt := range options {
		opt := opt
		item := richSelectOption[string]{Value: opt.Value, Label: opt.Label, Display: opt.Label, Disabled: opt.Disabled}
		if strings.TrimSpace(opt.Value) != "" {
			hint := strings.TrimSpace(s.modelIconHint(opt.Value) + " " + opt.Label)
			item.Leading = func() {
				ui.Box(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					renderBrandModelIcon(c, hint, 15)
				})
			}
		}
		rich[i] = item
	}
	richSelectField(c, key, name, description, selected, rich)
}

func keyValueRowWithIcon(c *ui.Context, label, value string, mono bool, icon func()) {
	t := tokens(c)
	row := ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Section).Padding(t.Density.Tight, 0)
	labelW := kvLabelWidthFor(c, containerWidth(c, row, 0))
	row.Children(func() {
		lblEl := ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Width(labelW).Shrink(0).SingleLine()
		studioTooltipIfTruncated(c, lblEl, label, label, t.Type.Caption, false)
		ui.Row(c).Grow(1).MinWidth(140).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if icon != nil {
				ui.Box(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(icon)
			}
			text := ui.Text(c, value).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).Selectable()
			if mono {
				text.FontFeatures("tnum")
			}
		})
	})
}

func segmentedControlNoClamp[T comparable](c *ui.Context, key, name string, selected *T, options []components.NativeSelectOption[T]) ui.Element {
	if len(options) == 0 {
		return ui.Element{}
	}
	t := tokens(c)
	trackRadius, trackPad := t.Radius.Floating, c.Theme().Space(0.75)
	itemRadius := concentricRadius(trackRadius, trackPad)
	segHeight := max(float32(20), t.Control.MD-trackPad*2-2)
	stripKey := "segnc-" + key + "-" + name
	return horizontalFadeStrip(c, stripKey, fadeStripOptions{MaxWidthPercent: 100, ShowArrows: true}, func() {
		ctx := c
		if key != "" {
			ctx = c.Key(key)
		}
		stateHost := ui.Box(ctx).Shrink(0)
		lastVal := ui.Local(stateHost, "segnc-last", func() T { return *selected })
		changedSel := *lastVal != *selected
		*lastVal = *selected
		stateHost.Children(func() {
			ui.RadioGroup(c, func() {
				for _, option := range options {
					item := ui.RadioBase(c, selected, option.Value)
					active := *selected == option.Value
					styleSegmentedItem(c, item, option.Label, active, option.Disabled, segHeight, itemRadius)
					if active && changedSel {
						item.ScrollIntoView(ui.ScrollIntoViewOptions{Inline: ui.ScrollCenter, Animation: &ui.Smooth})
					}
				}
			}).Row().Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).
				MinHeight(t.Control.MD).Padding(trackPad).Radius(trackRadius).
				Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Label(name)
		})
	})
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
		if onSelectAll != nil && inlineButton(c, components.ButtonGhost, tr(c, "common.select_all")).Disabled(allSelected).Clicked() {
			onSelectAll()
		}
		if onClear != nil && inlineButton(c, components.ButtonGhost, tr(c, "common.clear_selection")).Disabled(noneSelected).Clicked() {
			onClear()
		}
	})
}
