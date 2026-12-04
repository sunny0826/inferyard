package pages

import (
	"cmp"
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
	sideA := l10n.T(loc, "share_card.compare.side_a")
	sideB := l10n.T(loc, "share_card.compare.side_b")
	left := shareCardEntryFromCompare(sideA, cmp.LeftQuality, cmp.LeftBackend, true)
	right := shareCardEntryFromCompare(sideB, cmp.RightQuality, cmp.RightBackend, false)
	if len(cmp.Runs) == 1 {
		r := cmp.Runs[0]
		if r.Left != nil {
			name := shareCardCleanModelLabel(firstNonEmpty(r.LeftModel, r.Model, sideA))
			left = shareCardEntryFromCompare(name, *r.Left, firstNonEmpty(r.LeftBackend, cmp.LeftBackend), true)
			left.Subtitle = sideA
			left.SpeedMetric = r.SpeedMetric
		}
		if r.Right != nil {
			name := shareCardCleanModelLabel(firstNonEmpty(r.RightModel, r.Model, sideB))
			right = shareCardEntryFromCompare(name, *r.Right, firstNonEmpty(r.RightBackend, cmp.RightBackend), false)
			right.Subtitle = sideB
			right.SpeedMetric = r.SpeedMetric
		}
		leftCats, rightCats := shareCardCompareCategories(loc, cmp.Cases)
		left.Categories = leftCats
		right.Categories = rightCats
	}
	entries := []shareCardEntry{left, right}
	shareCardDisambiguateNames(entries)
	title := fmt.Sprintf("%s vs %s", entries[0].Name, entries[1].Name)
	return shareCardSpec{
		Kicker:            l10n.T(loc, "share_card.kicker.compare"),
		Title:             title,
		Subtitle:          l10n.T(loc, "share_card.subtitle.compare"),
		DateLabel:         time.Now().Format("2006-01-02"),
		DefaultTemplate:   shareTemplateQwenGrid,
		AllowedTemplates:  []shareCardTemplate{shareTemplateQwenGrid, shareTemplateLeaderboard},
		SelectedIndex:     0,
		Entries:           entries,
		SuggestedFilename: shareCardFilename("inferyard-compare", entries[0].Name+"-vs-"+entries[1].Name),
	}
}

func shareCardEntryFromCompare(name string, m core.ReportCompareMetrics, backend string, hero bool) shareCardEntry {
	e := shareCardEntry{
		Name:            strings.TrimSpace(name),
		BrandHint:       strings.TrimSpace(name),
		Backend:         strings.TrimSpace(backend),
		Hero:            hero,
		Passed:          shareCardCloneInt64(m.Passed),
		Total:           shareCardCloneInt64(m.Valid),
		QualityComplete: m.QualityComplete == nil || *m.QualityComplete,
		DecodeTPS:       shareCardCloneFloat(m.DecodeTokensPerSecond),
		OutputTPS:       shareCardCloneFloat(m.OutputTokensPerSecond),
		PeakMemGiB:      shareCardBytesToGiB(m.PeakMemoryBytes),
		LatencyP50Sec:   shareCardMSToSec(m.LatencyP50Ms),
		LatencyP95Sec:   shareCardMSToSec(m.LatencyP95Ms),
	}
	if m.Rate != nil {
		e.ScorePct = shareCardFloatPtr(*m.Rate * 100)
	} else if e.QualityComplete && e.Passed != nil && e.Total != nil && *e.Total > 0 {
		e.ScorePct = shareCardFloatPtr(float64(*e.Passed) * 100 / float64(*e.Total))
	}
	if e.Backend != "" {
		e.Subtitle = strings.ToUpper(e.Backend)
	}
	return e
}

func shareCardCompareCategories(loc string, cases []core.ReportCompareCase) ([]shareCardCategory, []shareCardCategory) {
	type acc struct {
		label         string
		lPass, lTotal int64
		rPass, rTotal int64
	}
	order := []string{}
	buckets := map[string]*acc{}
	record := func(req *core.ReportRequest, isLeft bool) {
		if req == nil {
			return
		}
		passed := false
		counted := false
		if req.Quality != nil {
			switch *req.Quality {
			case "pass":
				passed, counted = true, true
			case "fail":
				counted = true
			}
		} else if req.State == "failed" {
			// Match CLI quality denominator: failed executions count in valid denominator.
			counted = true
		}
		if !counted {
			return
		}
		cat := strings.TrimSpace(req.CategoryLabel)
		if cat == "" {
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

func buildSweepShareCard(loc string, rec core.SweepRecord) shareCardSpec {
	metric := core.SweepDisplayMetric(rec)
	var entries []shareCardEntry
	for _, it := range rec.Items {
		if it.Status != core.SweepItemDone || it.Metrics == nil {
			continue
		}
		modelName := shareCardCleanModelLabel(firstNonEmpty(it.Request.Model, rec.Base.Model))
		paramSummary := strings.TrimSpace(sweepItemParamSummary(rec, it))
		engineLabel := firstNonEmpty(it.Request.Engine, it.Family, rec.Family)
		label := modelName
		sub := firstNonEmpty(paramSummary, engineLabel)
		if rec.IsCombo() && paramSummary != "" && engineLabel != "" && !strings.Contains(strings.ToLower(paramSummary), strings.ToLower(engineLabel)) {
			sub = engineLabel + " · " + paramSummary
		} else if !rec.IsCombo() && paramSummary != "" {
			label = paramSummary
			sub = modelName
		}
		e := shareCardEntryFromCompare(label, *it.Metrics, "", sweepIsRecommendedItem(rec, it.Index))
		e.BrandHint = modelName
		e.Subtitle = sub
		e.Engine = engineLabel
		e.SpeedMetric = metric
		entries = append(entries, e)
	}
	shareCardDisambiguateNames(entries)
	slices.SortStableFunc(entries, func(a, b shareCardEntry) int {
		if a.Hero != b.Hero {
			if a.Hero {
				return -1
			}
			return 1
		}
		if (a.ScorePct != nil) != (b.ScorePct != nil) {
			if a.ScorePct != nil {
				return -1
			}
			return 1
		}
		if a.ScorePct != nil && b.ScorePct != nil && *a.ScorePct != *b.ScorePct {
			return cmp.Compare(*b.ScorePct, *a.ScorePct)
		}
		as, _ := a.primarySpeed()
		bs, _ := b.primarySpeed()
		if (as != nil) != (bs != nil) {
			if as != nil {
				return -1
			}
			return 1
		}
		if as != nil && bs != nil {
			return cmp.Compare(*bs, *as)
		}
		return 0
	})
	if len(entries) > 0 && !entries[0].Hero {
		entries[0].Hero = true
	}
	allowed := []shareCardTemplate{shareTemplateLeaderboard}
	if len(entries) >= 2 {
		allowed = append(allowed, shareTemplateQwenGrid)
	}
	if shareCardCountParetoPoints(entries) >= 2 {
		allowed = append(allowed, shareTemplatePareto)
	}
	if len(entries) == 1 {
		allowed = []shareCardTemplate{shareTemplateSingle}
	}
	hw := strings.Join(sweepMachineHardwareParts(loc, rec.Hardware), " · ")
	title := firstNonEmpty(rec.Base.Model, l10n.T(loc, "sweep.tab"))
	if rec.IsCombo() {
		title = l10n.T(loc, "share_card.title.sweep_combo")
	}
	return shareCardSpec{
		Kicker:            l10n.T(loc, "share_card.kicker.sweep"),
		Title:             title,
		Subtitle:          l10n.Tf(loc, "share_card.subtitle.sweep", "count", len(entries)),
		BundleLabel:       strings.TrimSpace(rec.Bundle),
		Hardware:          hw,
		DateLabel:         shareCardDateFromISO(rec.UpdatedAt, rec.CreatedAt),
		DefaultTemplate:   allowed[0],
		AllowedTemplates:  allowed,
		SelectedIndex:     0,
		Entries:           entries,
		SuggestedFilename: shareCardFilename("inferyard-best-config", title),
	}
}

func buildSpeedShareCard(loc string, task *speedTask, hw string) shareCardSpec {
	if task == nil {
		return shareCardSpec{}
	}
	ctx := int64(task.context)
	modelName := shareCardCleanModelLabel(task.model)
	e := shareCardEntry{
		Name:        modelName,
		Subtitle:    fmt.Sprintf("%s · %s", strings.TrimSpace(task.engine), speedContext(task.context)),
		BrandHint:   modelName,
		Engine:      task.engine,
		Backend:     task.backend,
		ContextSize: &ctx,
		Hero:        true,
		SpeedMetric: "decode",
	}
	if task.summary != nil {
		e.PrefillTPS = shareCardCloneFloat(task.summary.prefill)
		e.DecodeTPS = shareCardCloneFloat(task.summary.decode)
		e.LatencyP50Sec = shareCardCloneFloat(task.summary.seconds)
	}
	for i, smp := range task.samples {
		if smp.decode == nil && smp.prefill == nil {
			continue
		}
		e.SpeedSamples = append(e.SpeedSamples, shareCardSpeedSample{
			Label:   fmt.Sprintf("#%d", i+1),
			Prefill: shareCardCloneFloat(smp.prefill),
			Decode:  shareCardCloneFloat(smp.decode),
		})
	}
	return shareCardSpec{
		Kicker:            l10n.T(loc, "share_card.kicker.speed"),
		Title:             modelName,
		Subtitle:          e.Subtitle,
		BundleLabel:       "zh-context-speed",
		Hardware:          strings.TrimSpace(hw),
		DateLabel:         shareCardDateFromISO(task.startedAt, ""),
		DefaultTemplate:   shareTemplateSingle,
		AllowedTemplates:  []shareCardTemplate{shareTemplateSingle},
		IsSpeedCard:       true,
		SelectedIndex:     0,
		Entries:           []shareCardEntry{e},
		SuggestedFilename: shareCardFilename("inferyard-speed", modelName),
	}
}

func shareCardDateFromISO(primary, fallback string) string {
	for _, raw := range []string{primary, fallback} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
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
		sp := e.speedForMetric(metric)
		if e.ScorePct != nil && sp != nil && *sp > 0 {
			n++
		}
	}
	return n
}

func shareCardFilename(prefix, raw string) string {
	var b strings.Builder
	b.WriteString(prefix)
	slug := sanitizeShareCardSlug(raw)
	if slug != "" {
		b.WriteByte('-')
		b.WriteString(slug)
	}
	b.WriteString(".png")
	return b.String()
}

func sanitizeShareCardSlug(raw string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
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
