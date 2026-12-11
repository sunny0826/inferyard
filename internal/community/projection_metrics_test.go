package community

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestStudioReportMetricsPresentAndAbsent(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", filepath.Join(tmp, "empty-cache"))

	full := filepath.Join(tmp, "run-full")
	writeTestSealedRun(t, full, testSealedRunOpts{
		complete: true,
		dashExtra: map[string]any{
			"throughput":                    map[string]any{"decode_tokens_per_second": 72.4, "output_tokens_per_second": 60.5},
			"latency":                       map[string]any{"p50": 812.5, "p95": 1500.25},
			"sampled_peak_gpu_memory_bytes": 6_442_450_944,
		},
		runExtra: map[string]any{"context_size": 8192},
	})
	res, err := SubmitRunDir(context.Background(), full, ProjectOptions{}, true, nil)
	if err != nil {
		t.Fatalf("SubmitRunDir full: %v", err)
	}
	sub := res.Submission
	if sub.SpeedMetric != "decode_tps" || *sub.SpeedTPS != 72.4 {
		t.Fatalf("speed changed: %s %v", sub.SpeedMetric, sub.SpeedTPS)
	}
	if *sub.PeakGPUMemBytes != 6_442_450_944 || *sub.DecodeTPS != 72.4 || *sub.OutputTPS != 60.5 ||
		*sub.LatencyP50Ms != 812.5 || *sub.LatencyP95Ms != 1500.25 || *sub.ContextSize != 8192 {
		t.Fatalf("unexpected metrics: %+v", sub)
	}

	bare := filepath.Join(tmp, "run-bare")
	writeTestSealedRun(t, bare, testSealedRunOpts{complete: true})
	res, err = SubmitRunDir(context.Background(), bare, ProjectOptions{}, true, nil)
	if err != nil {
		t.Fatalf("SubmitRunDir bare: %v", err)
	}
	raw, _ := json.Marshal(res.Submission)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	for _, key := range []string{"peak_gpu_mem_bytes", "output_tps", "latency_p50_ms", "latency_p95_ms", "context_size"} {
		v, ok := doc[key]
		if !ok || v != nil {
			t.Fatalf("%s = %v (present=%v), want null", key, v, ok)
		}
	}
	if doc["decode_tps"] != 72.4 {
		t.Fatalf("decode_tps = %v", doc["decode_tps"])
	}
}

func TestReportMetricsRejectNonFiniteAndNegative(t *testing.T) {
	nan, inf, neg, zero := math.NaN(), math.Inf(1), -1.0, 0.0
	badCtx := int64(0)
	m := reportMetricsFromInput("", StudioRunInput{
		SampledPeakGPUBytes:   &neg,
		DecodeTokensPerSecond: &nan,
		OutputTokensPerSecond: &zero,
		LatencyP50Ms:          &inf,
		LatencyP95Ms:          &neg,
		ContextSize:           &badCtx,
	})
	if m.peakGPUMemBytes != nil || m.decodeTPS != nil || m.outputTPS != nil || m.latencyP50Ms != nil || m.latencyP95Ms != nil || m.contextSize != nil {
		t.Fatalf("expected all nil, got %+v", m)
	}
	m = reportMetricsFromInput("", StudioRunInput{SampledPeakGPUBytes: &zero, LatencyP50Ms: &zero})
	if m.peakGPUMemBytes == nil || *m.peakGPUMemBytes != 0 || m.latencyP50Ms == nil || *m.latencyP50Ms != 0 {
		t.Fatalf("zero must be kept for non-negative fields: %+v", m)
	}
}

func TestSummaryFallbackReportMetrics(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", filepath.Join(tmp, "empty-cache"))
	run := filepath.Join(tmp, "run-summary")
	writeTestSealedRun(t, run, testSealedRunOpts{
		omitStudio: true,
		inputsDoc: map[string]any{"documents": map[string]any{"config": map[string]any{"payload": map[string]any{
			"engine":     map[string]any{"family": "llama-cpp", "backend": "cuda"},
			"model":      map[string]any{"local_path": "/tmp/Qwen3-0.6B-Q8_0.gguf"},
			"conditions": map[string]any{"context_size": 4096},
		}}}},
		summaryDoc: map[string]any{
			"selection":       map[string]any{"bundle": "zh-core", "bundle_version": "3.1.0"},
			"performance":     map[string]any{"decode_tokens_per_second": 40.0, "output_tokens_per_second": 35.5},
			"quality_summary": map[string]any{"passed": 5, "total": 10},
		},
	})
	res, err := SubmitRunDir(context.Background(), run, ProjectOptions{}, true, nil)
	if err != nil {
		t.Fatalf("SubmitRunDir summary: %v", err)
	}
	sub := res.Submission
	if *sub.DecodeTPS != 40 || *sub.OutputTPS != 35.5 || *sub.ContextSize != 4096 ||
		sub.LatencyP50Ms != nil || sub.LatencyP95Ms != nil || sub.PeakGPUMemBytes != nil {
		t.Fatalf("unexpected summary fallback metrics: %+v", sub)
	}
}

func TestReduceFallbackMemoryPeaksAndLatency(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	lines := `{"metric_name":"service_rss","phase":"formal","source":"psutil","clock_id":"c","value":1048576}
{"metric_name":"service_gpu_memory","phase":"formal","source":"nvidia-smi:query-compute-apps:used_memory","clock_id":"c","value":2097152}
{"metric_name":"service_gpu_memory","phase":"formal","source":"nvidia-smi:query-compute-apps:used_memory","clock_id":"c","value":3145728}
{"metric_name":"service_gpu_memory","phase":"residual","source":"nvidia-smi:query-compute-apps:used_memory","clock_id":"c","value":9437184}
`
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	rss, gpu := reduceFallbackMemoryPeaks(path)
	if rss == nil || *rss != 1048576 || gpu == nil || *gpu != 3145728 {
		t.Fatalf("rss=%v gpu=%v", rss, gpu)
	}
	if err := os.WriteFile(path, []byte(`{"metric_name":"service_rss","phase":"formal","source":"psutil","clock_id":"c","value":1048576}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rss, gpu = reduceFallbackMemoryPeaks(path); rss == nil || gpu != nil {
		t.Fatalf("no GPU rows: rss=%v gpu=%v", rss, gpu)
	}

	var reqs []reducedRequest
	for i := int64(1); i <= 20; i++ {
		send, term := int64(0), i*1_000_000
		reqs = append(reqs, reducedRequest{ExecutionState: "completed", Terminal: &reducedTerminal{TSendNS: &send, TTerminalNS: &term}})
	}
	p50, p95 := reduceFallbackLatency(reqs)
	if p50 == nil || *p50 != 10 || p95 == nil || *p95 != 19 {
		t.Fatalf("p50=%v p95=%v", p50, p95)
	}
	if p50, p95 = reduceFallbackLatency(reqs[:3]); p50 == nil || *p50 != 2 || p95 != nil {
		t.Fatalf("short sample: p50=%v p95=%v", p50, p95)
	}
}
