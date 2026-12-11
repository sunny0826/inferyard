package catalog

import (
	"encoding/json"
	"math"
	"strconv"
)

func optNonNegFloat64(v any) *float64 {
	var f float64
	switch x := v.(type) {
	case int:
		f = float64(x)
	case int64:
		f = float64(x)
	case float64:
		f = x
	case json.Number:
		parsed, err := strconv.ParseFloat(string(x), 64)
		if err != nil {
			return nil
		}
		f = parsed
	default:
		return nil
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return nil
	}
	return &f
}

func round2(v float64) float64 {
	return math.RoundToEven(v*100) / 100
}

type reportMetricCandidates struct {
	gpuBytes, decodeTPS, outputTPS, latencyP50, latencyP95, contextSize []any
}

func firstValid[T any](candidates []any, parse func(any) *T) *T {
	for _, c := range candidates {
		if v := parse(c); v != nil {
			return v
		}
	}
	return nil
}

func optContextSize(v any) *int64 {
	if n := optInt64(v); n != nil && *n >= 1 {
		return n
	}
	return nil
}

// addReportMetricFields sets optional report metrics only when known so legacy entries stay absent.
func addReportMetricFields(fields map[string]any, c reportMetricCandidates) {
	if v := firstValid(c.gpuBytes, optNonNegFloat64); v != nil && *v < math.MaxInt64 {
		fields["peak_gpu_mem_bytes"] = int64(*v)
	}
	if v := firstValid(c.decodeTPS, optPosFloat64); v != nil {
		fields["decode_tps"] = round2(*v)
	}
	if v := firstValid(c.outputTPS, optPosFloat64); v != nil {
		fields["output_tps"] = round2(*v)
	}
	if v := firstValid(c.latencyP50, optNonNegFloat64); v != nil {
		fields["latency_p50_ms"] = round2(*v)
	}
	if v := firstValid(c.latencyP95, optNonNegFloat64); v != nil {
		fields["latency_p95_ms"] = round2(*v)
	}
	if v := firstValid(c.contextSize, optContextSize); v != nil {
		fields["context_size"] = *v
	}
}
