package pages

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/l10n"
)

func shareCardCanvasWidth(ratio shareCardRatio) int {
	return pick(ratio == shareRatioPortrait, 580, 1120)
}

func renderShareCardView(c *ui.Context, spec shareCardSpec, opts shareCardOptions, onMeasured func(float32)) {
	dark := resolveShareCardDark(opts.ThemeMode, opts.StudioDark)
	pal, th, portrait := deriveShareCardPalette(opts.Accent, dark), shareCardThemeFor(opts.Accent, dark), opts.Ratio == shareRatioPortrait
	loc := cmp.Or(opts.Locale, l10n.CurrentLocale())
	padV, padH, gap := pick(portrait, float32(30), float32(38)), pick(portrait, float32(26), float32(42)), pick(portrait, float32(22), float32(26))

	ui.Themed(c, th).FillWidth().Children(func() {
		root := ui.Column(c).Lang(loc).FillWidth().Background(pal.bg).TextColor(pal.ink).Padding(padV, padH, padV-6, padH).Gap(gap)
		root.Draw(func(_ *ui.Painter, r ui.Rect) {
			if onMeasured != nil && r.H > 0 {
				onMeasured(r.Y + r.H)
			}
		})
		root.Children(func() {
			renderShareCardHeader(c, pal, spec, opts, loc, portrait)
			switch opts.Template {
			case shareTemplatePareto:
				if shareCardCountParetoPoints(spec.Entries) >= 2 {
					drawParetoScatterChart(c, pal, spec.Entries, loc, portrait)
				} else {
					renderShareCardLeaderboard(c, pal, spec, loc, portrait)
				}
			case shareTemplateSingle:
				renderShareCardSingle(c, pal, spec, loc, portrait)
			case shareTemplateLeaderboard:
				renderShareCardLeaderboard(c, pal, spec, loc, portrait)
			default:
				renderShareCardQwenGrid(c, pal, spec, loc, portrait)
			}
			renderShareCardFooter(c, pal, spec, opts, loc)
		})
	})
}

func shareCardShownCount(spec shareCardSpec, opts shareCardOptions) (shown, total int) {
	total = len(spec.Entries)
	switch opts.Template {
	case shareTemplateQwenGrid:
		return min(4, total), total
	case shareTemplateLeaderboard:
		return min(8, total), total
	default:
		return total, total
	}
}

func shareCardHardwareText(spec shareCardSpec, opts shareCardOptions, loc string) string {
	if opts.HideHardware {
		return l10n.T(loc, "share_card.hardware.hidden")
	}
	return strings.TrimSpace(spec.Hardware)
}

func renderShareCardHeader(c *ui.Context, pal shareCardPalette, spec shareCardSpec, opts shareCardOptions, loc string, portrait bool) {
	titleSize := pick(portrait, float32(19.5), float32(24))
	showBrand := opts.Template == shareTemplateSingle && len(spec.Entries) > 0
	titleBlock := func() {
		hCenter(c, 14, func() {
			if showBrand {
				shareCardBrandBox(c, 44, 11, 9, spec.Entries[0].BrandHint, pal)
			}
			ui.Column(c).MinWidth(0).Gap(4).Children(func() {
				if spec.Kicker != "" {
					ui.Text(c, strings.ToUpper(spec.Kicker)).FontWeight(700).FontSize(11).LetterSpacing(0.8).TextColor(pal.accent).SingleLine()
				}
				title, sub := spec.Title, spec.Subtitle
				if showBrand {
					title, sub = spec.Entries[0].Name, cmp.Or(spec.Entries[0].Subtitle, sub)
				}
				ui.Text(c, title).FontWeight(750).FontSize(titleSize).TextColor(pal.ink).SingleLine().TruncateMiddle()
				if shown, total := shareCardShownCount(spec, opts); shown > 0 && shown < total {
					sub = joinNonEmptyParts(sub, l10n.Tf(loc, "share_card.subtitle.showing", "shown", shown, "total", total))
				}
				if sub != "" {
					ui.Text(c, sub).FontSize(13).FontFeatures("tnum").TextColor(pal.muted).SingleLine().TruncateMiddle()
				}
			})
		}).MinWidth(0)
	}
	hwText := shareCardHardwareText(spec, opts, loc)
	if portrait {
		vStack(c, 8, func() {
			titleBlock()
			if hwText != "" {
				ui.Text(c, hwText).FontSize(12).FontWeight(500).FontFeatures("tnum").TextColor(pal.muted).SingleLine().TruncateMiddle()
			}
		})
		return
	}
	ui.Row(c).FillWidth().AlignItems(ui.End).Justify(ui.SpaceBetween).Gap(16).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(titleBlock)
		if hwText != "" {
			ui.Text(c, hwText).FontSize(12.5).FontWeight(500).FontFeatures("tnum").TextColor(pal.muted).SingleLine().Shrink(0)
		}
	})
}

func renderShareCardFooter(c *ui.Context, pal shareCardPalette, spec shareCardSpec, opts shareCardOptions, loc string) {
	vStack(c, 12, func() {
		ui.Box(c).FillWidth().Height(1).Background(pal.rule)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(12).Children(func() {
			hShrink(c, 8, func() {
				ui.Box(c).Size(18, 18).Shrink(0).Radius(5).Background(pal.ink).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Text(c, "IY").FontWeight(800).FontSize(9).TextColor(pal.bg).SingleLine()
				})
				ui.Text(c, joinNonEmptyParts(l10n.T(loc, "share_card.footer.brand"), spec.BundleLabel)).FontWeight(600).FontSize(11.5).TextColor(pal.muted).SingleLine()
			})
			ui.Text(c, joinNonEmptyParts(spec.DateLabel, shareCardHardwareText(spec, opts, loc))).FontSize(11.5).FontFeatures("tnum").
				TextColor(pal.faint).MinWidth(0).SingleLine().TruncateMiddle()
		})
	})
}

func buildQwenPanels(loc string, entries []shareCardEntry) []qwenMetricPanel {
	var panels []qwenMetricPanel
	addIfAny := func(title, sub string, minCeil, fixedMax float64, fixedTicks []float64, fmtFn func(float64) string, extract func(shareCardEntry) *float64) {
		vals, maxV, count := make([]*float64, len(entries)), 0.0, 0
		for i, e := range entries {
			if v := extract(e); v != nil {
				vals[i], count, maxV = v, count+1, max(maxV, *v)
			}
		}
		if count == 0 {
			return
		}
		ceil, ticks := fixedMax, fixedTicks
		if ceil <= 0 {
			ceil, ticks = niceAxisScale(maxV, minCeil)
		}
		panels = append(panels, qwenMetricPanel{Title: title, Subtitle: sub, Max: ceil, Ticks: ticks, Values: vals, Format: fmtFn})
	}
	fmtOne := func(v float64) string { return fmt.Sprintf("%.1f", v) }
	fmtInt := func(v float64) string { return fmt.Sprintf("%.0f", v) }

	addIfAny(l10n.T(loc, "common.metric.score"), l10n.T(loc, "share_card.unit.score_pct"), 100, 100, []float64{100, 75, 50, 25}, fmtOne, func(e shareCardEntry) *float64 { return e.ScorePct })
	addIfAny(l10n.T(loc, "common.metric.decode_speed"), l10n.T(loc, "share_card.unit.tps_higher"), 10, 0, nil, fmtOne, func(e shareCardEntry) *float64 { return e.DecodeTPS })
	addIfAny(l10n.T(loc, "common.metric.output_throughput"), l10n.T(loc, "share_card.unit.tps_higher"), 10, 0, nil, fmtOne, func(e shareCardEntry) *float64 { return e.OutputTPS })
	addIfAny(l10n.T(loc, "common.metric.process_memory"), l10n.T(loc, "share_card.unit.gib_lower"), 8, 0, nil, fmtOne, func(e shareCardEntry) *float64 { return e.PeakMemGiB })

	var catOrder []string
	type catSummary struct {
		label      string
		total      int64
		mixedTotal bool
	}
	catMeta := map[string]*catSummary{}
	for _, e := range entries {
		for _, cat := range e.Categories {
			if cat.Total <= 0 {
				continue
			}
			if existing, ok := catMeta[cat.ID]; !ok {
				catMeta[cat.ID] = &catSummary{label: cat.Label, total: cat.Total}
				if cat.ID == "structured" {
					catOrder = append([]string{cat.ID}, catOrder...)
				} else {
					catOrder = append(catOrder, cat.ID)
				}
			} else if existing.total != cat.Total {
				existing.mixedTotal = true
			}
		}
	}
	for _, cid := range catOrder {
		if len(panels) >= 8 {
			break
		}
		meta := catMeta[cid]
		if meta.mixedTotal {
			addIfAny(meta.label, l10n.T(loc, "share_card.unit.score_pct"), 100, 100, []float64{100, 75, 50, 25}, fmtOne, func(e shareCardEntry) *float64 {
				for _, cat := range e.Categories {
					if cat.ID == cid && cat.Total > 0 {
						v := float64(cat.Passed) * 100 / float64(cat.Total)
						return &v
					}
				}
				return nil
			})
			continue
		}
		tot := float64(meta.total)
		addIfAny(meta.label, fmt.Sprintf("/ %d", meta.total), tot, tot, []float64{tot, tot * 0.75, tot * 0.5, tot * 0.25}, fmtInt, func(e shareCardEntry) *float64 {
			for _, cat := range e.Categories {
				if cat.ID == cid && cat.Total > 0 {
					v := float64(cat.Passed)
					return &v
				}
			}
			return nil
		})
	}
	if len(panels) < 8 {
		addIfAny(l10n.T(loc, "common.metric.median_latency"), l10n.T(loc, "share_card.unit.sec_lower"), 1, 0, nil, fmtOne, func(e shareCardEntry) *float64 { return e.LatencyP50Sec })
	}
	return panels
}

func renderShareCardQwenGrid(c *ui.Context, pal shareCardPalette, spec shareCardSpec, loc string, portrait bool) {
	entries := spec.Entries[:min(4, len(spec.Entries))]
	if len(entries) == 0 {
		return
	}
	twoUp, panels := len(entries) == 2, buildQwenPanels(loc, entries)
	cols := pick(portrait || len(panels) <= 2, min(2, max(1, len(panels))), pick(len(panels) == 3, 3, 4))
	ui.Grid(c).FillWidth().Columns(cols).Gap(26).Children(func() {
		for _, panel := range panels {
			drawQwenMetricPanel(c, pal, panel, entries, loc, twoUp)
		}
	})
	hWrapCenter(c, 22, func() {
		for i, entry := range entries {
			swatch, _ := qwenBarGradientForSlot(pal, i, twoUp)
			hCenter(c, 8, func() {
				ui.Box(c).Size(20, 9).Radius(3).Background(swatch).Shrink(0)
				ui.Text(c, entry.Name).FontSize(12.5).MinWidth(0).SingleLine().FontWeight(pick(entry.Hero, 750, 500)).TextColor(pick(entry.Hero, pal.ink, pal.muted))
			}).MinWidth(0)
		}
	}).FillWidth().Justify(ui.Center).Padding(6, 0, 0, 0)
}

func fmtShareFloat(v *float64, verb string) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf(verb, *v)
}

func cmpDescFloatPtr(a, b *float64) int {
	if a != nil && b != nil {
		return cmp.Compare(*b, *a)
	}
	if a != nil {
		return -1
	}
	if b != nil {
		return 1
	}
	return 0
}

func renderShareCardSingle(c *ui.Context, pal shareCardPalette, spec shareCardSpec, loc string, portrait bool) {
	if len(spec.Entries) == 0 {
		return
	}
	entry := spec.Entries[0]
	type kpiItem struct {
		label, value, unit, sub string
		accent                  bool
	}
	var kpis []kpiItem
	if spec.IsSpeedCard {
		kpis = []kpiItem{
			{label: l10n.T(loc, "share_card.metric.prefill_speed"), value: fmtShareFloat(entry.PrefillTPS, "%.1f"), unit: "tok/s", sub: l10n.T(loc, "share_card.unit.median"), accent: true},
			{label: l10n.T(loc, "common.metric.decode_speed"), value: fmtShareFloat(entry.DecodeTPS, "%.1f"), unit: "tok/s", sub: l10n.T(loc, "share_card.unit.median")},
			{label: l10n.T(loc, "common.metric.input_time"), value: fmtShareFloat(entry.LatencyP50Sec, "%.2f"), unit: "s", sub: shareCardContextLabel(entry.ContextSize)},
		}
	} else {
		scoreVal, scoreUnit, scoreSub := "—", "", ""
		hasScoreCounts := entry.Passed != nil && entry.Total != nil && *entry.Total > 0
		if entry.ScorePct != nil {
			scoreVal, scoreUnit = fmt.Sprintf("%.1f", *entry.ScorePct), "%"
		} else if hasScoreCounts {
			scoreVal = fmt.Sprintf("%d/%d", *entry.Passed, *entry.Total)
		}
		if hasScoreCounts {
			scoreSub = l10n.Tf(loc, "share_card.kpi.passed_of", "passed", *entry.Passed, "total", *entry.Total)
		}
		sp, metric := entry.primarySpeed()
		speedLabel, speedSub := l10n.T(loc, pick(metric == "decode", "common.metric.decode_speed", "common.metric.output_throughput")), ""
		if metric == "decode" && entry.OutputTPS != nil {
			speedSub = l10n.Tf(loc, "share_card.kpi.output_sub", "value", fmt.Sprintf("%.1f", *entry.OutputTPS))
		}
		var memSub, latSub string
		if entry.MinAvailGiB != nil {
			memSub = l10n.Tf(loc, "share_card.kpi.min_avail_sub", "value", fmt.Sprintf("%.1f", *entry.MinAvailGiB))
		}
		if entry.LatencyP95Sec != nil {
			latSub = fmt.Sprintf("P95 %.2f s", *entry.LatencyP95Sec)
		} else if entry.CompletionNum != nil && entry.CompletionDen != nil {
			latSub = l10n.Tf(loc, "share_card.kpi.completed_sub", "done", *entry.CompletionNum, "total", *entry.CompletionDen)
		}
		kpis = []kpiItem{
			{label: l10n.T(loc, "common.metric.score"), value: scoreVal, unit: scoreUnit, sub: scoreSub, accent: true},
			{label: speedLabel, value: fmtShareFloat(sp, "%.1f"), unit: "tok/s", sub: speedSub},
			{label: l10n.T(loc, "common.metric.process_memory"), value: fmtShareFloat(entry.PeakMemGiB, "%.2f"), unit: "GiB", sub: memSub},
			{label: l10n.T(loc, "common.metric.median_latency"), value: fmtShareFloat(entry.LatencyP50Sec, "%.2f"), unit: "s", sub: latSub},
		}
	}

	cols, valSize := pick(portrait && len(kpis) > 2, 2, len(kpis)), pick(portrait, float32(24), float32(30))
	vStack(c, 0, func() {
		ui.Box(c).FillWidth().Height(1).Background(pal.rule)
		ui.Grid(c).FillWidth().Columns(cols).Gap(18).Padding(18, 0).Children(func() {
			for _, k := range kpis {
				ui.Column(c).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, k.label).FontSize(12).FontWeight(500).TextColor(pal.muted).SingleLine()
					ui.Row(c).AlignItems(ui.End).Gap(4).Children(func() {
						vc := pick(k.value == "—", pal.faint, pick(k.accent, pal.accent, pal.ink))
						ui.Text(c, k.value).FontWeight(800).FontSize(valSize).FontFeatures("tnum").TextColor(vc).SingleLine()
						if k.unit != "" && k.value != "—" {
							ui.Text(c, k.unit).FontWeight(600).FontSize(13).TextColor(pal.muted).Padding(0, 0, 3, 0).Shrink(0).SingleLine()
						}
					})
					if k.sub != "" {
						ui.Text(c, k.sub).FontSize(11.5).FontFeatures("tnum").TextColor(pal.faint).SingleLine()
					}
				})
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.rule)
	})

	if spec.IsSpeedCard && len(entry.SpeedSamples) > 0 {
		bars, maxV := make([]singleBarItem, 0, len(entry.SpeedSamples)), 0.0
		for _, smp := range entry.SpeedSamples {
			if smp.Decode != nil {
				maxV = max(maxV, *smp.Decode)
				bars = append(bars, singleBarItem{Label: smp.Label, Value: *smp.Decode, HasValue: true})
			} else {
				bars = append(bars, singleBarItem{Label: smp.Label})
			}
		}
		ceil, ticks := niceAxisScale(maxV, 10)
		vStack(c, 8, func() {
			balancedText(c, l10n.T(loc, "share_card.section.speed_samples")).FontWeight(700).FontSize(14).TextColor(pal.ink)
			drawSingleVerticalBars(c, pal, bars, ceil, append(ticks, 0), func(v float64) string { return fmt.Sprintf("%.1f", v) }, loc, portrait)
		})
		return
	}

	if len(entry.Categories) == 0 {
		return
	}
	uniformTotal := entry.Categories[0].Total
	mixed := slices.ContainsFunc(entry.Categories[1:], func(cat shareCardCategory) bool { return cat.Total != uniformTotal })
	bars := make([]singleBarItem, 0, len(entry.Categories))
	for _, cat := range entry.Categories {
		if cat.Total <= 0 {
			continue
		}
		bars = append(bars, singleBarItem{
			Label: cat.Label, DisplayVal: fmt.Sprintf("%d/%d", cat.Passed, cat.Total),
			Value:    pick(mixed, float64(cat.Passed)*100/float64(cat.Total), float64(cat.Passed)),
			HasValue: true, Secondary: cat.ID == "structured",
		})
	}
	if len(bars) == 0 {
		return
	}
	maxScale := pick(mixed, 100.0, float64(uniformTotal))
	ticks := []float64{maxScale, maxScale * 0.75, maxScale * 0.5, maxScale * 0.25, 0}
	note := pick(mixed, l10n.T(loc, "share_card.section.categories_mixed"), l10n.Tf(loc, "share_card.section.categories_max", "max", uniformTotal))
	vStack(c, 8, func() {
		ui.Row(c).FillWidth().AlignItems(ui.End).Justify(ui.SpaceBetween).Gap(8).Children(func() {
			balancedText(c, l10n.T(loc, "share_card.section.categories")).FontWeight(700).FontSize(14).TextColor(pal.ink).MinWidth(0)
			noteEl := ui.Text(c, note).FontSize(12).TextColor(pal.muted).Shrink(0).SingleLine()
			if !mixed {
				noteEl.FontFeatures("tnum")
			}
		})
		drawSingleVerticalBars(c, pal, bars, maxScale, ticks, nil, loc, portrait)
	})
}

func renderShareCardLeaderboard(c *ui.Context, pal shareCardPalette, spec shareCardSpec, loc string, portrait bool) {
	if len(spec.Entries) == 0 {
		return
	}
	entries := slices.Clone(spec.Entries)
	speedMetric := shareCardBatchSpeedMetric(entries)
	useSpeed := speedMetric != ""
	valueOf := func(e shareCardEntry) *float64 { return pick(useSpeed, e.speedForMetric(speedMetric), e.ScorePct) }
	slices.SortStableFunc(entries, func(a, b shareCardEntry) int { return cmpDescFloatPtr(valueOf(a), valueOf(b)) })
	entries = entries[:min(8, len(entries))]

	maxVal := 0.0
	for _, e := range entries {
		if v := valueOf(e); v != nil {
			maxVal = max(maxVal, *v)
		}
	}
	if !useSpeed {
		maxVal = 100
	} else if maxVal <= 0 {
		maxVal = 1
	}

	vStack(c, 14, func() {
		for i, entry := range entries {
			v := valueOf(entry)
			var ratio float32
			if v != nil && *v > 0 && maxVal > 0 {
				ratio = float32(max(0.06, min(1, *v/maxVal)))
			}
			isLead := i == 0 || entry.Hero
			slot := pick(isLead, 0, pick(i <= 2, 1, 3))
			rightCol, leftCol := pal.bars[slot][0], pal.bars[slot][1]

			mainText, unitText := "—", ""
			if v != nil {
				mainText = pick(useSpeed, fmt.Sprintf("%.1f", *v), fmt.Sprintf("%.1f%%", *v))
				unitText = pick(useSpeed, "tok/s", "")
			}
			var subParts []string
			if useSpeed && entry.Passed != nil && entry.Total != nil && *entry.Total > 0 {
				subParts = append(subParts, fmt.Sprintf("%d/%d", *entry.Passed, *entry.Total))
			} else if useSpeed && entry.ScorePct != nil {
				subParts = append(subParts, fmt.Sprintf("%.1f%%", *entry.ScorePct))
			}
			if entry.PeakMemGiB != nil {
				subParts = append(subParts, fmt.Sprintf("%.1f GiB", *entry.PeakMemGiB))
			}
			subRight := strings.Join(subParts, " · ")

			identity := func() {
				hCenter(c, 10, func() {
					shareCardBrandBox(c, 28, 7, 5, entry.BrandHint, pal)
					ui.Column(c).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, entry.Name).FontWeight(pick(isLead, 750, 650)).FontSize(13.5).TextColor(pal.ink).SingleLine().TruncateMiddle()
						if entry.Subtitle != "" {
							ui.Text(c, entry.Subtitle).FontSize(11).FontFeatures("tnum").TextColor(pal.muted).SingleLine().TruncateMiddle()
						}
					})
				}).MinWidth(0)
			}
			barBox := func() {
				ui.Box(c).FillWidth().Height(26).Draw(func(p *ui.Painter, r ui.Rect) {
					if ratio > 0 && r.W > 0 {
						drawHorizontalGradientBar(p, ui.Rect{X: r.X, Y: r.Y, W: max(float32(10), r.W*ratio), H: r.H}, 6, leftCol, rightCol)
					}
				})
			}
			numCol := func() {
				ui.Column(c).AlignItems(ui.End).Gap(1).Shrink(0).Children(func() {
					ui.Row(c).AlignItems(ui.End).Gap(3).Children(func() {
						ui.Text(c, mainText).FontWeight(750).FontSize(16).FontFeatures("tnum").TextColor(pick(isLead, pal.accent, pal.ink)).SingleLine()
						if unitText != "" {
							ui.Text(c, unitText).FontWeight(550).FontSize(11.5).TextColor(pal.muted).Padding(0, 0, 1, 0).Shrink(0).SingleLine()
						}
					})
					if subRight != "" {
						ui.Text(c, subRight).FontSize(11).FontFeatures("tnum").TextColor(pal.muted).SingleLine()
					}
				})
			}
			if portrait {
				vStack(c, 6, func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Children(func() {
						ui.Box(c).Grow(1).MinWidth(0).Children(identity)
						numCol()
					})
					barBox()
				})
			} else {
				hCenter(c, 16, func() {
					ui.Box(c).Width(250).Shrink(0).MinWidth(0).Children(identity)
					ui.Box(c).Grow(1).MinWidth(0).Children(barBox)
					ui.Box(c).Width(132).Shrink(0).AlignItems(ui.End).Children(numCol)
				}).FillWidth()
			}
		}
	})
}
