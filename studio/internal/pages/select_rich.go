package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

type richSelectOption[T comparable] struct {
	Value    T
	Label    string
	Display  string
	Disabled bool
	Leading  func()
	Trailing func()
}

func richSelectField[T comparable](c *ui.Context, key, name, description string, selected *T, options []richSelectOption[T]) {
	f := ui.Field(c, name, func() {
		t := tokens(c)
		var currentOpt *richSelectOption[T]
		for i := range options {
			if options[i].Value == *selected {
				currentOpt = &options[i]
				break
			}
		}
		currentValue := ""
		currentDisplay := ""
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
		sel.Trigger.FillWidth().MinWidth(0).Label(name).Value(currentValue).Children(func() {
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
				ui.Text(c, currentDisplay).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
				if currentOpt != nil && currentOpt.Trailing != nil {
					currentOpt.Trailing()
				}
			})
		})
		sel.Popup(func(panel ui.Element) {
			panel.MinWidth(240)
			components.ScrollView(c, components.ScrollViewOptions{}).Label(name).MaxHeight(280).Children(func() {
				for _, opt := range options {
					opt := opt
					display := opt.Display
					if display == "" {
						display = opt.Label
					}
					item := sel.Item(opt.Value).Label(opt.Label).Disabled(opt.Disabled)
					item.Children(func() {
						ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
							if opt.Leading != nil {
								opt.Leading()
							}
							fg := t.Color.FgPrimary
							if opt.Disabled {
								fg = t.Color.FgTertiary
							}
							ui.Text(c, display).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
							if opt.Trailing != nil {
								opt.Trailing()
							}
							if opt.Value == *selected {
								components.Icon(c, remixicon.Check).Size(14, 14).Shrink(0).TextColor(t.Color.Accent)
							}
						})
					})
				}
			})
		})
	})
	if description != "" {
		f.Description(description)
	}
}

func stripComputeBackendPrefix(label, backend string) string {
	badgeLabel := core.ComputeBackendLabel(backend)
	if badgeLabel == "" {
		return label
	}
	prefix := "[" + badgeLabel + "] "
	if strings.HasPrefix(label, prefix) {
		return strings.TrimPrefix(label, prefix)
	}
	return label
}

func (s *viewState) engineSelectField(c *ui.Context, key, name, description string, selected *string, options []components.NativeSelectOption[string]) {
	t := tokens(c)
	rich := make([]richSelectOption[string], 0, len(options))
	for _, opt := range options {
		opt := opt
		item := richSelectOption[string]{
			Value:    opt.Value,
			Label:    opt.Label,
			Display:  opt.Label,
			Disabled: opt.Disabled,
		}
		if strings.TrimSpace(opt.Value) != "" {
			hint := s.engineIconHint(opt.Value)
			backend := s.engineComputeBackendByName(opt.Value)
			item.Leading = func() {
				ui.Box(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					renderBrandEngineIcon(c, hint, 15, t.Color.FgPrimary)
				})
			}
			if core.ComputeBackendLabel(backend) != "" {
				item.Display = stripComputeBackendPrefix(opt.Label, backend)
				item.Trailing = func() {
					computeBackendBadge(c, backend)
				}
			}
		}
		rich = append(rich, item)
	}
	richSelectField(c, key, name, description, selected, rich)
}

func (s *viewState) modelSelectField(c *ui.Context, key, name, description string, selected *string, options []components.NativeSelectOption[string]) {
	rich := make([]richSelectOption[string], 0, len(options))
	for _, opt := range options {
		opt := opt
		item := richSelectOption[string]{
			Value:    opt.Value,
			Label:    opt.Label,
			Display:  opt.Label,
			Disabled: opt.Disabled,
		}
		if strings.TrimSpace(opt.Value) != "" {
			hint := strings.TrimSpace(s.modelIconHint(opt.Value) + " " + opt.Label)
			item.Leading = func() {
				ui.Box(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					renderBrandModelIcon(c, hint, 15)
				})
			}
		}
		rich = append(rich, item)
	}
	richSelectField(c, key, name, description, selected, rich)
}

func keyValueRowWithIcon(c *ui.Context, label, value string, mono bool, icon func()) {
	t := tokens(c)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).Children(func() {
		ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Width(132).Shrink(0).SingleLine()
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if icon != nil {
				ui.Box(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(icon)
			}
			text := ui.Text(c, value).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
			if mono {
				text.FontFeatures("tnum")
			}
		})
	})
}
