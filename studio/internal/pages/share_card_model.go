package pages

import (
	"cmp"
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
	ID, Label     string
	Passed, Total int64
}

type shareCardSpeedSample struct {
	Label           string
	Prefill, Decode *float64
}

type shareCardEntry struct {
	Name, Subtitle, BrandHint, Engine, Backend string
	ContextSize                                *int64
	Hero, QualityComplete                      bool
	ScorePct, DecodeTPS, OutputTPS, PrefillTPS *float64
	Passed, Total                              *int64
	SpeedMetric                                string
	PeakMemGiB, MinAvailGiB                    *float64
	LatencyP50Sec, LatencyP95Sec               *float64
	CompletionNum, CompletionDen               *int64
	Categories                                 []shareCardCategory
	SpeedSamples                               []shareCardSpeedSample
}

type shareCardSpec struct {
	Kicker, Title, Subtitle, BundleLabel, Hardware, DateLabel, SuggestedFilename string
	DefaultTemplate                                                              shareCardTemplate
	AllowedTemplates                                                             []shareCardTemplate
	IsSpeedCard                                                                  bool
	SelectedRun                                                                  *shareCardEntry
	Entries                                                                      []shareCardEntry
}

type shareCardOptions struct {
	Template                              shareCardTemplate
	Ratio                                 shareCardRatio
	ThemeMode, Accent                     string
	StudioDark, HideHardware, RankByScore bool
	Locale                                string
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

// Choose a single speed measurement that covers the most runs. Prefer decode on ties.
func shareCardBatchSpeedMetric(entries []shareCardEntry) string {
	decode, output := 0, 0
	for _, entry := range entries {
		if entry.DecodeTPS != nil {
			decode++
		}
		if entry.OutputTPS != nil {
			output++
		}
	}
	if output > decode {
		return core.CompareSpeedOutput
	}
	if decode > 0 {
		return core.CompareSpeedDecode
	}
	return ""
}

func shareCardCleanModelLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.ContainsAny(s, `/\`) {
		s = strings.TrimRight(s, `/\`)
		if idx := strings.LastIndexAny(s, `/\`); idx >= 0 && idx+1 < len(s) {
			s = s[idx+1:]
		}
	}
	return s
}

func shareCardDisambiguateNames(entries []shareCardEntry) {
	counts, seen := map[string]int{}, map[string]int{}
	for _, e := range entries {
		counts[e.Name]++
	}
	for i := range entries {
		name := entries[i].Name
		if counts[name] <= 1 {
			continue
		}
		if extra := strings.TrimSpace(entries[i].Subtitle); extra != "" && extra != name {
			cand := name + " (" + extra + ")"
			seen[cand]++
			entries[i].Name = pick(seen[cand] > 1, fmt.Sprintf("%s #%d", cand, seen[cand]), cand)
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
	if v == nil {
		return nil
	}
	return shareCardFloatPtr(*v)
}

func shareCardCloneInt64(v *int64) *int64 { return cloneBytesPtr(v) }

func shareCardBytesToGiB(v *float64) *float64 {
	if v == nil || *v <= 0 {
		return nil
	}
	return shareCardFloatPtr(*v / float64(1<<30))
}

func shareCardMSToSec(v *float64) *float64 {
	if v == nil || *v < 0 {
		return nil
	}
	return shareCardFloatPtr(*v / 1000.0)
}

func shareCardHardwareFromMachine(m core.ReportMachine, fallback string) string {
	parts := appendNonEmpty(nil, strings.TrimSpace(emptyText(m.CPU)))
	if m.MemoryTotalBytes != nil && *m.MemoryTotalBytes > 0 {
		if gb := math.Round(float64(*m.MemoryTotalBytes) / float64(1<<30)); gb > 0 {
			parts = append(parts, fmt.Sprintf("%.0f GB", gb))
		}
	}
	return cmp.Or(strings.Join(parts, " · "), strings.TrimSpace(fallback))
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
	if obj["cpu_model"] != nil {
		parts = appendNonEmpty(parts, strings.TrimSpace(fmt.Sprint(obj["cpu_model"])))
	}
	for _, item := range obj.object("gpu").list("devices") {
		g := deviceItem(item)
		if g["name"] != nil {
			if name := strings.TrimSpace(fmt.Sprint(g["name"])); name != "" && (len(parts) == 0 || !strings.Contains(strings.ToLower(parts[0]), strings.ToLower(name))) {
				parts = append(parts, name)
				break
			}
		}
	}
	if mem, ok := sweepDeviceBytes(obj["memory_total_bytes"]); ok && mem > 0 {
		if gb := math.Round(float64(mem) / float64(1<<30)); gb > 0 {
			parts = append(parts, fmt.Sprintf("%.0f GB", gb))
		}
	}
	return strings.Join(parts, " · ")
}

func shareCardDateFromRunID(runID string) string {
	if prefix, _, ok := strings.Cut(strings.TrimSpace(runID), "-"); ok && prefix != "" {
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
	if translated := l10n.T(loc, key); translated != "" && translated != key {
		return translated
	}
	return cmp.Or(strings.TrimSpace(fallback), strings.TrimSpace(id))
}

func shareCardEntryFromRun(loc string, run core.ReportRun, preferDecode bool) shareCardEntry {
	name, eng, backend := shareCardCleanModelLabel(reportModel(run)), reportRunEngine(run), strings.TrimSpace(run.Profile.Engine.Backend)
	subParts := appendNonEmpty(nil, eng, strings.ToUpper(backend), shareCardContextLabel(run.ContextSize))
	entry := shareCardEntry{
		Name: name, Subtitle: strings.Join(subParts, " · "), BrandHint: name, Engine: eng, Backend: backend,
		ContextSize: shareCardCloneInt64(run.ContextSize), Passed: shareCardCloneInt64(run.Dashboard.Quality.Numerator),
		Total: shareCardCloneInt64(run.Dashboard.Quality.Denominator), QualityComplete: run.Dashboard.Quality.Complete,
		PeakMemGiB: shareCardBytesToGiB(run.Dashboard.SampledPeakRSSBytes), MinAvailGiB: shareCardBytesToGiB(run.Dashboard.SampledMinimumAvailableBytes),
		LatencyP50Sec: shareCardMSToSec(run.Dashboard.Latency.P50), LatencyP95Sec: shareCardMSToSec(run.Dashboard.Latency.P95),
		CompletionNum: shareCardCloneInt64(run.Summary.CompletionRate.Numerator), CompletionDen: shareCardCloneInt64(run.Summary.CompletionRate.Denominator),
	}
	if run.Dashboard.Quality.Complete && entry.Passed != nil && entry.Total != nil && *entry.Total > 0 {
		entry.ScorePct = shareCardFloatPtr(float64(*entry.Passed) * 100 / float64(*entry.Total))
	}
	if tp := run.Dashboard.Throughput; tp != nil {
		entry.DecodeTPS, entry.OutputTPS = shareCardCloneFloat(tp.DecodeTokensPerSecond), shareCardCloneFloat(tp.OutputTokensPerSecond)
		switch {
		case preferDecode && entry.DecodeTPS != nil:
			entry.SpeedMetric = "decode"
		case entry.OutputTPS != nil:
			entry.SpeedMetric = "output"
		case entry.DecodeTPS != nil:
			entry.SpeedMetric = "decode"
		}
	}
	for _, cat := range run.Dashboard.Categories {
		if cat.Rate.Numerator != nil && cat.Rate.Denominator != nil && *cat.Rate.Denominator > 0 {
			entry.Categories = append(entry.Categories, shareCardCategory{
				ID: cat.ID, Label: shareCardCategoryLabel(loc, cat.ID, cat.Label), Passed: *cat.Rate.Numerator, Total: *cat.Rate.Denominator,
			})
		}
	}
	return entry
}

func buildSingleRunShareCard(loc string, run core.ReportRun, fallbackHW string) shareCardSpec {
	entry := shareCardEntryFromRun(loc, run, run.Dashboard.Throughput != nil && run.Dashboard.Throughput.DecodeTokensPerSecond != nil)
	entry.Hero = true
	return shareCardSpec{
		Kicker: l10n.T(loc, "share_card.kicker.single"), Title: entry.Name, Subtitle: entry.Subtitle,
		BundleLabel: strings.TrimSpace(run.Facets.BundleLabel), Hardware: shareCardHardwareFromMachine(run.Profile.Machine, fallbackHW),
		DateLabel: shareCardDateFromRunID(run.Source.RunID), DefaultTemplate: shareTemplateSingle,
		AllowedTemplates: []shareCardTemplate{shareTemplateSingle}, Entries: []shareCardEntry{entry},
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
	entries, selected := shareCardBatchEntries(loc, runs, selectedIndex)
	first := runs[selectedIndex]
	allowed := []shareCardTemplate{shareTemplateQwenGrid}
	if shareCardCountParetoPoints(entries) >= 2 {
		allowed = append(allowed, shareTemplatePareto)
	}
	if len(shareCardRankMetrics(entries)) > 0 {
		allowed = append(allowed, shareTemplateLeaderboard)
	}
	allowed = append(allowed, shareTemplateSingle)
	return shareCardSpec{
		SelectedRun: &selected, Title: l10n.T(loc, "share_card.title.batch"),
		Subtitle: l10n.Tf(loc, "share_card.subtitle.batch", "count", len(runs)), BundleLabel: strings.TrimSpace(first.Facets.BundleLabel),
		Hardware: shareCardHardwareFromMachine(first.Profile.Machine, fallbackHW), DateLabel: shareCardDateFromRunID(first.Source.RunID),
		DefaultTemplate: shareTemplateQwenGrid, AllowedTemplates: allowed, Entries: entries,
		SuggestedFilename: shareCardFilename("inferyard-batch", selected.Name),
	}
}

// Keep the selected run's original label for its single-run card.
func shareCardBatchEntries(loc string, runs []core.ReportRun, selectedIndex int) ([]shareCardEntry, shareCardEntry) {
	facets := analyzeReportBatch(runs)
	var selected shareCardEntry
	entries := make([]shareCardEntry, 0, len(runs))
	for i, run := range runs {
		e := shareCardEntryFromRun(loc, run, facets.allDecodeSpeed)
		e.Hero = i == selectedIndex
		if e.Hero {
			selected = e
			if selected.DecodeTPS != nil {
				selected.SpeedMetric = "decode"
			}
		}
		if !facets.multiModel {
			if detail := strings.Join(reportRunSubtitleParts(run, facets), " · "); detail != "" {
				e.Name, e.Subtitle = detail, e.Name
			}
		}
		entries = append(entries, e)
	}
	shareCardDisambiguateNames(entries)
	if selectedIndex > 0 {
		sel := entries[selectedIndex]
		copy(entries[1:selectedIndex+1], entries[:selectedIndex])
		entries[0] = sel
	}
	return entries, selected
}
