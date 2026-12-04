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

func buildCompareShareCard(loc string, cmp *core.ReportComparison, leftTitle, rightTitle, fallbackHW string) shareCardSpec {
	if cmp == nil {
		return shareCardSpec{}
	}
	left := shareCardEntryFromCompare(leftTitle, cmp.LeftQuality, cmp.LeftBackend, true)
	right := shareCardEntryFromCompare(rightTitle, cmp.RightQuality, cmp.RightBackend, false)
	if len(cmp.Runs) == 1 {
		r := cmp.Runs[0]
		if r.Left != nil {
			left = shareCardEntryFromCompare(firstNonEmpty(r.LeftModel, r.Model, leftTitle), *r.Left, firstNonEmpty(r.LeftBackend, cmp.LeftBackend), true)
			left.Subtitle = leftTitle
			left.SpeedMetric = r.SpeedMetric
		}
		if r.Right != nil {
			right = shareCardEntryFromCompare(firstNonEmpty(r.RightModel, r.Model, rightTitle), *r.Right, firstNonEmpty(r.RightBackend, cmp.RightBackend), false)
			right.Subtitle = rightTitle
			right.SpeedMetric = r.SpeedMetric
		}
		leftCats, rightCats := shareCardCompareCategories(loc, cmp.Cases)
		left.Categories = leftCats
		right.Categories = rightCats
	}
	title := fmt.Sprintf("%s vs %s", left.Name, right.Name)
	return shareCardSpec{
		Kicker:            l10n.T(loc, "share_card.kicker.compare"),
		Title:             title,
		Subtitle:          l10n.T(loc, "share_card.subtitle.compare"),
		Hardware:          strings.TrimSpace(fallbackHW),
		DateLabel:         time.Now().Format("2006-01-02"),
		DefaultTemplate:   shareTemplateQwenGrid,
		AllowedTemplates:  []shareCardTemplate{shareTemplateQwenGrid, shareTemplateLeaderboard},
		SelectedIndex:     0,
		Entries:           []shareCardEntry{left, right},
		SuggestedFilename: shareCardFilename("inferyard-compare", left.Name+"-vs-"+right.Name),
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
		if req == nil || req.Quality == nil {
			return
		}
		q := *req.Quality
		if q != "pass" && q != "fail" {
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
			if q == "pass" {
				b.lPass++
			}
		} else {
			b.rTotal++
			if q == "pass" {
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
		modelName := firstNonEmpty(it.Request.Model, rec.Base.Model)
		paramSummary := strings.TrimSpace(sweepItemParamSummary(rec, it))
		label := modelName
		sub := firstNonEmpty(paramSummary, it.Request.Engine, rec.Family)
		if !rec.IsCombo() && paramSummary != "" {
			label = paramSummary
			sub = modelName
		}
		e := shareCardEntryFromCompare(label, *it.Metrics, "", sweepIsRecommendedItem(rec, it.Index))
		e.BrandHint = modelName
		e.Subtitle = sub
		e.Engine = firstNonEmpty(it.Request.Engine, rec.Family)
		e.SpeedMetric = metric
		entries = append(entries, e)
	}
	slices.SortStableFunc(entries, func(a, b shareCardEntry) int {
		if a.Hero != b.Hero {
			if a.Hero {
				return -1
			}
			return 1
		}
		as, _ := a.primarySpeed()
		bs, _ := b.primarySpeed()
		if a.ScorePct != nil && b.ScorePct != nil && *a.ScorePct != *b.ScorePct {
			return cmp.Compare(*b.ScorePct, *a.ScorePct)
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
		SuggestedFilename: shareCardFilename("inferyard-sweep", title),
	}
}

func buildSpeedShareCard(loc string, task *speedTask, history []*speedTask, fallbackHW string) shareCardSpec {
	if task == nil {
		return shareCardSpec{}
	}
	makeEntry := func(t *speedTask, hero bool) shareCardEntry {
		ctx := int64(t.context)
		e := shareCardEntry{
			Name:        fmt.Sprintf("%s · %s", t.model, speedContext(t.context)),
			Subtitle:    strings.TrimSpace(t.engine),
			BrandHint:   t.model,
			Engine:      t.engine,
			Backend:     t.backend,
			ContextSize: &ctx,
			Hero:        hero,
			SpeedMetric: "decode",
		}
		if t.summary != nil {
			e.PrefillTPS = shareCardCloneFloat(t.summary.prefill)
			e.DecodeTPS = shareCardCloneFloat(t.summary.decode)
			e.LatencyP50Sec = shareCardCloneFloat(t.summary.seconds)
		}
		for i, smp := range t.samples {
			if smp.decode == nil && smp.prefill == nil {
				continue
			}
			e.SpeedSamples = append(e.SpeedSamples, shareCardSpeedSample{
				Label:   fmt.Sprintf("#%d", i+1),
				Prefill: shareCardCloneFloat(smp.prefill),
				Decode:  shareCardCloneFloat(smp.decode),
			})
		}
		return e
	}

	entries := []shareCardEntry{makeEntry(task, true)}
	seenCtx := map[int]bool{task.context: true}
	for _, h := range history {
		if h == nil || h.id == task.id || h.summary == nil {
			continue
		}
		if h.model == task.model && h.engine == task.engine && !seenCtx[h.context] {
			seenCtx[h.context] = true
			entries = append(entries, makeEntry(h, false))
		}
	}
	allowed := []shareCardTemplate{shareTemplateSingle}
	if len(entries) >= 2 {
		allowed = []shareCardTemplate{shareTemplateSingle, shareTemplateLeaderboard}
	}
	return shareCardSpec{
		Kicker:            l10n.T(loc, "share_card.kicker.speed"),
		Title:             task.model,
		Subtitle:          fmt.Sprintf("%s · %s", task.engine, speedContext(task.context)),
		BundleLabel:       "zh-context-speed",
		Hardware:          strings.TrimSpace(fallbackHW),
		DateLabel:         shareCardDateFromISO(task.startedAt, ""),
		DefaultTemplate:   shareTemplateSingle,
		AllowedTemplates:  allowed,
		IsSpeedCard:       true,
		SelectedIndex:     0,
		Entries:           entries,
		SuggestedFilename: shareCardFilename("inferyard-speed", task.model),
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
	n := 0
	for _, e := range entries {
		sp, _ := e.primarySpeed()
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
