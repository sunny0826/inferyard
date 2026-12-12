package pages

import (
	"slices"

	"inferyard/studio/internal/l10n"
)

func shareCardMetricKey(metric string) string {
	switch metric {
	case "decode":
		return "common.metric.decode_speed"
	case "output":
		return "common.metric.output_throughput"
	default:
		return "common.metric.score"
	}
}

// Only offer a ranking if at least two runs have the same measurement.
func shareCardRankMetrics(entries []shareCardEntry) []string {
	speed := shareCardBatchSpeedMetric(entries)
	speeds, scores := 0, 0
	for _, e := range entries {
		if e.speedForMetric(speed) != nil {
			speeds++
		}
		if e.ScorePct != nil {
			scores++
		}
	}
	var metrics []string
	if speeds >= 2 {
		metrics = append(metrics, speed)
	}
	if scores >= 2 {
		metrics = append(metrics, "score")
	}
	return metrics
}

func (e shareCardEntry) rankValue(metric string) *float64 {
	if metric == "score" {
		return e.ScorePct
	}
	return e.speedForMetric(metric)
}

func rankShareCardEntries(entries []shareCardEntry, metric string) []shareCardEntry {
	ranked := make([]shareCardEntry, 0, len(entries))
	for _, e := range entries {
		if e.rankValue(metric) != nil {
			ranked = append(ranked, e)
		}
	}
	slices.SortStableFunc(ranked, func(a, b shareCardEntry) int {
		return cmpDescFloatPtr(a.rankValue(metric), b.rankValue(metric))
	})
	return ranked[:min(8, len(ranked))]
}

func shareCardParetoEntries(entries []shareCardEntry) ([]shareCardEntry, string) {
	metric := shareCardBatchSpeedMetric(entries)
	visible := make([]shareCardEntry, 0, len(entries))
	for _, e := range entries {
		if sp := e.speedForMetric(metric); e.ScorePct != nil && sp != nil && *sp > 0 {
			visible = append(visible, e)
		}
	}
	return visible, metric
}

// A shared footer describes only the runs left after filtering and ranking.
func (spec *shareCardSpec) labelBatchBundles(tpl shareCardTemplate) {
	if spec.SelectedRun == nil || len(spec.Entries) == 0 {
		return
	}
	bundle := spec.Entries[0].BundleLabel
	if !slices.ContainsFunc(spec.Entries, func(e shareCardEntry) bool { return e.BundleLabel != bundle }) {
		spec.BundleLabel = bundle
		return
	}
	spec.Entries = slices.Clone(spec.Entries)
	for i := range spec.Entries {
		e := &spec.Entries[i]
		if e.BundleLabel == "" {
			continue
		}
		if tpl == shareTemplatePareto {
			e.Name += "\n" + e.BundleLabel
		} else {
			e.Subtitle = e.BundleLabel + "\n" + e.Subtitle
		}
	}
}

// Prepare a view of the original runs without changing their selection or order.
func prepareShareCard(spec shareCardSpec, opts shareCardOptions, loc string) (shareCardSpec, string) {
	total := len(spec.Entries)
	metric := ""
	switch opts.Template {
	case shareTemplateSingle:
		if e := spec.SelectedRun; e != nil {
			spec.Kicker = l10n.T(loc, "share_card.kicker.single")
			spec.Entries = []shareCardEntry{*e}
		}
	case shareTemplatePareto:
		spec.Entries, metric = shareCardParetoEntries(spec.Entries)
	case shareTemplateQwenGrid:
		spec.Entries = spec.Entries[:min(4, total)]
	case shareTemplateLeaderboard:
		metrics := shareCardRankMetrics(spec.Entries)
		if len(metrics) > 0 {
			metric = metrics[0]
			if opts.RankByScore && len(metrics) > 1 {
				metric = "score"
			}
			spec.Entries = rankShareCardEntries(spec.Entries, metric)
			spec.Subtitle = l10n.Tf(loc, "share_card.subtitle.ranking", "metric", l10n.T(loc, shareCardMetricKey(metric)))
		}
	}
	spec.labelBatchBundles(opts.Template)
	if shown := len(spec.Entries); opts.Template != shareTemplateSingle && shown > 0 && shown < total {
		spec.Subtitle = joinNonEmptyParts(spec.Subtitle, l10n.Tf(loc, "share_card.subtitle.showing", "shown", shown, "total", total))
	}
	return spec, metric
}
