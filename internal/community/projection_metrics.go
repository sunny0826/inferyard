package community

import (
	"encoding/json"
	"math"
	"sort"
	"strings"
)

type reportMetrics struct {
	peakGPUMemBytes *int64
	decodeTPS       *float64
	outputTPS       *float64
	latencyP50Ms    *float64
	latencyP95Ms    *float64
	contextSize     *int64
}

func finiteFloat(v *float64) (float64, bool) {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return 0, false
	}
	return *v, true
}

func positiveFloat(v *float64) *float64 {
	if f, ok := finiteFloat(v); ok && f > 0 {
		return &f
	}
	return nil
}

func nonNegativeFloat(v *float64) *float64 {
	if f, ok := finiteFloat(v); ok && f >= 0 {
		return &f
	}
	return nil
}

func nonNegativeBytes(v *float64) *int64 {
	if f, ok := finiteFloat(v); ok && f >= 0 && f < math.MaxInt64 {
		n := int64(f)
		return &n
	}
	return nil
}

func reportMetricsFromInput(runDir string, in StudioRunInput) reportMetrics {
	ctx := in.ContextSize
	if ctx == nil || *ctx < 1 {
		ctx = readFrozenConfig(runDir).Conditions.ContextSize
	}
	if ctx != nil && *ctx < 1 {
		ctx = nil
	}
	return reportMetrics{
		peakGPUMemBytes: nonNegativeBytes(in.SampledPeakGPUBytes),
		decodeTPS:       positiveFloat(in.DecodeTokensPerSecond),
		outputTPS:       positiveFloat(in.OutputTokensPerSecond),
		latencyP50Ms:    nonNegativeFloat(in.LatencyP50Ms),
		latencyP95Ms:    nonNegativeFloat(in.LatencyP95Ms),
		contextSize:     ctx,
	}
}

// reduceFallbackLatency mirrors dashboard latency (L03 nearest-rank; p95 needs >= 20 samples).
func reduceFallbackLatency(requests []reducedRequest) (*float64, *float64) {
	var vals []float64
	for _, r := range requests {
		if r.ExecutionState != "completed" || r.Terminal == nil || r.Terminal.TSendNS == nil || r.Terminal.TTerminalNS == nil {
			continue
		}
		start, end := *r.Terminal.TSendNS, *r.Terminal.TTerminalNS
		if start < 0 || end < start {
			continue
		}
		vals = append(vals, float64(end-start)/1e6)
	}
	if len(vals) == 0 {
		return nil, nil
	}
	sort.Float64s(vals)
	p50 := vals[int(math.Ceil(float64(len(vals))*0.5))-1]
	if len(vals) < 20 {
		return &p50, nil
	}
	p95 := vals[int(math.Ceil(float64(len(vals))*0.95))-1]
	return &p50, &p95
}

// reduceFallbackMemoryPeaks mirrors reporting.MemoryView + dashboardMemory for service_rss and service_gpu_memory.
func reduceFallbackMemoryPeaks(path string) (*float64, *float64) {
	lines, _, err := readJSONLLines(path)
	if err != nil || len(lines) == 0 {
		return nil, nil
	}
	clocks := map[string]bool{}
	peaks := map[string]map[string]float64{"service_rss": {}, "service_gpu_memory": {}}
	seen := map[string]map[string]bool{"service_rss": {}, "service_gpu_memory": {}}
	anyValidRow := false
	for _, line := range lines {
		var row struct {
			MetricName string   `json:"metric_name"`
			Phase      string   `json:"phase"`
			Source     string   `json:"source"`
			ClockID    string   `json:"clock_id"`
			Value      *float64 `json:"value"`
		}
		if json.Unmarshal(line, &row) != nil {
			continue
		}
		if row.MetricName != "service_rss" && row.MetricName != "system_mem_available" && row.MetricName != "service_gpu_memory" {
			continue
		}
		if row.Phase == "residual" || strings.HasSuffix(row.Source, ":cycle_confirmed_idle") {
			continue
		}
		anyValidRow = true
		clocks[row.ClockID] = true
		bySource, ok := peaks[row.MetricName]
		if !ok {
			continue
		}
		seen[row.MetricName][row.Source] = true
		if row.Value == nil {
			continue
		}
		valMiB := *row.Value / mibBytes
		if prev, ok := bySource[row.Source]; !ok || valMiB > prev {
			bySource[row.Source] = valMiB
		}
	}
	if !anyValidRow || len(clocks) != 1 {
		return nil, nil
	}
	peak := func(metric string) *float64 {
		if len(seen[metric]) != 1 {
			return nil
		}
		for _, maxMiB := range peaks[metric] {
			v := maxMiB * mibBytes
			return &v
		}
		return nil
	}
	return peak("service_rss"), peak("service_gpu_memory")
}
