package pages

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

type sweepAxisOption struct {
	value, label string
}

var sweepContextPresets = []int64{1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072}

func isNumericSweepAxis(field core.RunParamField) bool {
	switch field {
	case core.SweepAxisContextSize, core.RunParamGPULayers, core.RunParamThreads, core.RunParamGPUMemoryUtil:
		return true
	}
	return false
}

// parseSweepCustomValues splits comma/whitespace-separated candidates and rejects any invalid token.
func parseSweepCustomValues(field core.RunParamField, raw string) ([]string, bool) {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	for _, tok := range parts {
		if !core.ValidSweepValue(field, tok) {
			return nil, false
		}
	}
	return parts, true
}

func sweepCustomPlaceholder(field core.RunParamField) string {
	switch field {
	case core.SweepAxisContextSize:
		return "2048, 6144"
	case core.RunParamGPULayers:
		return "24, 48"
	case core.RunParamThreads:
		return "1, 2"
	case core.RunParamGPUMemoryUtil:
		return "0.75, 0.80"
	}
	return ""
}

// sweepAxisOptions lists the candidate values the launcher offers per tunable field.
func sweepAxisOptions(field core.RunParamField, model core.ModelAsset, hasModel bool) []sweepAxisOption {
	return sweepAxisOptionsFor(l10n.CurrentLocale(), field, model, hasModel)
}

func sweepAxisOptionsFor(loc string, field core.RunParamField, model core.ModelAsset, hasModel bool) []sweepAxisOption {
	switch field {
	case core.SweepAxisContextSize:
		return sweepContextOptions(model, hasModel)
	case core.RunParamGPULayers:
		return []sweepAxisOption{
			{"-1", l10n.T(loc, "services.params.gpu_all")},
			{"0", l10n.T(loc, "services.params.gpu_cpu")},
			{"16", "16"},
			{"32", "32"},
			{"64", "64"},
		}
	case core.RunParamThreads:
		n := runtime.NumCPU()
		if n <= 1 {
			return []sweepAxisOption{{"1", "1"}}
		}
		half := strconv.Itoa(max(1, n/2))
		return []sweepAxisOption{{half, half}, {strconv.Itoa(n), strconv.Itoa(n)}}
	case core.RunParamFlashAttn:
		return []sweepAxisOption{{"on", l10n.T(loc, "sweep.value.on")}, {"off", l10n.T(loc, "sweep.value.off")}}
	case core.RunParamKVCacheType:
		return []sweepAxisOption{{"f16", "f16"}, {"q8_0", "q8_0"}, {"q4_0", "q4_0"}}
	case core.RunParamGPUMemoryUtil:
		return []sweepAxisOption{{"0.85", "85%"}, {"0.90", "90%"}, {"0.95", "95%"}}
	case core.RunParamKVCacheDtype:
		return []sweepAxisOption{{"auto", "auto"}, {"fp8", "fp8"}, {"fp8_e4m3", "fp8_e4m3"}, {"fp8_e5m2", "fp8_e5m2"}}
	}
	return nil
}

func sweepContextOptions(model core.ModelAsset, hasModel bool) []sweepAxisOption {
	limit := int64(0)
	if hasModel && model.ContextLength != nil && *model.ContextLength > 0 {
		limit = *model.ContextLength
	}
	var vals []int64
	for _, v := range sweepContextPresets {
		if limit > 0 && v > limit {
			continue
		}
		vals = append(vals, v)
	}
	if limit > 0 {
		if !slices.Contains(vals, limit) {
			vals = append(vals, limit)
		}
		if len(vals) < 2 && limit/2 >= 256 && !slices.Contains(vals, limit/2) {
			vals = append(vals, limit/2)
		}
		slices.Sort(vals)
	}
	out := make([]sweepAxisOption, 0, len(vals))
	for _, v := range vals {
		out = append(out, sweepAxisOption{strconv.FormatInt(v, 10), formatContextTokens(v)})
	}
	return out
}

func parseSweepSpeedFloor(raw string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0, false
	}
	return f, true
}

func parseSweepBaseContext(raw string) (int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// formatSweepMemoryPair increases decimal precision when rounding would make estimated == available.
func formatSweepMemoryPair(estimated, available float64) (string, string) {
	for _, prec := range []int{1, 2, 3, 4} {
		est := strconv.FormatFloat(estimated, 'f', prec, 64)
		avail := strconv.FormatFloat(available, 'f', prec, 64)
		if est != avail || estimated <= available {
			return est, avail
		}
	}
	return strconv.FormatFloat(estimated, 'f', -1, 64), strconv.FormatFloat(available, 'f', -1, 64)
}

func sweepFixedSlotInfo(family string, base core.StandaloneStartRequest) (labelKey, value string, ok bool) {
	return sweepFixedSlotInfoFor(l10n.CurrentLocale(), family, base)
}

func sweepFixedSlotInfoFor(loc, family string, base core.StandaloneStartRequest) (labelKey, value string, ok bool) {
	if cleaned, cleanOK := core.SanitizeExtraArgs(base.ExtraArgs); cleanOK {
		base.ExtraArgs = cleaned
	}
	p := core.ParseRunParams(family, base)
	switch {
	case family == "" || family == "llama-cpp":
		if p.ParallelSlots != "" {
			return "sweep.fixed.parallel_slots", "-np " + p.ParallelSlots, true
		}
		return "sweep.fixed.parallel_slots", l10n.T(loc, "sweep.fixed.default"), true
	case family == "vllm":
		if p.MaxNumSeqs != "" {
			return "sweep.fixed.max_num_seqs", "--max-num-seqs " + p.MaxNumSeqs, true
		}
		return "sweep.fixed.max_num_seqs", l10n.T(loc, "sweep.fixed.default"), true
	}
	return "", "", false
}

func (s *viewState) sweepEstimatedDuration(pending int) (time.Duration, bool) {
	if pending <= 0 || s.model == "" || s.engine == "" {
		return 0, false
	}
	model, hasModel := s.findModelAsset(s.model)
	modelPath := ""
	if hasModel {
		modelPath = cleanMatchPath(model.Path)
	}
	family := s.serviceParamsEngineFamily(s.engine)
	var total time.Duration
	var count int
	for _, run := range s.historyRuns() {
		if (run.Status != "complete" && run.Status != "completed") || emptyText(run.Bundle) != core.SweepBundle {
			continue
		}
		runPath := cleanMatchPath(emptyText(run.ModelPath))
		var modelMatched bool
		if modelPath != "" && runPath != "" {
			modelMatched = runPath == modelPath
		} else {
			modelMatched = emptyText(run.ModelName) == s.model
		}
		if !modelMatched {
			continue
		}
		runFamily := strings.TrimSpace(emptyText(run.EngineFamily))
		engineMatched := false
		if runFamily != "" && family != "" {
			engineMatched = strings.EqualFold(runFamily, family)
		} else {
			engineMatched = emptyText(run.Engine) == s.engine
		}
		if !engineMatched {
			continue
		}
		from, err1 := time.Parse(time.RFC3339Nano, emptyText(run.StartedAt))
		to, err2 := time.Parse(time.RFC3339Nano, emptyText(run.FinishedAt))
		if err1 == nil && err2 == nil && to.After(from) {
			total += to.Sub(from)
			count++
		}
	}
	if count == 0 {
		return 0, false
	}
	return (total / time.Duration(count)) * time.Duration(pending), true
}

func sweepAxisLabelFor(c *ui.Context, field core.RunParamField) string {
	return l10n.T(contextLocale(c), "sweep.axis."+string(field))
}

func sweepAxisLabel(field core.RunParamField) string {
	return sweepAxisLabelFor(nil, field)
}

func sweepExcludeLabelFor(c *ui.Context, reason string) string {
	return l10n.T(contextLocale(c), "sweep.exclude."+reason)
}

func sweepExcludeLabel(reason string) string {
	return sweepExcludeLabelFor(nil, reason)
}

func sweepValueSummaryFor(c *ui.Context, field core.RunParamField, value string) string {
	loc := contextLocale(c)
	switch field {
	case core.SweepAxisContextSize:
		if n, err := strconv.ParseInt(value, 10, 64); err == nil {
			return formatContextTokens(n)
		}
	case core.RunParamGPULayers:
		switch value {
		case "-1":
			return l10n.T(loc, "services.params.gpu_all")
		case "0":
			return l10n.T(loc, "services.params.gpu_cpu")
		}
	case core.RunParamFlashAttn:
		return l10n.T(loc, "sweep.value."+value)
	}
	return fmt.Sprint(value)
}

func sweepValueSummary(field core.RunParamField, value string) string {
	return sweepValueSummaryFor(nil, field, value)
}
