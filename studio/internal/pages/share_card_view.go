package pages

import (
	"cmp"
	"fmt"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/l10n"
)

func renderShareCardView(c *ui.Context, spec shareCardSpec, opts shareCardOptions, onMeasured func(float32)) {
	dark := resolveShareCardDark(opts.ThemeMode, opts.StudioDark)
	pal, th, portrait := deriveShareCardPalette(opts.Accent, dark), shareCardThemeFor(opts.Accent, dark), opts.Ratio == shareRatioPortrait
	loc := cmp.Or(opts.Locale, l10n.CurrentLocale())
	spec, rankMetric := prepareShareCard(spec, opts, loc)
	padV, padH, gap := pick(portrait, float32(28), float32(34)), pick(portrait, float32(26), float32(38)), float32(24)

	ui.Themed(c, th).FillWidth().Children(func() {
		root := ui.Column(c).Lang(loc).FillWidth().Background(pal.bg).TextColor(pal.ink).Padding(padV, padH, padV-6, padH).Gap(gap)
		if portrait {
			root.MinHeight(636).Justify(ui.SpaceBetween)
		}
		root.Draw(func(_ *ui.Painter, r ui.Rect) {
			if onMeasured != nil && r.H > 0 {
				onMeasured(r.Y + r.H)
			}
		})
		root.Children(func() {
			renderShareCardHeader(c, pal, spec, opts, loc, portrait)
			switch opts.Template {
			case shareTemplatePareto:
				drawParetoScatterChart(c, pal, spec.Entries, loc, portrait)
			case shareTemplateSingle:
				renderShareCardSingle(c, pal, spec, loc, portrait)
			case shareTemplateLeaderboard:
				renderShareCardLeaderboard(c, pal, spec, rankMetric, portrait)
			default:
				renderShareCardQwenGrid(c, pal, spec, loc, portrait)
			}
			renderShareCardFooter(c, pal, spec, loc)
		})
	})
}

func renderShareCardHeader(c *ui.Context, pal shareCardPalette, spec shareCardSpec, opts shareCardOptions, loc string, portrait bool) {
	titleSize := pick(portrait, float32(22), float32(28))
	showBrand := opts.Template == shareTemplateSingle && len(spec.Entries) > 0
	titleBlock := func() {
		hCenter(c, 14, func() {
			if showBrand {
				shareCardBrandBox(c, 44, 11, 9, spec.Entries[0].BrandHint, pal)
			}
			ui.Column(c).MinWidth(0).Gap(4).Children(func() {
				if spec.Kicker != "" {
					ui.Text(c, spec.Kicker).FontWeight(700).FontSize(12).LetterSpacing(0.3).TextColor(pal.accent).SingleLine()
				}
				title, sub := spec.Title, spec.Subtitle
				if showBrand {
					title, sub = spec.Entries[0].Name, cmp.Or(spec.Entries[0].Subtitle, sub)
				}
				ui.Text(c, title).FontWeight(750).FontSize(titleSize).TextColor(pal.ink).SingleLine().TruncateMiddle()
				if sub != "" {
					ui.Text(c, sub).FontSize(13).FontFeatures("tnum").TextColor(pal.muted).SingleLine().TruncateMiddle()
				}
			})
		}).MinWidth(0)
	}
	hwText := shareCardHardwareText(spec, opts)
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
			ui.Text(c, hwText).FontSize(12.5).FontWeight(500).FontFeatures("tnum").TextColor(pal.muted).MaxWidth(360).MinWidth(0).SingleLine().TruncateMiddle()
		}
	})
}

func renderShareCardFooter(c *ui.Context, pal shareCardPalette, spec shareCardSpec, loc string) {
	vStack(c, 12, func() {
		ui.Box(c).FillWidth().Height(1).Background(pal.rule)
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(12).Children(func() {
			hCenter(c, 8, func() {
				ui.Box(c).Size(18, 18).Shrink(0).Radius(5).Background(pal.ink).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Text(c, "IY").FontWeight(800).FontSize(9).TextColor(pal.bg).SingleLine()
				})
				ui.Text(c, joinNonEmptyParts(l10n.T(loc, "share_card.footer.brand"), spec.BundleLabel)).FontWeight(600).FontSize(12.5).TextColor(pal.muted).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
			}).MinWidth(0).Shrink(1)
			ui.Text(c, spec.DateLabel).FontSize(12.5).FontFeatures("tnum").
				TextColor(pal.faint).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
		})
	})
}

func buildQwenPanels(loc string, entries []shareCardEntry) (metrics, categories []qwenMetricPanel) {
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
				catOrder = append(catOrder, cat.ID)
			} else if existing.total != cat.Total {
				existing.mixedTotal = true
			}
		}
	}
	if len(panels) < 4 || len(catOrder) == 0 {
		addIfAny(l10n.T(loc, "common.metric.median_latency"), l10n.T(loc, "share_card.unit.sec_lower"), 1, 0, nil, fmtOne, func(e shareCardEntry) *float64 { return e.LatencyP50Sec })
	}
	metrics, panels = panels, nil
	for _, cid := range catOrder {
		meta := catMeta[cid]
		if meta.mixedTotal {
			addIfAny(meta.label, "%", 100, 100, nil, fmtOne, func(e shareCardEntry) *float64 {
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
		addIfAny(meta.label, fmt.Sprintf("/ %d", meta.total), tot, tot, nil, fmtInt, func(e shareCardEntry) *float64 {
			for _, cat := range e.Categories {
				if cat.ID == cid && cat.Total > 0 {
					v := float64(cat.Passed)
					return &v
				}
			}
			return nil
		})
	}
	return metrics, panels
}

func renderShareCardQwenGrid(c *ui.Context, pal shareCardPalette, spec shareCardSpec, loc string, portrait bool) {
	entries := spec.Entries
	if len(entries) == 0 {
		return
	}
	cols := len(entries)
	if portrait && cols > 2 {
		cols = 2
	}
	ui.Grid(c).FillWidth().Columns(cols).Gap(16).Children(func() {
		for i, e := range entries {
			hCenter(c, 8, func() {
				ui.Box(c).Size(5, 32).Radius(2).Shrink(0).Background(pal.bars[i])
				shareCardBrandBox(c, 28, 7, 4, e.BrandHint, pal)
				ui.Column(c).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, e.Name).FontSize(13.5).FontWeight(650).TextColor(pal.ink).SingleLine().TruncateMiddle()
					if e.Subtitle != "" {
						ui.Text(c, e.Subtitle).FontSize(11.5).TextColor(pal.muted).SingleLine().TruncateMiddle()
					}
				})
			}).MinWidth(0)
		}
	})
	metrics, categories := buildQwenPanels(loc, entries)
	if len(metrics) > 0 {
		cols := len(metrics)
		if portrait {
			cols = min(2, cols)
		}
		ui.Grid(c).FillWidth().Columns(cols).Gap(24).Children(func() {
			for _, panel := range metrics {
				drawQwenMetricPanel(c, pal, panel, entries, loc, false)
			}
		})
	}
	if len(categories) > 0 {
		cols := min(len(categories), pick(portrait, 3, 6))
		first := categories[0]
		commonMax := first.Subtitle != "%"
		for _, panel := range categories[1:] {
			commonMax = commonMax && panel.Subtitle == first.Subtitle
		}
		vStack(c, 16, func() {
			ui.Box(c).FillWidth().Height(1).Background(pal.rule)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, l10n.T(loc, "share_card.section.categories")).FontSize(16).FontWeight(700).TextColor(pal.ink)
				if commonMax {
					ui.Text(c, l10n.Tf(loc, "share_card.section.categories_max", "max", int64(first.Max))).FontSize(12).TextColor(pal.muted)
				}
			})
			ui.Grid(c).FillWidth().Columns(cols).Gap(20).Children(func() {
				for _, panel := range categories {
					if commonMax {
						panel.Subtitle = ""
					}
					drawQwenMetricPanel(c, pal, panel, entries, loc, true)
				}
			})
		})
	}
}

func drawShareCardBrandIcon(p *ui.Painter, iconRect ui.Rect, brandHint string, monoColor ui.Color) {
	svg, mono := resolveBrandModelIcon(brandHint)
	if svg == nil {
		return
	}
	if mono {
		p.Icon(svg, iconRect, monoColor)
		return
	}
	p.Image(svg, iconRect, ui.Contain)
}

func shareCardBrandBox(c *ui.Context, size, radius, pad float32, brandHint string, pal shareCardPalette) {
	ui.Box(c).Size(size, size).Radius(radius).Background(pal.soft).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).Draw(func(p *ui.Painter, r ui.Rect) {
		drawShareCardBrandIcon(p, ui.Rect{X: r.X + pad, Y: r.Y + pad, W: r.W - 2*pad, H: r.H - 2*pad}, brandHint, pal.ink)
	})
}
