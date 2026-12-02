package core

import (
	"encoding/json"
	"testing"
)

func TestParseStarterRecommendationPreservesBenchmarkAndArgs(t *testing.T) {
	snapshot := json.RawMessage(`{
		"starter_recommendation": {
			"definition": "starter-recommendation.v1",
			"status": "recommended",
			"engine": "llama-cpp",
			"backend": "cuda",
			"model_id": "model-qwen3-8b-q4km",
			"model_title": "Qwen3-8B-Q4_K_M (GGUF)",
			"model_format": "gguf",
			"fit_level": "fits",
			"tier": "best",
			"recommended_context": 16384,
			"estimated_download_bytes": 5027783488,
			"estimated_ram_bytes": 10737418240,
			"recommended_args": ["-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0", "--no-mmap"],
			"benchmark": {
				"suite": "zh-core",
				"passed": 98,
				"total": 120,
				"pass_rate": 0.817,
				"speed_tps": 48.44,
				"speed_metric": "decode_tps",
				"peak_mem_bytes": 6012954214,
				"hardware_label": "RTX 4060 8GB"
			},
			"reason": "benchmark_hardware_fit",
			"alternatives": [
				{
					"engine": "ninfer",
					"backend": "cuda",
					"model_id": "model-qwen3.5-4b-ninfer",
					"model_title": "Qwen3.5-4B-MTP (NInfer)",
					"model_format": "ninfer",
					"fit_level": "fits",
					"tier": "lightweight",
					"recommended_context": 8192,
					"estimated_download_bytes": 3641012992,
					"estimated_ram_bytes": 8589934592,
					"recommended_args": ["--kv-dtype", "int8", "--spec", "mtp"],
					"benchmark": {
						"suite": "zh-core",
						"passed": 94,
						"total": 120,
						"pass_rate": 0.783,
						"speed_tps": 131.6,
						"speed_metric": "decode_tps"
					}
				}
			]
		}
	}`)

	rec, ok := ParseStarterRecommendation(snapshot)
	if !ok {
		t.Fatal("expected ParseStarterRecommendation to succeed")
	}
	if rec.Benchmark == nil || rec.Benchmark.Passed != 98 || rec.Benchmark.Total != 120 || rec.Benchmark.SpeedMetric != "decode_tps" {
		t.Fatalf("unexpected primary benchmark: %+v", rec.Benchmark)
	}
	if len(rec.RecommendedArgs) != 7 || rec.RecommendedArgs[0] != "-fa" {
		t.Fatalf("unexpected recommended_args: %+v", rec.RecommendedArgs)
	}
	if len(rec.Alternatives) != 1 || rec.Alternatives[0].Engine != "ninfer" || rec.Alternatives[0].Benchmark == nil || rec.Alternatives[0].Benchmark.SpeedTPS != 131.6 {
		t.Fatalf("unexpected alternatives: %+v", rec.Alternatives)
	}
}

func TestCatalogIncludesBenchmarkedModelsAndNInferCompatibility(t *testing.T) {
	wantIDs := []string{
		"model-qwen3.6-35b-a3b-mlx-8bit",
		"model-qwen3.8-27b-mlx-4bit",
		"model-qwen3.6-35b-a3b-mlx-4bit",
		"model-qwen3-next-80b-a3b-mlx-4bit",
		"model-gpt-oss-20b-mxfp4-q8",
		"model-qwen3.5-9b-mlx-4bit",
		"model-bonsai-2.5-27b-ptq1-ninfer",
		"model-qwen3.5-9b-ninfer",
		"model-qwen3.5-4b-ninfer",
		"model-glm-5.3-flash-152e-iq2xxs",
		"model-qwen3-8b-q4km",
		"model-qwen3.5-9b-ud-q4kxl",
		"model-lfm2-8b-a1b-ud-q4kxl",
		"model-lfm2-8b-a1b-q4km",
		"model-gemma4-26b-a4b-ud-q4km",
		"model-qwen3.6-35b-a3b-ud-q4kxl",
		"model-qwen3-1.7b-q4km",
	}
	for _, id := range wantIDs {
		if _, ok := CatalogEntryByID(id); !ok {
			t.Errorf("missing catalog model %q", id)
		}
	}
	if !CompatibleStandaloneEngine(ModelAsset{Format: "ninfer"}, EngineAsset{Family: "ninfer"}) {
		t.Fatal("expected ninfer engine to accept ninfer model format")
	}
	if CompatibleStandaloneEngine(ModelAsset{Format: "gguf"}, EngineAsset{Family: "ninfer"}) {
		t.Fatal("expected ninfer engine to reject gguf model format")
	}
	if !CompatibleStandaloneEngine(ModelAsset{Format: "directory"}, EngineAsset{Family: "vllm"}) {
		t.Fatal("expected vllm engine to accept directory model format")
	}

	staticRec := StaticFallbackStarterRecommendation()
	if staticRec.Backend != "cpu" || staticRec.Benchmark == nil || staticRec.Benchmark.Passed != 56 || staticRec.Benchmark.SpeedTPS != 33.2 {
		t.Fatalf("expected CPU static fallback to use measured CPU 0.6B benchmark, got %+v", staticRec.Benchmark)
	}
	if len(staticRec.Alternatives) == 0 || staticRec.Alternatives[0].Benchmark != nil {
		t.Fatalf("expected CPU static fallback 4B alternative to omit GPU benchmark, got %+v", staticRec.Alternatives)
	}
}
