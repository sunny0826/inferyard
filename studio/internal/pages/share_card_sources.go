package pages

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func buildCompareShareCard(loc string, cmp *core.ReportComparison) shareCardSpec {
	if cmp == nil {
		return shareCardSpec{}
	}
	sideA, sideB := l10n.T(loc, "share_card.compare.side_a"), l10n.T(loc, "share_card.compare.side_b")
	left := shareCardEntryFromCompare(sideA, cmp.LeftQuality, cmp.LeftBackend, true)
	right := shareCardEntryFromCompare(sideB, cmp.RightQuality, cmp.RightBackend, false)
	if len(cmp.Runs) == 1 {
		r := cmp.Runs[0]
		overrideSide := func(dst *shareCardEntry, m *core.ReportCompareMetrics, model, backend, side string, hero bool) {
			if m != nil {
				*dst = shareCardEntryFromCompare(shareCardCleanModelLabel(firstNonEmpty(model, r.Model, side)), *m, backend, hero)
				dst.Subtitle, dst.SpeedMetric = side, r.SpeedMetric
			}
		}
		overrideSide(&left, r.Left, r.LeftModel, firstNonEmpty(r.LeftBackend, cmp.LeftBackend), sideA, true)
		overrideSide(&right, r.Right, r.RightModel, firstNonEmpty(r.RightBackend, cmp.RightBackend), sideB, false)
		left.Categories, right.Categories = shareCardCompareCategories(loc, cmp.Cases)
	}
	entries := []shareCardEntry{left, right}
	shareCardDisambiguateNames(entries)
	allowed := []shareCardTemplate{shareTemplateQwenGrid}
	if len(shareCardRankMetrics(entries)) > 0 {
		allowed = append(allowed, shareTemplateLeaderboard)
	}
	return shareCardSpec{
		Kicker: l10n.T(loc, "share_card.kicker.compare"), Title: fmt.Sprintf("%s vs %s", entries[0].Name, entries[1].Name),
		Subtitle: l10n.T(loc, "share_card.subtitle.compare"), DateLabel: time.Now().Format("2006-01-02"),
		DefaultTemplate: shareTemplateQwenGrid, AllowedTemplates: allowed,
		Entries: entries, SuggestedFilename: shareCardFilename("inferyard-compare", entries[0].Name+"-vs-"+entries[1].Name),
	}
}

func shareCardEntryFromCompare(name string, m core.ReportCompareMetrics, backend string, hero bool) shareCardEntry {
	e := shareCardEntry{
		Name: strings.TrimSpace(name), BrandHint: strings.TrimSpace(name), Backend: strings.TrimSpace(backend), Hero: hero,
		Passed: shareCardCloneInt64(m.Passed), Total: shareCardCloneInt64(m.Valid),
		QualityComplete: m.QualityComplete == nil || *m.QualityComplete,
		DecodeTPS:       shareCardCloneFloat(m.DecodeTokensPerSecond), OutputTPS: shareCardCloneFloat(m.OutputTokensPerSecond),
		PeakMemGiB: shareCardBytesToGiB(m.PeakMemoryBytes), LatencyP50Sec: shareCardMSToSec(m.LatencyP50Ms), LatencyP95Sec: shareCardMSToSec(m.LatencyP95Ms),
	}
	if e.QualityComplete && m.Rate != nil {
		e.ScorePct = shareCardFloatPtr(*m.Rate * 100)
	} else if e.QualityComplete && e.Passed != nil && e.Total != nil && *e.Total > 0 {
		e.ScorePct = shareCardFloatPtr(float64(*e.Passed) * 100 / float64(*e.Total))
	}
	e.Subtitle = strings.ToUpper(e.Backend)
	return e
}

func shareCardCompareCategories(loc string, cases []core.ReportCompareCase) ([]shareCardCategory, []shareCardCategory) {
	type acc struct {
		label                        string
		lPass, lTotal, rPass, rTotal int64
	}
	var order []string
	buckets := map[string]*acc{}
	record := func(req *core.ReportRequest, isLeft bool) {
		if req == nil {
			return
		}
		var passed, counted bool
		if req.Quality != nil {
			if *req.Quality == "pass" {
				passed, counted = true, true
			} else if *req.Quality == "fail" {
				counted = true
			}
		} else if req.State == "failed" {
			counted = true
		}
		cat := strings.TrimSpace(req.CategoryLabel)
		if !counted || cat == "" {
			return
		}
		b, ok := buckets[cat]
		if !ok {
			b = &acc{label: shareCardCategoryLabel(loc, cat, cat)}
			buckets[cat] = b
			order = append(order, cat)
		}
		if isLeft {
			b.lTotal++
			if passed {
				b.lPass++
			}
		} else {
			b.rTotal++
			if passed {
				b.rPass++
			}
		}
	}
	for _, cs := range cases {
		record(cs.Left, true)
		record(cs.Right, false)
	}
	var left, right []shareCardCategory
	for _, id := range order {
		b := buckets[id]
		if b.lTotal > 0 {
			left = append(left, shareCardCategory{ID: id, Label: b.label, Passed: b.lPass, Total: b.lTotal})
		}
		if b.rTotal > 0 {
			right = append(right, shareCardCategory{ID: id, Label: b.label, Passed: b.rPass, Total: b.rTotal})
		}
	}
	return left, right
}

func shareCardSweepEntries(rec core.SweepRecord) []shareCardEntry {
	metric := core.SweepDisplayMetric(rec)
	var entries []shareCardEntry
	for _, it := range rec.Items {
		if it.Status != core.SweepItemDone || it.Metrics == nil {
			continue
		}
		modelName := shareCardCleanModelLabel(firstNonEmpty(it.Request.Model, rec.Base.Model))
		paramSummary, engineLabel := strings.TrimSpace(sweepItemParamSummary(rec, it)), firstNonEmpty(it.Request.Engine, it.Family, rec.Family)
		label, sub := modelName, firstNonEmpty(paramSummary, engineLabel)
		if rec.IsCombo() && paramSummary != "" && engineLabel != "" && !strings.Contains(strings.ToLower(paramSummary), strings.ToLower(engineLabel)) {
			sub = engineLabel + " · " + paramSummary
		} else if !rec.IsCombo() && paramSummary != "" {
			label, sub = paramSummary, modelName
		}
		e := shareCardEntryFromCompare(label, *it.Metrics, "", sweepIsRecommendedItem(rec, it.Index))
		e.BrandHint, e.Subtitle, e.Engine, e.SpeedMetric = modelName, sub, engineLabel, metric
		entries = append(entries, e)
	}
	shareCardDisambiguateNames(entries)
	slices.SortStableFunc(entries, func(a, b shareCardEntry) int {
		if a.Hero != b.Hero {
			return pick(a.Hero, -1, 1)
		}
		if d := cmpDescFloatPtr(a.ScorePct, b.ScorePct); d != 0 {
			return d
		}
		return cmpDescFloatPtr(a.speedForMetric(metric), b.speedForMetric(metric))
	})
	if len(entries) > 0 {
		entries[0].Hero = true
	}
	return entries
}

func buildSweepShareCard(loc string, rec core.SweepRecord) shareCardSpec {
	entries := shareCardSweepEntries(rec)
	allowed := []shareCardTemplate{shareTemplateQwenGrid}
	if len(shareCardRankMetrics(entries)) > 0 {
		allowed = []shareCardTemplate{shareTemplateLeaderboard, shareTemplateQwenGrid}
	}
	if shareCardCountParetoPoints(entries) >= 2 {
		allowed = append(allowed, shareTemplatePareto)
	}
	if len(entries) == 1 {
		allowed = []shareCardTemplate{shareTemplateSingle}
	}
	title := pick(rec.IsCombo(), l10n.T(loc, "share_card.title.sweep_combo"), firstNonEmpty(shareCardCleanModelLabel(rec.Base.Model), l10n.T(loc, "sweep.tab")))
	return shareCardSpec{
		Kicker: l10n.T(loc, "share_card.kicker.sweep"), Title: title, Subtitle: l10n.Tf(loc, "share_card.subtitle.sweep", "count", len(entries)),
		BundleLabel: strings.TrimSpace(rec.Bundle), Hardware: strings.Join(sweepMachineHardwareParts(loc, rec.Hardware), " · "),
		DateLabel: shareCardDateFromISO(rec.UpdatedAt, rec.CreatedAt), DefaultTemplate: allowed[0], AllowedTemplates: allowed,
		Entries: entries, SuggestedFilename: shareCardFilename("inferyard-best-config", title),
	}
}

func buildSpeedShareCard(loc string, task *speedTask, hw string) shareCardSpec {
	if task == nil {
		return shareCardSpec{}
	}
	ctx, modelName := int64(task.context), shareCardCleanModelLabel(task.model)
	e := shareCardEntry{
		Name: modelName, Subtitle: fmt.Sprintf("%s · %s", strings.TrimSpace(task.engine), speedContext(task.context)),
		BrandHint: modelName, Engine: task.engine, Backend: task.backend, ContextSize: &ctx, Hero: true, SpeedMetric: "decode",
	}
	if task.summary != nil {
		e.PrefillTPS, e.DecodeTPS, e.LatencyP50Sec = shareCardCloneFloat(task.summary.prefill), shareCardCloneFloat(task.summary.decode), shareCardCloneFloat(task.summary.seconds)
	}
	for i, smp := range task.samples {
		if smp.decode != nil || smp.prefill != nil {
			e.SpeedSamples = append(e.SpeedSamples, shareCardSpeedSample{
				Label: fmt.Sprintf("#%d", i+1), Prefill: shareCardCloneFloat(smp.prefill), Decode: shareCardCloneFloat(smp.decode),
			})
		}
	}
	return shareCardSpec{
		Kicker: l10n.T(loc, "common.context_speed"), Title: modelName, Subtitle: e.Subtitle, BundleLabel: "zh-context-speed",
		Hardware: strings.TrimSpace(hw), DateLabel: shareCardDateFromISO(task.startedAt, ""), DefaultTemplate: shareTemplateSingle,
		AllowedTemplates: []shareCardTemplate{shareTemplateSingle}, IsSpeedCard: true, Entries: []shareCardEntry{e},
		SuggestedFilename: shareCardFilename("inferyard-speed", modelName),
	}
}

func shareCardDateFromISO(primary, fallback string) string {
	for _, raw := range []string{primary, fallback} {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return ts.Local().Format("2006-01-02")
		}
		if len(raw) >= 10 {
			return raw[:10]
		}
	}
	return time.Now().Format("2006-01-02")
}

func shareCardCountParetoPoints(entries []shareCardEntry) int {
	metric := shareCardBatchSpeedMetric(entries)
	if metric == "" {
		return 0
	}
	n := 0
	for _, e := range entries {
		if sp := e.speedForMetric(metric); e.ScorePct != nil && sp != nil && *sp > 0 {
			n++
		}
	}
	return n
}

func shareCardFilename(prefix, raw string) string {
	if slug := sanitizeShareCardSlug(raw); slug != "" {
		return prefix + "-" + slug + ".png"
	}
	return prefix + ".png"
}

func sanitizeShareCardSlug(raw string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
