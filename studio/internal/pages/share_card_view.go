package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/l10n"
)

func shareCardCanvasWidth(ratio shareCardRatio) int {
	if ratio == shareRatioPortrait {
		return 580
	}
	return 1120
}

func renderShareCardView(c *ui.Context, spec shareCardSpec, opts shareCardOptions, onMeasured func(float32)) {
	dark := resolveShareCardDark(opts.ThemeMode, opts.StudioDark)
	pal := deriveShareCardPalette(opts.Accent, dark)
	th := shareCardThemeFor(opts.Accent, dark)
	portrait := opts.Ratio == shareRatioPortrait
	loc := opts.Locale
	if loc == "" {
		loc = l10n.CurrentLocale()
	}

	padV, padH, gap := float32(38), float32(42), float32(26)
	if portrait {
		padV, padH, gap = 30, 26, 22
	}

	ui.Themed(c, th).FillWidth().Children(func() {
		root := ui.Column(c).FillWidth().Background(pal.bg).TextColor(pal.ink).
			Padding(padV, padH, padV-6, padH).Gap(gap)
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
	titleSize := float32(24)
	if portrait {
		titleSize = 19.5
	}
	showBrand := opts.Template == shareTemplateSingle && len(spec.Entries) > 0
	titleBlock := func() {
		ui.Row(c).AlignItems(ui.Center).Gap(14).MinWidth(0).Children(func() {
			if showBrand {
				entry := spec.Entries[0]
				ui.Box(c).Size(44, 44).Radius(11).Background(pal.soft).Shrink(0).
					AlignItems(ui.Center).Justify(ui.Center).Draw(func(p *ui.Painter, r ui.Rect) {
					svg, mono := resolveBrandModelIcon(entry.BrandHint)
					if svg == nil {
						return
					}
					ir := ui.Rect{X: r.X + 9, Y: r.Y + 9, W: r.W - 18, H: r.H - 18}
					if mono {
						p.Icon(svg, ir, pal.ink)
					} else {
						p.Image(svg, ir, ui.Contain)
					}
				})
			}
			ui.Column(c).MinWidth(0).Gap(4).Children(func() {
				if spec.Kicker != "" {
					ui.Text(c, strings.ToUpper(spec.Kicker)).FontWeight(700).FontSize(11).
						LetterSpacing(0.8).TextColor(pal.accent).SingleLine()
				}
				title := spec.Title
				sub := spec.Subtitle
				if opts.Template == shareTemplateSingle && len(spec.Entries) > 0 {
					title = spec.Entries[0].Name
					if spec.Entries[0].Subtitle != "" {
						sub = spec.Entries[0].Subtitle
					}
				}
				ui.Text(c, title).FontWeight(750).FontSize(titleSize).TextColor(pal.ink).SingleLine().TruncateMiddle()
				if shown, total := shareCardShownCount(spec, opts); shown > 0 && shown < total {
					note := l10n.Tf(loc, "share_card.subtitle.showing", "shown", shown, "total", total)
					if sub != "" {
						sub += " · " + note
					} else {
						sub = note
					}
				}
				if sub != "" {
					ui.Text(c, sub).FontSize(13).TextColor(pal.muted).SingleLine().TruncateMiddle()
				}
			})
		})
	}
	hwText := shareCardHardwareText(spec, opts, loc)
	if portrait {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			titleBlock()
			if hwText != "" {
				ui.Text(c, hwText).FontSize(12).FontWeight(500).TextColor(pal.muted).SingleLine().TruncateMiddle()
			}
		})
		return
	}
	ui.Row(c).FillWidth().AlignItems(ui.End).Justify(ui.SpaceBetween).Gap(16).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(titleBlock)
		if hwText != "" {
			ui.Text(c, hwText).FontSize(12.5).FontWeight(500).TextColor(pal.muted).SingleLine().Shrink(0)
		}
	})
}

func renderShareCardFooter(c *ui.Context, pal shareCardPalette, spec shareCardSpec, opts shareCardOptions, loc string) {
	ui.Column(c).FillWidth().Gap(12).Children(func() {
		ui.Box(c).FillWidth().Height(1).Background(pal.rule)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(12).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Box(c).Size(18, 18).Radius(5).Background(pal.ink).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Text(c, "IY").FontWeight(800).FontSize(9).TextColor(pal.bg).SingleLine()
				})
				brand := l10n.T(loc, "share_card.footer.brand")
				if spec.BundleLabel != "" {
					brand += " · " + spec.BundleLabel
				}
				ui.Text(c, brand).FontWeight(600).FontSize(11.5).TextColor(pal.muted).SingleLine()
			})
			var rightParts []string
			if spec.DateLabel != "" {
				rightParts = append(rightParts, spec.DateLabel)
			}
			if hw := shareCardHardwareText(spec, opts, loc); hw != "" {
				rightParts = append(rightParts, hw)
			}
			ui.Text(c, strings.Join(rightParts, " · ")).FontSize(11.5).FontFeatures("tnum").
				TextColor(pal.faint).SingleLine().TruncateMiddle()
		})
	})
}

func buildQwenPanels(loc string, entries []shareCardEntry) []qwenMetricPanel {
	var panels []qwenMetricPanel
	addIfAny := func(title, sub string, minCeil float64, fixedMax float64, fixedTicks []float64, fmtFn func(float64) string, extract func(shareCardEntry) *float64) {
		vals := make([]*float64, len(entries))
		maxV := 0.0
		count := 0
		for i, e := range entries {
			if v := extract(e); v != nil {
				vals[i] = v
				count++
				if *v > maxV {
					maxV = *v
				}
			}
		}
		if count == 0 {
			return
		}
		ceil, ticks := fixedMax, fixedTicks
		if ceil <= 0 {
			ceil, ticks = niceAxisScale(maxV, minCeil)
		}
		panels = append(panels, qwenMetricPanel{
			Title: title, Subtitle: sub, Max: ceil, Ticks: ticks, Values: vals, Format: fmtFn,
		})
	}

	fmtOne := func(v float64) string { return fmt.Sprintf("%.1f", v) }
	fmtInt := func(v float64) string { return fmt.Sprintf("%.0f", v) }

	addIfAny(l10n.T(loc, "share_card.metric.score"), l10n.T(loc, "share_card.unit.score_pct"), 100, 100, []float64{100, 75, 50, 25}, fmtOne, func(e shareCardEntry) *float64 {
		return e.ScorePct
	})
	addIfAny(l10n.T(loc, "share_card.metric.decode_speed"), l10n.T(loc, "share_card.unit.tps_higher"), 10, 0, nil, fmtOne, func(e shareCardEntry) *float64 {
		return e.DecodeTPS
	})
	addIfAny(l10n.T(loc, "share_card.metric.output_throughput"), l10n.T(loc, "share_card.unit.tps_higher"), 10, 0, nil, fmtOne, func(e shareCardEntry) *float64 {
		return e.OutputTPS
	})
	addIfAny(l10n.T(loc, "share_card.metric.process_memory"), l10n.T(loc, "share_card.unit.gib_lower"), 8, 0, nil, fmtOne, func(e shareCardEntry) *float64 {
		return e.PeakMemGiB
	})

	// Append category breakdowns (prioritizing structured output since it is the most discriminative in zh-core).
	catOrder := []string{}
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
		ticks := []float64{tot, tot * 0.75, tot * 0.5, tot * 0.25}
		addIfAny(meta.label, fmt.Sprintf("/ %d", meta.total), tot, tot, ticks, fmtInt, func(e shareCardEntry) *float64 {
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
		addIfAny(l10n.T(loc, "share_card.metric.latency_p50"), l10n.T(loc, "share_card.unit.sec_lower"), 1, 0, nil, fmtOne, func(e shareCardEntry) *float64 {
			return e.LatencyP50Sec
		})
	}
	return panels
}

func renderShareCardQwenGrid(c *ui.Context, pal shareCardPalette, spec shareCardSpec, loc string, portrait bool) {
	entries := spec.Entries
	if len(entries) > 4 {
		entries = entries[:4]
	}
	if len(entries) == 0 {
		return
	}
	twoUp := len(entries) == 2
	panels := buildQwenPanels(loc, entries)
	cols := 4
	if portrait || len(panels) <= 2 {
		cols = min(2, max(1, len(panels)))
	} else if len(panels) == 3 {
		cols = 3
	}

	ui.Grid(c).FillWidth().Columns(cols).Gap(26).Children(func() {
		for _, panel := range panels {
			drawQwenMetricPanel(c, pal, panel, entries, twoUp)
		}
	})

	// Minimal centered legend strip matching Qwen publication charts.
	ui.Row(c).FillWidth().Wrap().Justify(ui.Center).AlignItems(ui.Center).Gap(22).Padding(6, 0, 0, 0).Children(func() {
		for i, entry := range entries {
			swatch, _ := qwenBarGradientForSlot(pal, i, twoUp)
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Box(c).Size(20, 9).Radius(3).Background(swatch).Shrink(0)
				lbl := ui.Text(c, entry.Name).FontSize(12.5).SingleLine()
				if entry.Hero {
					lbl.FontWeight(750).TextColor(pal.ink)
				} else {
					lbl.FontWeight(500).TextColor(pal.muted)
				}
			})
		}
	})
}
