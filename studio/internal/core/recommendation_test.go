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
		"model-qwen4-35b-a3b-q4km",
		"model-qwen4-35b-a3b-ud-q6kxl",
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

func TestUpstreamLlamaB12973CatalogAndQwen4Compatibility(t *testing.T) {
	fam, ok := DefaultEngineCatalog().FamilyByID("llama-cpp")
	if !ok {
		t.Fatal("missing llama-cpp family in default engine catalog")
	}
	var b12973 *EngineRelease
	for i := range fam.Releases {
		if fam.Releases[i].ID == "llama-cpp-upstream-b12973" {
			b12973 = &fam.Releases[i]
			break
		}
	}
	if b12973 == nil || b12973.Distribution != "ggml-org" || b12973.Version != "b12973" || !b12973.Recommended {
		t.Fatalf("unexpected llama-cpp-upstream-b12973 release: %+v", b12973)
	}
	for _, wantBuild := range []struct {
		id       string
		platform string
		mode     EngineAcquireMode
	}{
		{"engine-upstream-b12973-macos-arm64", "darwin/arm64", EngineAcquireDirect},
		{"engine-upstream-b12973-macos-x64", "darwin/amd64", EngineAcquireManualArchive},
		{"engine-upstream-b12973-linux-x64", "linux/amd64", EngineAcquireDirect},
		{"engine-upstream-b12973-linux-cuda-x64", "linux/amd64", EngineAcquireDirect},
		{"engine-upstream-b12973-linux-arm64", "linux/arm64", EngineAcquireManualArchive},
		{"engine-upstream-b12973-win-x64", "windows/amd64", EngineAcquireManualArchive},
	} {
		found := false
		for _, b := range b12973.Builds {
			if b.ID == wantBuild.id && b.Platform == wantBuild.platform && b.AcquireMode == wantBuild.mode {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing expected b12973 build %+v", wantBuild)
		}
	}
	for _, manualID := range []string{"engine-upstream-b12973-macos-x64", "engine-upstream-b12973-win-x64"} {
		entry, ok := CatalogEntryByID(manualID)
		if !ok || entry.Downloadable() {
			t.Errorf("manual archive engine %s must not be marked direct-downloadable: %+v", manualID, entry)
		}
	}
	if got := CatalogEngineForPlatform("darwin", "arm64"); got != "engine-macos-arm64" {
		t.Fatalf("CatalogEngineForPlatform(darwin/arm64) = %q, want engine-macos-arm64", got)
	}

	qwen4Q4 := ModelAsset{Name: "Qwen4 35B A3B", Path: "/models/qwen4-35b-a3b-q4km/Qwen4-35B-A3B-Q4_K_M.gguf", Format: "gguf", Architecture: "qwen4exp", Available: true}
	qwen4Q6 := ModelAsset{Name: "Qwen4-35B-A3B", Path: "/models/qwen4-35b-a3b-ud-q6kxl/Qwen4-35B-A3B-UD-Q6_K_XL-00001-of-00002.gguf", Format: "gguf", Architecture: "qwen4exp", Available: true}
	qwen4Renamed := ModelAsset{Name: "assistant.gguf", Path: "/Users/me/Models/assistant.gguf", Format: "gguf", Architecture: "qwen4exp", Available: true}
	qwen38Strata := ModelAsset{Name: "Qwen3.8-Flash-Next GSQ-RCO", Path: "/models/polystrata-data/models/Q2_0/Qwen3.8-Flash-Next-GSQ-RCO-Q2_0-00001-of-00002.gguf", Format: "strata_pack", Architecture: "qwen4exp", Available: true}
	if !IsQwen4GGUF(qwen4Q4) || !IsQwen4GGUF(qwen4Q6) || !IsQwen4GGUF(qwen4Renamed) {
		t.Fatal("expected Qwen4 GGUF assets (including renamed GGUFs with qwen4exp metadata) to be detected by IsQwen4GGUF")
	}
	if IsQwen4GGUF(qwen38Strata) {
		t.Fatal("PolyStrata Qwen3.8 strata_pack must not be misclassified as Qwen4 GGUF")
	}
	enriched := EngineWithVerifiedVersion(
		EngineAsset{Name: "custom · llama-server", Family: "llama-cpp", Path: "/usr/local/bin/llama-server"},
		EngineEligibility{State: EngineCheckEligible, Release: "b12973-59b716523"},
	)
	if !CompatibleStandaloneEngine(qwen4Renamed, enriched) {
		t.Fatalf("expected EngineWithVerifiedVersion b12973 to be compatible with renamed Qwen4 GGUF: %+v", enriched)
	}
	if CompatibleStandaloneEngine(qwen4Renamed, EngineAsset{Name: "llama-cpp-prism-b12232", Family: "llama-cpp", Version: "prism-b12232-f702476"}) {
		t.Fatal("expected renamed Qwen4 GGUF to reject PrismML b12232")
	}

	okEngines := []EngineAsset{
		{Name: "llama-cpp-upstream-b12973 · llama-server", Family: "llama-cpp", Version: "b12973", Distribution: "ggml-org"},
		{Name: "llama-server", Family: "llama-cpp", Version: "version: 1.1.0-dev (build 12973, commit 59b716523)"},
		{Name: "llama-server", Family: "llama-cpp", Path: "/engines/llama-cpp-upstream-b12969/llama-server"},
		{Name: "llama-server", Family: "llama-cpp", Version: "v1.2.0", Distribution: "ggml-org"},
	}
	for _, eng := range okEngines {
		if !CompatibleStandaloneEngine(qwen4Q4, eng) {
			t.Errorf("expected Qwen4 GGUF to accept engine %+v", eng)
		}
	}

	rejectEngines := []EngineAsset{
		{Name: "llama-cpp-prism-b12232-f702476 · llama-server", Family: "llama-cpp", Version: "prism-b12232-f702476", Distribution: "PrismML"},
		{Name: "llama-server · b11146", Family: "llama-cpp", Version: "b11146", Distribution: "ggml-org"},
		{Name: "llama-cpp-upstream-1.1.0", Family: "llama-cpp", Path: "/engines/llama-cpp-upstream-1.1.0/installation.json"},
		{Name: "llama-server", Family: "llama-cpp", Version: "v1.0.0", Distribution: "ggml-org"},
		{Name: "PolyStrata · v0.2.20-poly.9", Family: "polystrata", Version: "0.2.20-poly.9"},
		{Name: "mlx-lm · 0.32.2", Family: "mlx-lm", Version: "0.32.2"},
		{Name: "LM Studio", Family: "lmstudio", Version: "0.4.0"},
	}
	for _, eng := range rejectEngines {
		if CompatibleStandaloneEngine(qwen4Q4, eng) {
			t.Errorf("expected Qwen4 GGUF to reject incompatible engine %+v", eng)
		}
	}
}
