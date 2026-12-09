package core

import (
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeStudioReportFixture(t *testing.T, reportsRoot, reportID string, modTime time.Time, runs []map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"schema_version": 3, "kind": "studio-report.v1", "runs": runs})
	must(t, err)
	if _, err := inferyard.ParseStudioReport(raw); err != nil {
		t.Fatalf("invalid fixture %s: %v", reportID, err)
	}
	p := filepath.Join(reportsRoot, reportID, "studio.json")
	mustWriteFile(t, p, raw, 0o600)
	must(t, os.Chtimes(p, modTime, modTime))
}

func makeReportRunFixture(runID, model, binaryPath, adapter string, tps *float64) map[string]any {
	var tpsVal any
	var tpsReason any = "missing_tokens"
	if tps != nil {
		tpsVal, tpsReason = *tps, nil
	}
	return map[string]any{
		"source": map[string]any{"run_id": runID, "path": "/tmp/run/" + runID},
		"model":  model, "threads": 8, "diagnostic": false, "facets": map[string]any{"bundle_label": "zh-core"},
		"profile": map[string]any{
			"title":   model,
			"engine":  map[string]any{"binary_path": binaryPath, "adapter": adapter, "backend": "metal"},
			"machine": map[string]any{"cpu": "Apple M4", "logical_cpus": 10, "memory_total_bytes": 34359738368},
		},
		"summary": map[string]any{"completion_rate": map[string]any{"numerator": 1, "denominator": 1, "excluded": 0}, "stop_reason": "completed"},
		"dashboard": map[string]any{
			"quality":                         map[string]any{"numerator": 1, "denominator": 1, "excluded": 0, "complete": true, "reason": nil},
			"categories":                      []any{map[string]any{"id": "qa", "label": "QA", "rate": map[string]any{"numerator": 1, "denominator": 1, "excluded": 0}}},
			"latency":                         map[string]any{"sample_count": 1, "excluded": 0, "min": 500.0, "p50": 500.0, "p95": nil, "max": 500.0},
			"sampled_peak_rss_bytes":          1932735283.2,
			"sampled_peak_rss_reason":         nil,
			"sampled_minimum_available_bytes": 10093173145.6,
			"minimum_available_reason":        nil,
			"throughput": map[string]any{
				"requests_per_second": 1.0, "requests_per_second_reason": nil,
				"output_tokens_per_second": tpsVal, "output_tokens_per_second_reason": tpsReason,
				"goodput_per_second": 0.0, "goodput_per_second_reason": nil,
			},
			"output_block_intervals": map[string]any{
				"interval_count": 25, "request_count": 1, "min": 0.0, "p50": 100.0, "p95": 200.0, "p95_reason": nil, "max": 250.0, "reason": nil,
			},
		},
		"requests": []any{map[string]any{"case_id": "c1", "category_label": "QA", "state": "completed", "quality": "pass", "latency_ms": 500.0}},
	}
}

func TestModelBenchmarkEvidenceAggregation(t *testing.T) {
	ws := t.TempDir()
	svc := newCleanupSvc(t, t.TempDir(), ws)
	reportsRoot := filepath.Join(ws, "reports")

	t1 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	writeStudioReportFixture(t, reportsRoot, "report-old", t1, []map[string]any{
		makeReportRunFixture("run-old-llama", "Qwen3-30B-A3B-Q4_K_M.gguf", "/opt/llama-server", "prism_llama_server_v1", ptr(40.0)),
	})
	writeStudioReportFixture(t, reportsRoot, "report-new", t1.Add(24*time.Hour), []map[string]any{
		makeReportRunFixture("run-new-llama", "Qwen3-30B-A3B-Q4_K_M.gguf", "/opt/llama-server", "prism_llama_server_v1", ptr(52.5)),
		makeReportRunFixture("run-omlx", "Qwen3-30B-A3B-Q4_K_M", "/opt/venv/bin/omlx", "local_openai_v1", ptr(46.0)),
		makeReportRunFixture("run-mlx", "Qwen3-30B-A3B-Q4_K_M", "/opt/venv/bin/mlx_lm.server", "local_openai_v1", ptr(41.2)),
	})
	writeStudioReportFixture(t, reportsRoot, "report-missing", t1.Add(48*time.Hour), []map[string]any{
		makeReportRunFixture("run-missing-tps", "NoSpeed-7B.gguf", "/opt/llama-server", "prism_llama_server_v1", nil),
	})
	svc.recordRunExclusivity("run-new-llama", ExclusivityExclusive)
	svc.recordRunExclusivity("run-mlx", ExclusivityExternal)

	if got := NormalizeEvidenceEngineKey("oMLX"); got != "omlx" {
		t.Fatalf("NormalizeEvidenceEngineKey(oMLX) = %q, want omlx", got)
	}
	ev := svc.ModelBenchmarkEvidence()
	key := NormalizeModelEvidenceKey("Qwen3-30B-A3B-Q4_K_M.gguf")
	summary, ok := ev[key]
	if len(ev) != 1 || !ok || summary.Best == nil || summary.Best.Engine != "llama.cpp" || summary.Best.TokensPerSecond != 52.5 ||
		summary.Best.TTFTMs != nil || summary.Best.Exclusivity != ExclusivityExclusive ||
		len(summary.ByEngine) != 3 || summary.ByEngine[0].Engine != "llama.cpp" ||
		summary.ByEngine[1].Engine != "oMLX" || summary.ByEngine[1].TokensPerSecond != 46.0 ||
		summary.ByEngine[2].Engine != "mlx-lm" || summary.ByEngine[2].Exclusivity != ExclusivityExternal {
		t.Fatalf("unexpected evidence aggregation: %+v", ev)
	}
	if best, ok := svc.BestSpeedFor("Qwen3-30B-A3B-Q4_K_M.gguf", ""); !ok || best == nil || best.Engine != "llama.cpp" || best.TokensPerSecond != 52.5 {
		t.Fatalf("BestSpeedFor overall mismatch: ok=%v best=%+v", ok, best)
	}
	if omlxRec, ok := svc.BestSpeedFor("qwen3-30b-a3b-q4_k_m", "omlx"); !ok || omlxRec == nil || omlxRec.TokensPerSecond != 46.0 {
		t.Fatalf("BestSpeedFor omlx mismatch: ok=%v rec=%+v", ok, omlxRec)
	}
	if mlxRec, ok := svc.BestSpeedFor("qwen3-30b-a3b-q4_k_m", "mlx-lm"); !ok || mlxRec == nil || mlxRec.TokensPerSecond != 41.2 {
		t.Fatalf("BestSpeedFor mlx-lm mismatch: ok=%v rec=%+v", ok, mlxRec)
	}
	if _, ok := svc.BestSpeedFor("NoSpeed-7B.gguf", ""); ok {
		t.Fatal("expected missing throughput model to return ok=false")
	}
}
