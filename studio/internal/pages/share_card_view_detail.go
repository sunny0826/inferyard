package pages

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/l10n"
)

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
		prefillVal := "—"
		if entry.PrefillTPS != nil {
			prefillVal = fmt.Sprintf("%.1f", *entry.PrefillTPS)
		}
		decodeVal := "—"
		if entry.DecodeTPS != nil {
			decodeVal = fmt.Sprintf("%.1f", *entry.DecodeTPS)
		}
		timeVal := "—"
		if entry.LatencyP50Sec != nil {
			timeVal = fmt.Sprintf("%.2f", *entry.LatencyP50Sec)
		}
		kpis = []kpiItem{
			{label: l10n.T(loc, "share_card.metric.prefill_speed"), value: prefillVal, unit: "tok/s", sub: l10n.T(loc, "share_card.unit.median"), accent: true},
			{label: l10n.T(loc, "share_card.metric.decode_speed"), value: decodeVal, unit: "tok/s", sub: l10n.T(loc, "share_card.unit.median")},
			{label: l10n.T(loc, "share_card.metric.input_time"), value: timeVal, unit: "s", sub: shareCardContextLabel(entry.ContextSize)},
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

		speedLabel := l10n.T(loc, "share_card.metric.output_throughput")
		speedVal, speedSub := "—", ""
		sp, metric := entry.primarySpeed()
		if metric == "decode" {
			speedLabel = l10n.T(loc, "share_card.metric.decode_speed")
			if entry.OutputTPS != nil {
				speedSub = l10n.Tf(loc, "share_card.kpi.output_sub", "value", fmt.Sprintf("%.1f", *entry.OutputTPS))
			}
		}
		if sp != nil {
			speedVal = fmt.Sprintf("%.1f", *sp)
		}

		memVal, memSub := "—", ""
		if entry.PeakMemGiB != nil {
			memVal = fmt.Sprintf("%.2f", *entry.PeakMemGiB)
		}
		if entry.MinAvailGiB != nil {
			memSub = l10n.Tf(loc, "share_card.kpi.min_avail_sub", "value", fmt.Sprintf("%.1f", *entry.MinAvailGiB))
		}

		latVal, latSub := "—", ""
		if entry.LatencyP50Sec != nil {
			latVal = fmt.Sprintf("%.2f", *entry.LatencyP50Sec)
		}
		if entry.LatencyP95Sec != nil {
			latSub = fmt.Sprintf("P95 %.2f s", *entry.LatencyP95Sec)
		} else if entry.CompletionNum != nil && entry.CompletionDen != nil {
			latSub = l10n.Tf(loc, "share_card.kpi.completed_sub", "done", *entry.CompletionNum, "total", *entry.CompletionDen)
		}

		kpis = []kpiItem{
			{label: l10n.T(loc, "share_card.metric.score"), value: scoreVal, unit: scoreUnit, sub: scoreSub, accent: true},
			{label: speedLabel, value: speedVal, unit: "tok/s", sub: speedSub},
			{label: l10n.T(loc, "share_card.metric.process_memory"), value: memVal, unit: "GiB", sub: memSub},
			{label: l10n.T(loc, "share_card.metric.latency_p50"), value: latVal, unit: "s", sub: latSub},
		}
	}

	cols := len(kpis)
	if portrait && cols > 2 {
		cols = 2
	}
	valSize := float32(30)
	if portrait {
		valSize = 24
	}
	ui.Column(c).FillWidth().Gap(0).Children(func() {
		ui.Box(c).FillWidth().Height(1).Background(pal.rule)
		ui.Grid(c).FillWidth().Columns(cols).Gap(18).Padding(18, 0).Children(func() {
			for _, k := range kpis {
				ui.Column(c).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, k.label).FontSize(12).FontWeight(500).TextColor(pal.muted).SingleLine()
					ui.Row(c).AlignItems(ui.End).Gap(4).Children(func() {
						vc := pal.ink
						if k.accent && k.value != "—" {
							vc = pal.accent
						} else if k.value == "—" {
							vc = pal.faint
						}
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
		bars := make([]singleBarItem, 0, len(entry.SpeedSamples))
		maxV := 0.0
		for _, smp := range entry.SpeedSamples {
			if smp.Decode != nil {
				maxV = max(maxV, *smp.Decode)
				bars = append(bars, singleBarItem{Label: smp.Label, Value: *smp.Decode, HasValue: true})
			} else {
				bars = append(bars, singleBarItem{Label: smp.Label})
			}
		}
		ceil, ticks := niceAxisScale(maxV, 10)
		ticks = append(ticks, 0)
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			balancedText(c, l10n.T(loc, "share_card.section.speed_samples")).FontWeight(700).FontSize(14).TextColor(pal.ink)
			drawSingleVerticalBars(c, pal, bars, ceil, ticks, func(v float64) string { return fmt.Sprintf("%.1f", v) }, loc, portrait)
		})
		return
	}

	if len(entry.Categories) > 0 {
		uniformTotal := entry.Categories[0].Total
		mixed := false
		for _, cat := range entry.Categories[1:] {
			if cat.Total != uniformTotal {
				mixed = true
				break
			}
		}
		bars := make([]singleBarItem, 0, len(entry.Categories))
		for _, cat := range entry.Categories {
			if cat.Total <= 0 {
				continue
			}
			val := float64(cat.Passed)
			if mixed {
				val = float64(cat.Passed) * 100 / float64(cat.Total)
			}
			bars = append(bars, singleBarItem{
				Label:      cat.Label,
				DisplayVal: fmt.Sprintf("%d/%d", cat.Passed, cat.Total),
				Value:      val,
				HasValue:   true,
				Secondary:  cat.ID == "structured",
			})
		}
		if len(bars) > 0 {
			maxScale := float64(uniformTotal)
			ticks := []float64{maxScale, maxScale * 0.75, maxScale * 0.5, maxScale * 0.25, 0}
			note := l10n.Tf(loc, "share_card.section.categories_max", "max", uniformTotal)
			if mixed {
				maxScale = 100
				ticks = []float64{100, 75, 50, 25, 0}
				note = l10n.T(loc, "share_card.section.categories_mixed")
			}
			ui.Column(c).FillWidth().Gap(8).Children(func() {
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
	}
}

func renderShareCardLeaderboard(c *ui.Context, pal shareCardPalette, spec shareCardSpec, loc string, portrait bool) {
	if len(spec.Entries) == 0 {
		return
	}
	entries := slices.Clone(spec.Entries)
	speedMetric := shareCardBatchSpeedMetric(entries)
	useSpeed := speedMetric != ""
	valueOf := func(e shareCardEntry) *float64 {
		if useSpeed {
			return e.speedForMetric(speedMetric)
		}
		return e.ScorePct
	}
	slices.SortStableFunc(entries, func(a, b shareCardEntry) int {
		va, vb := valueOf(a), valueOf(b)
		if va != nil && vb != nil && *va != *vb {
			return cmp.Compare(*vb, *va)
		}
		if va != nil && vb == nil {
			return -1
		}
		if va == nil && vb != nil {
			return 1
		}
		return 0
	})
	if len(entries) > 8 {
		entries = entries[:8]
	}

	maxVal := 0.0
	for _, e := range entries {
		if v := valueOf(e); v != nil && *v > maxVal {
			maxVal = *v
		}
	}
	if !useSpeed {
		maxVal = 100
	} else if maxVal <= 0 {
		maxVal = 1
	}

	ui.Column(c).FillWidth().Gap(14).Children(func() {
		for i, entry := range entries {
			v := valueOf(entry)
			var ratio float32
			if v != nil && *v > 0 && maxVal > 0 {
				ratio = float32(max(0.06, min(1, *v/maxVal)))
			}
			slot := 3
			if i == 0 || entry.Hero {
				slot = 0
			} else if i <= 2 {
				slot = 1
			}
			rightCol, leftCol := pal.bars[slot][0], pal.bars[slot][1]

			mainText, unitText := "—", ""
			if v != nil {
				if useSpeed {
					mainText, unitText = fmt.Sprintf("%.1f", *v), "tok/s"
				} else {
					mainText, unitText = fmt.Sprintf("%.1f%%", *v), ""
				}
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
				ui.Row(c).AlignItems(ui.Center).Gap(10).MinWidth(0).Children(func() {
					ui.Box(c).Size(28, 28).Radius(7).Background(pal.soft).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
						svg, mono := resolveBrandModelIcon(entry.BrandHint)
						if svg == nil {
							return
						}
						ir := ui.Rect{X: r.X + 5, Y: r.Y + 5, W: r.W - 10, H: r.H - 10}
						if mono {
							p.Icon(svg, ir, pal.ink)
						} else {
							p.Image(svg, ir, ui.Contain)
						}
					})
					ui.Column(c).MinWidth(0).Gap(1).Children(func() {
						nw := 650
						if i == 0 || entry.Hero {
							nw = 750
						}
						ui.Text(c, entry.Name).FontWeight(nw).FontSize(13.5).TextColor(pal.ink).SingleLine().TruncateMiddle()
						if entry.Subtitle != "" {
							ui.Text(c, entry.Subtitle).FontSize(11).FontFeatures("tnum").TextColor(pal.muted).SingleLine().TruncateMiddle()
						}
					})
				})
			}

			barBox := func() {
				ui.Box(c).FillWidth().Height(26).Draw(func(p *ui.Painter, r ui.Rect) {
					if ratio <= 0 || r.W <= 0 {
						return
					}
					w := max(float32(10), r.W*ratio)
					drawHorizontalGradientBar(p, ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, 6, leftCol, rightCol)
				})
			}

			numCol := func() {
				vc := pal.ink
				if i == 0 || entry.Hero {
					vc = pal.accent
				}
				ui.Column(c).AlignItems(ui.End).Gap(1).Shrink(0).Children(func() {
					ui.Row(c).AlignItems(ui.End).Gap(3).Children(func() {
						ui.Text(c, mainText).FontWeight(750).FontSize(16).FontFeatures("tnum").TextColor(vc).SingleLine()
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
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Children(func() {
						ui.Box(c).Grow(1).MinWidth(0).Children(identity)
						numCol()
					})
					barBox()
				})
			} else {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(16).Children(func() {
					ui.Box(c).Width(250).Shrink(0).MinWidth(0).Children(identity)
					ui.Box(c).Grow(1).MinWidth(0).Children(barBox)
					ui.Box(c).Width(132).Shrink(0).AlignItems(ui.End).Children(numCol)
				})
			}
		}
	})
}
