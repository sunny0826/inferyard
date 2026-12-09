package pages

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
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
	el := ui.Box(c).Shrink(0).MaxWidthPercent(100).MinWidth(0).AlignSelf(ui.Start).AlignItems(ui.Center).Justify(ui.Center).
		Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Full).
		Background(background).Border(1, borderColor).Label(label)
	var txtEl ui.Element
	el.Children(func() {
		txtEl = ui.Text(c, label).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(foreground).MinWidth(0).SingleLine()
	})
	tooltipOnParentIfTruncated(c, el, txtEl, label, t.Type.Caption, 400)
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
	row := ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Label(o.RowLabel)
	showConnectors := !compactForWidth(c, containerWidth(c, row, 0), 500)
	row.Children(func() {
		for i, label := range o.Labels {
			if i > 0 && showConnectors {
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
	box := applyMaterial(c, ui.Column(c).MinWidth(0).Gap(t.Metric.Gap).Padding(t.Metric.PaddingY, t.Metric.PaddingX), materialCard)
	valSize := fitMetricScale(c, []string{value}, t.Type.MetricLarge, 700, max(float32(100), containerWidth(c, box, 240)-t.Metric.PaddingX*2))
	box.Children(func() {
		ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		ui.Text(c, value).Bold().FontSize(valSize).FontFeatures("tnum").Selectable()
		if detail != "" {
			prettyText(c, detail).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		}
		if note != "" {
			prettyText(c, note).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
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
	cardBox := applyMaterial(c, ui.Column(c).Label(options.name).FillWidth().MinWidth(0).Gap(t.Density.Stack).Padding(t.Card.Padding), materialInset)
	cardW := max(float32(200), containerWidth(c, cardBox, 0)-t.Card.Padding*2)
	cardBox.Children(func() {
		ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.CardGap).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				balancedText(c, options.name).Bold().FontSize(t.Type.Section)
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
			prettyText(c, options.status).TextColor(c.Theme().TextMuted)
		} else {
			columns := gridColumnsForWidth(c, cardW, 200, t.Density.Stack, max(1, min(3, len(options.metrics))))
			colW := max(float32(120), (cardW-t.Density.Stack*float32(max(0, columns-1)))/float32(columns))
			vals := make([]string, len(options.metrics))
			for i, m := range options.metrics {
				vals[i] = m.value
			}
			valSize := fitMetricScale(c, vals, t.Type.Metric, 700, colW)
			ui.Grid(c).Columns(columns).Gap(t.Density.Stack).Children(func() {
				reasonH := captionLineHeight(c)
				for _, metric := range options.metrics {
					ui.Column(c).MinWidth(0).Gap(t.Density.Tight).Children(func() {
						ui.Text(c, metric.label).FontSize(t.Type.Caption).TextColor(c.Theme().TextMuted)
						ui.Text(c, metric.value).Bold().FontSize(valSize).FontFeatures("tnum")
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
		collapseReveal(c, "task-card-notice", options.notice != nil, 0, func() {
			if options.notice != nil {
				options.notice()
			}
		})
		collapseReveal(c, "task-card-actions", options.actions != nil, 0, func() {
			if options.actions != nil {
				options.actions()
			}
		})
	})
}

func selectField[T comparable](c *ui.Context, name, description string, selected *T, options []components.NativeSelectOption[T]) {
	studioSelectField(c, "", name, description, selected, options, false)
}

func disabledSelectField(c *ui.Context, name, description, placeholder string) {
	f := ui.Field(c, name, func() {
		t := tokens(c)
		ui.Box(c).FillWidth().Disabled(true).Children(func() {
			empty := ""
			parts := studioSelect(c, &empty)
			var txt ui.Element
			parts.Trigger.
				Disabled(true).
				FillWidth().MinWidth(0).
				Label(name).Value(placeholder).
				Children(func() {
					txt = components.Text(c, placeholder).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
				})
			tooltipOnParentIfTruncated(c, parts.Trigger, txt, placeholder, t.Type.Body, 400)
		})
	})
	if description != "" {
		f.Description(description)
	}
}

func applySegmentedItemBg(c *ui.Context, item ui.Element, active, disabled bool) {
	t := tokens(c)
	if active {
		border := t.Color.BorderSubtle
		if c.Preferences().HighContrast {
			border = stateColor(c, stateActive)
		}
		applyShadow(item.Background(t.Color.Surface).Border(1, border), t.Elevation.XS)
		return
	}
	applyHoverPressBg(item, ui.Color{}, t.Color.Surface.Alpha(.6), t.Color.SurfacePressed, disabled).Border(1, ui.Color{})
}

func styleSegmentedItem(c *ui.Context, item ui.Element, label string, active, disabled bool, segHeight, itemRadius float32) {
	t := tokens(c)
	numOpt := hasDigit(label)
	span := ui.Span{Text: label, Size: t.Type.Body, Weight: 600}
	if numOpt {
		span.Features = "tnum"
	}
	boldW, _ := c.MeasureText(0, span)
	item.Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
		MinWidth(float32(math.Ceil(float64(boldW)))+t.Density.Stack*2+2).
		MinHeight(segHeight).Padding(0, t.Density.Stack).Radius(itemRadius).
		Label(label).Disabled(disabled)
	applySegmentedItemBg(c, item, active, disabled)
	item.Children(func() {
		txt := ui.Text(c, label).SingleLine()
		if numOpt {
			txt.FontFeatures("tnum")
		}
		if active {
			txt.FontWeight(600).TextColor(t.Color.FgPrimary)
		} else {
			txt.FontWeight(500).TextColor(t.Color.FgSecondary)
		}
	})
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
	return horizontalFadeStrip(c, "seg-"+name, fadeStripOptions{MaxWidthPercent: 100, ShowArrows: true}, func() {
		seg := ui.SegmentedBase(c, &idx, len(options))
		trackRadius, trackPad := t.Radius.Floating, c.Theme().Space(0.75)
		itemRadius := concentricRadius(trackRadius, trackPad)
		segHeight := max(float32(20), t.Control.MD-trackPad*2-2)
		lastIdx := ui.Local(seg.Track, "seg-last", func() int { return idx })
		changedSel := *lastIdx != idx
		*lastIdx = idx
		seg.Track.Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).
			MinHeight(t.Control.MD).Padding(trackPad).Radius(trackRadius).
			Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Label(name).
			Children(func() {
				for i, option := range options {
					segEl := seg.Segment(i)
					styleSegmentedItem(c, segEl, option.Label, i == idx, option.Disabled, segHeight, itemRadius)
					if i == idx && changedSel {
						segEl.ScrollIntoView(ui.ScrollIntoViewOptions{Inline: ui.ScrollCenter, Animation: &ui.Smooth})
					}
				}
			})
		if seg.Track.Changed() && idx >= 0 && idx < len(options) && !options[idx].Disabled {
			*selected = options[idx].Value
		}
	})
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

type searchableSelectSpec struct {
	Name        string
	Description string
	Placeholder string
	EmptyFormat string
	Options     []string
}

func searchableSelectField(c *ui.Context, selected *string, spec searchableSelectSpec) {
	name, description, placeholder, emptyFormat, options := spec.Name, spec.Description, spec.Placeholder, spec.EmptyFormat, spec.Options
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
				winW, _ := c.Size()
				maxPopupW := max(float32(280), min(float32(520), winW-32))
				applyMaterial(c, panel.FillWidth().MinWidth(260).MaxWidth(maxPopupW).MaxHeight(260).
					Padding(popupPad), materialFloating).
					Children(func() {
						verticalFadeScroll(c, "combo-"+name, 248, name, func() {
							ui.Column(c).FillWidth().Gap(t.Density.Hairline).Children(func() {
								if len(visible) == 0 {
									msg := tr(c, "common.select.empty")
									if len(options) > 0 {
										msg = fmt.Sprintf(emptyFormat, strings.TrimSpace(state.query))
									}
									prettyText(c, msg).TextColor(t.Color.FgSecondary).Padding(t.Density.Inset, t.Density.Row)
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
									weight := pick(picked, 700, 400)
									var overflowed bool
									item.Children(func() {
										ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
											ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
												if picked {
													components.Icon(c, remixicon.Check).Size(13, 13).TextColor(t.Color.FgPrimary).Role(ui.RoleNone)
												}
											})
											_, overflowed = fadedMenuText(c, opt, t.Type.Body, weight, t.Color.FgPrimary)
										})
									})
									if overflowed {
										studioTooltip(c, item, opt)
									}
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
		applyMaterial(c, panel.Lang(uiLang(c)).Column().Padding(t.Card.Padding).Gap(t.Density.Stack).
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

func popoverBody(c *ui.Context, panel ui.Element, fn func()) {
	t := tokens(c)
	kind := motionMenu
	if k := ui.Local(panel, "motion.kind", func() motionKind { return motionMenu }); k != nil {
		kind = *k
	}
	side := attachedSide(panel)
	var x, y float32
	if kind == motionSubmenu && side.DX != 0 {
		x = -side.DX * 8
	} else {
		y = -side.DY * 6
	}
	panel.Children(func() {
		body := ui.Column(c).FillWidth().Grow(1).MinHeight(0).Gap(t.Density.Stack)
		contentEntrance(c, body, kind, x, y)
		body.Children(fn)
	})
}
