package pages

import (
	"runtime"
	"strconv"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

type sweepAxisOption struct {
	value, label string
}

// sweepAxisOptions lists the candidate values the launcher offers per tunable field.
func sweepAxisOptions(field core.RunParamField, model core.ModelAsset, hasModel bool) []sweepAxisOption {
	switch field {
	case core.SweepAxisContextSize:
		var out []sweepAxisOption
		for _, v := range standaloneContextPresets {
			if hasModel && model.ContextLength != nil && *model.ContextLength > 0 && v > *model.ContextLength {
				continue
			}
			out = append(out, sweepAxisOption{strconv.FormatInt(v, 10), formatContextTokens(v)})
		}
		return out
	case core.RunParamGPULayers:
		return []sweepAxisOption{{"-1", l10n.TR("services.params.gpu_all")}, {"0", l10n.TR("services.params.gpu_cpu")}}
	case core.RunParamThreads:
		n := runtime.NumCPU()
		if n <= 1 {
			return []sweepAxisOption{{"1", "1"}}
		}
		half := strconv.Itoa(max(1, n/2))
		return []sweepAxisOption{{half, half}, {strconv.Itoa(n), strconv.Itoa(n)}}
	case core.RunParamFlashAttn:
		return []sweepAxisOption{{"on", l10n.TR("sweep.value.on")}, {"off", l10n.TR("sweep.value.off")}}
	case core.RunParamKVCacheType:
		return []sweepAxisOption{{"f16", "f16"}, {"q8_0", "q8_0"}, {"q4_0", "q4_0"}}
	case core.RunParamGPUMemoryUtil:
		return []sweepAxisOption{{"0.85", "85%"}, {"0.90", "90%"}, {"0.95", "95%"}}
	case core.RunParamKVCacheDtype:
		return []sweepAxisOption{{"auto", "auto"}, {"fp8", "fp8"}}
	}
	return nil
}

func sweepAxisLabel(field core.RunParamField) string {
	return l10n.TR("sweep.axis." + string(field))
}

func sweepExcludeLabel(reason string) string {
	return l10n.TR("sweep.exclude." + reason)
}

func sweepValueSummary(field core.RunParamField, value string) string {
	switch field {
	case core.SweepAxisContextSize:
		if n, err := strconv.ParseInt(value, 10, 64); err == nil {
			return formatContextTokens(n)
		}
	case core.RunParamGPULayers:
		switch value {
		case "-1":
			return l10n.TR("services.params.gpu_all")
		case "0":
			return l10n.TR("services.params.gpu_cpu")
		}
	case core.RunParamFlashAttn:
		return l10n.TR("sweep.value." + value)
	}
	return value
}
