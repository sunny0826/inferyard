package pages

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
)

func card(c *ui.Context, title string, fn func()) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c).MinWidth(0).Gap(t.Density.CardGap).Padding(t.Card.PaddingY, t.Card.PaddingX), materialCard).
		Children(func() { heading(c, title, 2); fn() })
}

func statusBadge(c *ui.Context, label string, color ui.Color) ui.Element {
	theme := c.Theme()
	t := tokens(c)
	background, foreground := badgeSurfaceColors(theme, color)
	borderColor := ui.Color{}
	if c.Preferences().HighContrast {
		background = theme.Surface
		borderColor = color
	}
	el := ui.Box(c).Shrink(0).AlignSelf(ui.Start).AlignItems(ui.Center).Justify(ui.Center).
		Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Full).
		Background(background).Border(1, borderColor).Label(label)
	el.Children(func() {
		ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(foreground).SingleLine()
	})
	return el
}

func solidContrastFg(solid ui.Color) ui.Color {
	lum := 0.2126*float64(solid.R) + 0.7152*float64(solid.G) + 0.0722*float64(solid.B)
	if lum > 152 {
		return ui.Hex("#111827")
	}
	return ui.Hex("#ffffff")
}

func badgeSurfaceColors(t *ui.Theme, tint ui.Color) (background, foreground ui.Color) {
	return t.Surface.Mix(tint, .12), tint.Mix(t.Text, .3)
}

type phaseProgressOptions struct {
	Labels   []string
	Current  int
	RowLabel string
	Failed   bool
}

func phaseProgress(c *ui.Context, o phaseProgressOptions) {
	t := tokens(c)
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Label(o.RowLabel).Children(func() {
		for i, label := range o.Labels {
			if i > 0 {
				lineColor := t.Color.BorderDefault
				if i <= o.Current {
					lineColor = t.Color.Success.Solid.Alpha(.55)
				}
				ui.Box(c).Height(2).MinWidth(10).MaxWidth(28).Grow(1).Radius(t.Radius.Full).Background(lineColor)
			}
			stepNum := fmt.Sprintf("%d", i+1)
			labelW := boldStableWidth(c, label, t.Type.Caption)
			stepFontSize := c.Theme().Rem(.86)
			switch {
			case i < o.Current:
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).
					Padding(3, t.Density.Row, 3, 4).Radius(t.Radius.Full).Border(1, ui.Color{}).Children(func() {
					ui.Box(c).Size(20, 20).Radius(t.Radius.Full).Shrink(0).
						Background(t.Color.Success.SubtleBg).Border(1, t.Color.Success.Border).
						AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						components.Icon(c, remixicon.Check).Size(12, 12).TextColor(t.Color.Success.Fg)
					})
					ui.Box(c).MinWidth(labelW).Children(func() {
						ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
					})
				})
			case i == o.Current:
				scale := t.Color.Active
				if o.Failed {
					scale = t.Color.Danger
				}
				pill := ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).
					Padding(3, t.Density.Row, 3, 4).Radius(t.Radius.Full).
					Background(scale.SubtleBg).Border(1, scale.Border).
					Description(trf(c, "common.phase.current", "label", label))
				pill.Children(func() {
					if o.Failed {
						ui.Box(c).Size(20, 20).Radius(t.Radius.Full).Shrink(0).
							Background(scale.Solid).Border(1, ui.Color{}).
							AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							ui.Text(c, stepNum).Bold().FontSize(stepFontSize).FontFeatures("tnum").TextColor(solidContrastFg(scale.Solid)).SingleLine()
						})
					} else {
						ui.Box(c).Size(20, 20).Radius(t.Radius.Full).Shrink(0).
							Background(scale.SubtleBg).Border(1, scale.Border).
							AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							dotLoader(c, dots.PatternSpinner, 14, scale.Fg, "")
						})
					}
					ui.Box(c).MinWidth(labelW).Children(func() {
						ui.Text(c, label).Bold().FontSize(t.Type.Caption).TextColor(scale.Fg).SingleLine()
					})
				})
			default:
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).
					Padding(3, t.Density.Row, 3, 4).Radius(t.Radius.Full).Border(1, ui.Color{}).Children(func() {
					ui.Box(c).Size(20, 20).Radius(t.Radius.Full).Shrink(0).
						Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).
						AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Text(c, stepNum).FontSize(stepFontSize).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
					})
					ui.Box(c).MinWidth(labelW).Children(func() {
						ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).SingleLine()
					})
				})
			}
		}
	})
}

func metricCard(c *ui.Context, label, value, detail, note string) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c).MinWidth(0).Gap(t.Metric.Gap).Padding(t.Metric.PaddingY, t.Metric.PaddingX), materialCard).
		Children(func() {
			ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			ui.Text(c, value).Bold().FontSize(t.Type.MetricLarge).FontFeatures("tnum").Selectable()
			if detail != "" {
				ui.Text(c, detail).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			}
			if note != "" {
				ui.Text(c, note).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
			}
		})
}

type taskMetric struct {
	label, value, reason string
}

type taskCardOptions struct {
	kind, name, state string
	color             ui.Color
	active            bool
	metrics           []taskMetric
	status            string
	headerRight       func()
	notice            func()
	actions           func()
}

func taskCard(c *ui.Context, options taskCardOptions) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c).Label(options.name).Gap(t.Density.Stack).Padding(t.Card.Padding), materialInset).Children(func() {
		ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.CardGap).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, options.name).Bold().FontSize(t.Type.Section)
				if options.kind != "" {
					ui.Text(c, options.kind).FontSize(t.Type.Caption).TextColor(c.Theme().TextMuted)
				}
			})
			if options.headerRight != nil {
				options.headerRight()
			} else {
				statusBadge(c, options.state, options.color)
			}
		})
		if options.status != "" {
			ui.Text(c, options.status).TextColor(c.Theme().TextMuted)
		} else {
			columns := max(1, min(3, len(options.metrics)))
			width, _ := c.Size()
			if width < 900 || c.Preferences().TextScale > 1 {
				columns = 1
			}
			ui.Grid(c).Columns(columns).Gap(t.Density.Stack).Children(func() {
				reasonH := captionLineHeight(c)
				for _, metric := range options.metrics {
					ui.Column(c).Gap(t.Density.Tight).Children(func() {
						ui.Text(c, metric.label).FontSize(t.Type.Caption).TextColor(c.Theme().TextMuted)
						ui.Text(c, metric.value).Bold().FontSize(t.Type.Metric).FontFeatures("tnum")
						ui.Box(c).MinHeight(reasonH).Children(func() {
							if metric.reason != "" {
								ui.Text(c, metric.reason).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(c.Theme().TextMuted)
							}
						})
					})
				}
			})
		}
		collapseReveal(c, "task-card-progress", options.active, 0, func() {
			progressBar(c, -1, tr(c, "common.task.download_activity")).Height(t.Density.Tight)
		})
		if options.notice != nil {
			options.notice()
		}
		if options.actions != nil {
			options.actions()
		}
	})
}

func selectField[T comparable](c *ui.Context, name, description string, selected *T, options []components.NativeSelectOption[T]) {
	f := ui.Field(c, name, func() {
		t := tokens(c)
		current := ""
		for _, option := range options {
			if option.Value == *selected {
				current = option.Label
				break
			}
		}
		components.NativeSelect(c, selected, options).Trigger.
			FillWidth().MinWidth(0).
			MinHeight(t.Control.MD).
			Padding(t.Density.Tight, c.Theme().Space(6), t.Density.Tight, t.Density.Stack).
			Radius(t.Radius.Control).
			Label(name).Value(current)
	})
	if description != "" {
		f.Description(description)
	}
}

func disabledSelectField(c *ui.Context, name, description, placeholder string) {
	f := ui.Field(c, name, func() {
		t := tokens(c)
		empty := ""
		parts := components.NativeSelect[string](c, &empty, nil)
		parts.Trigger.
			FillWidth().MinWidth(0).
			MinHeight(t.Control.MD).
			Padding(t.Density.Tight, c.Theme().Space(6), t.Density.Tight, t.Density.Stack).
			Radius(t.Radius.Control).
			Label(name).Value(placeholder).
			Children(func() {
				components.Text(c, placeholder).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
			})
	})
	if description != "" {
		f.Description(description)
	}
}

func segmentedControl[T comparable](c *ui.Context, name string, selected *T, options []components.NativeSelectOption[T]) ui.Element {
	if len(options) == 0 {
		return ui.Element{}
	}
	t := tokens(c)
	idx := 0
	for i, option := range options {
		if option.Value == *selected {
			idx = i
			break
		}
	}
	seg := ui.SegmentedBase(c, &idx, len(options))
	trackRadius := t.Radius.Floating
	trackPad := c.Theme().Space(0.75)
	itemRadius := concentricRadius(trackRadius, trackPad)
	segHeight := max(float32(20), t.Control.MD-trackPad*2-2)
	track := seg.Track.AlignItems(ui.Center).Gap(t.Density.Tight).
		MinHeight(t.Control.MD).
		Padding(trackPad).Radius(trackRadius).
		Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Label(name).
		Children(func() {
			for i, option := range options {
				active := i == idx
				boldW, _ := c.MeasureText(0, ui.Span{Text: option.Label, Size: t.Type.Body, Weight: 600})
				item := seg.Segment(i).
					AlignItems(ui.Center).Justify(ui.Center).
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
					if active {
						label.FontWeight(600).TextColor(t.Color.FgPrimary)
					} else {
						label.FontWeight(500).TextColor(t.Color.FgSecondary)
					}
				})
			}
		})
	if seg.Track.Changed() && idx >= 0 && idx < len(options) && !options[idx].Disabled {
		*selected = options[idx].Value
	}
	return track
}

func segmentedField[T comparable](c *ui.Context, name, description string, selected *T, options []components.NativeSelectOption[T]) {
	if len(options) == 0 {
		return
	}
	f := ui.Field(c, name, func() {
		segmentedControl(c, name, selected, options).AlignSelf(ui.Start)
	})
	if description != "" {
		f.Description(description)
	}
}

type searchableSelectState struct {
	query        string
	lastSelected string
	wasOpen      bool
}

func filterSearchableOptions(options []string, query string) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return options
	}
	prefix := make([]string, 0, len(options))
	contains := make([]string, 0, len(options))
	for _, opt := range options {
		lower := strings.ToLower(opt)
		if strings.HasPrefix(lower, q) {
			prefix = append(prefix, opt)
		} else if strings.Contains(lower, q) {
			contains = append(contains, opt)
		}
	}
	return append(prefix, contains...)
}

func searchableSelectField(c *ui.Context, name, description, placeholder, emptyFormat string, selected *string, options []string) {
	f := ui.Field(c, name, func() {
		t := tokens(c)
		container := ui.Column(c).FillWidth().MaxWidth(420)
		state := ui.Local(container, "searchable-select", func() searchableSelectState {
			return searchableSelectState{query: *selected, lastSelected: *selected}
		})
		if state.lastSelected != *selected {
			state.query = *selected
			state.lastSelected = *selected
		}
		container.Children(func() {
			cb := ui.ComboboxBase(c, &state.query)
			border := t.Color.BorderDefault
			if cb.Input.Focused() {
				border = t.Color.BorderFocus
			}
			applyMaterial(c, cb.Input.FillWidth().Label(name).Placeholder(placeholder).
				MinHeight(t.Control.MD).
				Padding(c.Theme().Space(1.75), t.Density.Stack), materialControl).Border(1, border)

			visible := options
			if cb.Filtering() {
				visible = filterSearchableOptions(options, state.query)
			}
			cb.Popup(func(panel ui.Element) {
				popupPad := t.Density.Tight
				itemRadius := concentricRadius(t.Radius.Floating, popupPad)
				applyMaterial(c, panel.FillWidth().MinWidth(260).MaxHeight(260).
					Padding(popupPad), materialFloating).
					Children(func() {
						ui.Scroll(c).MaxHeight(248).Children(func() {
							ui.Column(c).FillWidth().Gap(t.Density.Hairline).Children(func() {
								if len(visible) == 0 {
									msg := tr(c, "common.select.empty")
									if len(options) > 0 {
										msg = fmt.Sprintf(emptyFormat, strings.TrimSpace(state.query))
									}
									ui.Text(c, msg).TextColor(t.Color.FgSecondary).Padding(t.Density.Inset, t.Density.Row)
									return
								}
								for _, opt := range visible {
									item := cb.Item(opt).FillWidth().Label(opt).
										Padding(t.Density.Inset, t.Density.Row).
										Radius(itemRadius)
									if item.Highlighted() {
										item.Background(t.Color.SurfaceHover)
									}
									picked := opt == *selected
									item.Children(func() {
										ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
											ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
												if picked {
													components.Icon(c, remixicon.Check).Size(13, 13).TextColor(t.Color.FgPrimary).Role(ui.RoleNone)
												}
											})
											label := ui.Text(c, opt).SingleLine().Grow(1).MinWidth(0)
											if picked {
												label.Bold()
											}
										})
									})
								}
							})
						})
					})
				attachedEntrance(c, panel, motionMenu, 260)
			})
			if chosen, ok := cb.Chosen(); ok {
				*selected = chosen
				state.query = chosen
				state.lastSelected = chosen
			} else if state.wasOpen && !cb.Open() {
				state.query = *selected
			}
			state.wasOpen = cb.Open()
		})
	})
	if description != "" {
		f.Description(description)
	}
}

// popoverMotion is how a popover opens: from below or above its trigger
// (motionMenu) or beside it (motionSubmenu), and how wide it is, which
// tones its bounce down.
type popoverMotion struct {
	kind  motionKind
	width float32
}

func studioPopover(c *ui.Context, anchor ui.Element, open *bool, motion popoverMotion, build func(panel ui.Element)) ui.Element {
	t := tokens(c)
	if open != nil && *open {
		suppressTooltipFor(c, anchor)
	}
	return ui.PopoverBase(c, anchor, open, func(panel ui.Element) {
		applyMaterial(c, panel.Column().Padding(t.Card.Padding).Gap(t.Density.Stack).
			Margin(t.Density.Row, 0, 0, 0).TextColor(t.Color.FgPrimary).Clip().
			AttachEdgeMargin(t.Density.Stack), materialFloating).
			Radius(t.Radius.Surface)
		if k := ui.Local(panel, "motion.kind", func() motionKind { return motion.kind }); k != nil {
			*k = motion.kind
		}
		if build != nil {
			build(panel)
		}
		attachedEntrance(c, panel, motion.kind, motion.width)
	})
}

// popoverBody builds a popover's content in a column that follows the
// surface a little later (principle e), sliding from the trigger's side.
func popoverBody(c *ui.Context, panel ui.Element, fn func()) {
	t := tokens(c)
	kind := motionMenu
	if k := ui.Local(panel, "motion.kind", func() motionKind { return motionMenu }); k != nil {
		kind = *k
	}
	side := attachedSide(panel)
	var x, y float32
	if kind == motionSubmenu && side.dx != 0 {
		x = -side.dx * 8
	} else {
		y = -side.dy * 6
	}
	panel.Children(func() {
		body := ui.Column(c).FillWidth().Grow(1).MinHeight(0).Gap(t.Density.Stack)
		contentEntrance(c, body, kind, x, y)
		body.Children(fn)
	})
}
