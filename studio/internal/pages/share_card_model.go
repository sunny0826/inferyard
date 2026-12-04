package pages

import (
	"fmt"
	"math"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

type shareCardTemplate uint8

const (
	shareTemplateQwenGrid shareCardTemplate = iota
	shareTemplatePareto
	shareTemplateSingle
	shareTemplateLeaderboard
)

type shareCardRatio uint8

const (
	shareRatioLandscape shareCardRatio = iota
	shareRatioPortrait
)

type shareCardCategory struct {
	ID     string
	Label  string
	Passed int64
	Total  int64
}

type shareCardSpeedSample struct {
	Label   string
	Prefill *float64
	Decode  *float64
}

type shareCardEntry struct {
	Name            string
	Subtitle        string
	BrandHint       string
	Engine          string
	Backend         string
	ContextSize     *int64
	Hero            bool
	ScorePct        *float64
	Passed          *int64
	Total           *int64
	QualityComplete bool
	DecodeTPS       *float64
	OutputTPS       *float64
	PrefillTPS      *float64
	SpeedMetric     string // "decode" | "output" | ""
	PeakMemGiB      *float64
	MinAvailGiB     *float64
	LatencyP50Sec   *float64
	LatencyP95Sec   *float64
	CompletionNum   *int64
	CompletionDen   *int64
	Categories      []shareCardCategory
	SpeedSamples    []shareCardSpeedSample
}

type shareCardSpec struct {
	Kicker            string
	Title             string
	Subtitle          string
	BundleLabel       string
	Hardware          string
	DateLabel         string
	DefaultTemplate   shareCardTemplate
	AllowedTemplates  []shareCardTemplate
	IsSpeedCard       bool
	SelectedIndex     int
	Entries           []shareCardEntry
	SuggestedFilename string
}

type shareCardOptions struct {
	Template     shareCardTemplate
	Ratio        shareCardRatio
	ThemeMode    string // core.ThemeSystem | core.ThemeLight | core.ThemeDark
	Accent       string
	StudioDark   bool
	HideHardware bool
	Locale       string
}

func (e shareCardEntry) primarySpeed() (val *float64, metric string) {
	if e.SpeedMetric == "decode" && e.DecodeTPS != nil {
		return e.DecodeTPS, "decode"
	}
	if e.SpeedMetric == "output" && e.OutputTPS != nil {
		return e.OutputTPS, "output"
	}
	if e.DecodeTPS != nil {
		return e.DecodeTPS, "decode"
	}
	if e.OutputTPS != nil {
		return e.OutputTPS, "output"
	}
	return nil, ""
}

func (e shareCardEntry) speedForMetric(metric string) *float64 {
	switch metric {
	case "decode":
		return e.DecodeTPS
	case "output":
		return e.OutputTPS
	default:
		return nil
	}
}

// shareCardBatchSpeedMetric chooses one consistent speed metric across all
// entries in a chart so decode speed and output throughput are never mixed on
// the same axis or ranking.
func shareCardBatchSpeedMetric(entries []shareCardEntry) string {
	hasAnySpeed := false
	allDecode := true
	hasOutput := false
	for _, e := range entries {
		if e.DecodeTPS == nil && e.OutputTPS == nil {
			continue
		}
		hasAnySpeed = true
		if e.DecodeTPS == nil {
			allDecode = false
		}
		if e.OutputTPS != nil {
			hasOutput = true
		}
	}
	if !hasAnySpeed {
		return ""
	}
	if allDecode {
		return "decode"
	}
	if hasOutput {
		return "output"
	}
	return "decode"
}

func shareCardCleanModelLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.ContainsAny(s, `/\`) {
		s = strings.TrimRight(s, `/\`)
		if idx := strings.LastIndexAny(s, `/\`); idx >= 0 && idx+1 < len(s) {
			s = s[idx+1:]
		}
	}
	return s
}

func shareCardDisambiguateNames(entries []shareCardEntry) {
	counts := map[string]int{}
	for _, e := range entries {
		counts[e.Name]++
	}
	seen := map[string]int{}
	for i := range entries {
		name := entries[i].Name
		if counts[name] <= 1 {
			continue
		}
		extra := strings.TrimSpace(entries[i].Subtitle)
		if extra != "" && extra != name {
			cand := name + " (" + extra + ")"
			seen[cand]++
			if seen[cand] > 1 {
				entries[i].Name = fmt.Sprintf("%s #%d", cand, seen[cand])
			} else {
				entries[i].Name = cand
			}
			continue
		}
		seen[name]++
		entries[i].Name = fmt.Sprintf("%s #%d", name, seen[name])
	}
}

func shareCardFloatPtr(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

func shareCardCloneFloat(v *float64) *float64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	out := *v
	return &out
}

func shareCardCloneInt64(v *int64) *int64 {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}

func shareCardBytesToGiB(v *float64) *float64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || *v <= 0 {
		return nil
	}
	return shareCardFloatPtr(*v / float64(1<<30))
}

func shareCardMSToSec(v *float64) *float64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 {
		return nil
	}
	return shareCardFloatPtr(*v / 1000.0)
}

func shareCardHardwareFromMachine(m core.ReportMachine, fallback string) string {
	var parts []string
	if cpu := strings.TrimSpace(emptyText(m.CPU)); cpu != "" {
		parts = append(parts, cpu)
	}
	if m.MemoryTotalBytes != nil && *m.MemoryTotalBytes > 0 {
		gb := math.Round(float64(*m.MemoryTotalBytes) / float64(1<<30))
		if gb > 0 {
			parts = append(parts, fmt.Sprintf("%.0f GB", gb))
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " · ")
	}
	return strings.TrimSpace(fallback)
}

func shareCardHardwareFromDeviceSnapshot(raw []byte) string {
	obj, err := parseDeviceSnapshot(raw)
	if err != nil || len(obj) == 0 {
		return ""
	}
	if nested := obj.object("hardware"); len(nested) > 0 {
		obj = nested
	}
	var parts []string
	if cpu := strings.TrimSpace(fmt.Sprint(obj["cpu_model"])); obj["cpu_model"] != nil && cpu != "" {
		parts = append(parts, cpu)
	}
	for _, item := range obj.object("gpu").list("devices") {
		g := deviceItem(item)
		if name := strings.TrimSpace(fmt.Sprint(g["name"])); g["name"] != nil && name != "" {
			if len(parts) == 0 || !strings.Contains(strings.ToLower(parts[0]), strings.ToLower(name)) {
				parts = append(parts, name)
				break
			}
		}
	}
	if mem, ok := sweepDeviceBytes(obj["memory_total_bytes"]); ok && mem > 0 {
		gb := math.Round(float64(mem) / float64(1<<30))
		if gb > 0 {
			parts = append(parts, fmt.Sprintf("%.0f GB", gb))
		}
	}
	return strings.Join(parts, " · ")
}

func shareCardDateFromRunID(runID string) string {
	trimmed := strings.TrimSpace(runID)
	if idx := strings.IndexByte(trimmed, '-'); idx > 0 {
		prefix := trimmed[:idx]
		if ts, err := time.Parse("20060102T150405Z", prefix); err == nil {
			return ts.Local().Format("2006-01-02")
		}
	}
	return time.Now().Format("2006-01-02")
}

func shareCardContextLabel(ctx *int64) string {
	if ctx == nil || *ctx <= 0 {
		return ""
	}
	if *ctx >= 1024 && *ctx%1024 == 0 {
		return fmt.Sprintf("%dK", *ctx/1024)
	}
	if *ctx >= 1000 && *ctx%1000 == 0 {
		return fmt.Sprintf("%dK", *ctx/1000)
	}
	return fmt.Sprintf("%d", *ctx)
}

func shareCardCategoryLabel(loc, id, fallback string) string {
	key := "share_card.category." + strings.ToLower(strings.TrimSpace(id))
	translated := l10n.T(loc, key)
	if translated != "" && translated != key {
		return translated
	}
	if strings.TrimSpace(fallback) != "" {
		return strings.TrimSpace(fallback)
	}
	return strings.TrimSpace(id)
}

func shareCardEntryFromRun(loc string, run core.ReportRun, preferDecode bool) shareCardEntry {
	name := shareCardCleanModelLabel(reportModel(run))
	eng := reportRunEngine(run)
	backend := strings.TrimSpace(run.Profile.Engine.Backend)
	var subParts []string
	if eng != "" {
		subParts = append(subParts, eng)
	}
	if backend != "" {
		subParts = append(subParts, strings.ToUpper(backend))
	}
	if ctxLabel := shareCardContextLabel(run.ContextSize); ctxLabel != "" {
		subParts = append(subParts, ctxLabel)
	}

	entry := shareCardEntry{
		Name:            name,
		Subtitle:        strings.Join(subParts, " · "),
		BrandHint:       name,
		Engine:          eng,
		Backend:         backend,
		ContextSize:     shareCardCloneInt64(run.ContextSize),
		Passed:          shareCardCloneInt64(run.Dashboard.Quality.Numerator),
		Total:           shareCardCloneInt64(run.Dashboard.Quality.Denominator),
		QualityComplete: run.Dashboard.Quality.Complete,
		PeakMemGiB:      shareCardBytesToGiB(run.Dashboard.SampledPeakRSSBytes),
		MinAvailGiB:     shareCardBytesToGiB(run.Dashboard.SampledMinimumAvailableBytes),
		LatencyP50Sec:   shareCardMSToSec(run.Dashboard.Latency.P50),
		LatencyP95Sec:   shareCardMSToSec(run.Dashboard.Latency.P95),
		CompletionNum:   shareCardCloneInt64(run.Summary.CompletionRate.Numerator),
		CompletionDen:   shareCardCloneInt64(run.Summary.CompletionRate.Denominator),
	}
	if run.Dashboard.Quality.Complete && entry.Passed != nil && entry.Total != nil && *entry.Total > 0 {
		entry.ScorePct = shareCardFloatPtr(float64(*entry.Passed) * 100 / float64(*entry.Total))
	}
	if tp := run.Dashboard.Throughput; tp != nil {
		entry.DecodeTPS = shareCardCloneFloat(tp.DecodeTokensPerSecond)
		entry.OutputTPS = shareCardCloneFloat(tp.OutputTokensPerSecond)
		if preferDecode && entry.DecodeTPS != nil {
			entry.SpeedMetric = "decode"
		} else if entry.OutputTPS != nil {
			entry.SpeedMetric = "output"
		} else if entry.DecodeTPS != nil {
			entry.SpeedMetric = "decode"
		}
	}
	for _, cat := range run.Dashboard.Categories {
		if cat.Rate.Numerator == nil || cat.Rate.Denominator == nil || *cat.Rate.Denominator <= 0 {
			continue
		}
		entry.Categories = append(entry.Categories, shareCardCategory{
			ID:     cat.ID,
			Label:  shareCardCategoryLabel(loc, cat.ID, cat.Label),
			Passed: *cat.Rate.Numerator,
			Total:  *cat.Rate.Denominator,
		})
	}
	return entry
}

func buildSingleRunShareCard(loc string, run core.ReportRun, fallbackHW string) shareCardSpec {
	preferDecode := run.Dashboard.Throughput != nil && run.Dashboard.Throughput.DecodeTokensPerSecond != nil
	entry := shareCardEntryFromRun(loc, run, preferDecode)
	entry.Hero = true
	bundle := strings.TrimSpace(run.Facets.BundleLabel)
	return shareCardSpec{
		Kicker:            l10n.T(loc, "share_card.kicker.single"),
		Title:             entry.Name,
		Subtitle:          entry.Subtitle,
		BundleLabel:       bundle,
		Hardware:          shareCardHardwareFromMachine(run.Profile.Machine, fallbackHW),
		DateLabel:         shareCardDateFromRunID(run.Source.RunID),
		DefaultTemplate:   shareTemplateSingle,
		AllowedTemplates:  []shareCardTemplate{shareTemplateSingle},
		SelectedIndex:     0,
		Entries:           []shareCardEntry{entry},
		SuggestedFilename: shareCardFilename("inferyard", entry.Name),
	}
}

func buildBatchReportShareCard(loc string, runs []core.ReportRun, selectedIndex int, fallbackHW string) shareCardSpec {
	if len(runs) == 0 {
		return shareCardSpec{}
	}
	if len(runs) == 1 {
		return buildSingleRunShareCard(loc, runs[0], fallbackHW)
	}
	if selectedIndex < 0 || selectedIndex >= len(runs) {
		selectedIndex = 0
	}
	facets := analyzeReportBatch(runs)
	entries := make([]shareCardEntry, 0, len(runs))
	for i, run := range runs {
		e := shareCardEntryFromRun(loc, run, facets.allDecodeSpeed)
		if !facets.multiModel {
			if detail := strings.Join(reportRunSubtitleParts(run, facets), " · "); detail != "" {
				e.Name = detail
				e.Subtitle = reportModel(run)
			}
		}
		e.Hero = i == selectedIndex
		entries = append(entries, e)
	}
	shareCardDisambiguateNames(entries)
	// Put selected run first so hero styling always anchors slot 0 in Qwen grid.
	if selectedIndex > 0 {
		sel := entries[selectedIndex]
		entries = append([]shareCardEntry{sel}, append(entries[:selectedIndex], entries[selectedIndex+1:]...)...)
	}

	first := runs[selectedIndex]
	allowed := []shareCardTemplate{shareTemplateQwenGrid, shareTemplateLeaderboard}
	if shareCardCountParetoPoints(entries) >= 2 {
		allowed = []shareCardTemplate{shareTemplateQwenGrid, shareTemplatePareto, shareTemplateLeaderboard, shareTemplateSingle}
	} else {
		allowed = append(allowed, shareTemplateSingle)
	}
	return shareCardSpec{
		Kicker:            l10n.T(loc, "share_card.kicker.batch"),
		Title:             l10n.T(loc, "share_card.title.batch"),
		Subtitle:          l10n.Tf(loc, "share_card.subtitle.batch", "count", len(runs)),
		BundleLabel:       strings.TrimSpace(first.Facets.BundleLabel),
		Hardware:          shareCardHardwareFromMachine(first.Profile.Machine, fallbackHW),
		DateLabel:         shareCardDateFromRunID(first.Source.RunID),
		DefaultTemplate:   shareTemplateQwenGrid,
		AllowedTemplates:  allowed,
		SelectedIndex:     0,
		Entries:           entries,
		SuggestedFilename: shareCardFilename("inferyard-batch", first.Model),
	}
}
