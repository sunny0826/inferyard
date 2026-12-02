//go:build ui_debug && !release

package pages

import "inferyard/studio/internal/core"

func previewLibraryModelCardsScene(s *viewState) {
	s.selected = "library"
	s.libraryTab = libraryTabModels
	modelsRoot := emptyText(s.settings.Effective.ModelsRoot)
	if modelsRoot == "" {
		modelsRoot = "/preview/models"
	}
	qwen4bDir := modelsRoot + "/qwen3-4b-q4km"
	qwen4bPath := qwen4bDir + "/Qwen3-4B-Q4_K_M.gguf"
	bonsaiPath := modelsRoot + "/Ternary-Bonsai-2.5-27B-PTQ1_0.gguf"
	mlxPath := modelsRoot + "/Qwen3-0.6B-4bit"
	customPath := modelsRoot + "/Custom-Local-Llama-8B-Q5_K_M.gguf"
	qwen06Path := modelsRoot + "/Qwen3-0.6B-Q8_0.gguf"
	offlinePath := "/Volumes/ExternalSSD/models/DeepSeek-R1-Distill-32B-Q4_K_M.gguf"

	s.registry.Models = []core.ModelAsset{
		{
			Name:          "Qwen3-4B-Q4_K_M.gguf",
			Format:        "gguf",
			Architecture:  "qwen3",
			ContextLength: previewValue(int64(40960)),
			SizeBytes:     previewValue(int64(2497280256)),
			Available:     true,
			Path:          qwen4bPath,
			Deletable:     true,
		},
		{
			Name:          "Ternary-Bonsai-2.5-27B-PTQ1_0.gguf",
			Format:        "gguf",
			Architecture:  "bonsai",
			ContextLength: previewValue(int64(32768)),
			SizeBytes:     previewValue(int64(5993834848)),
			Available:     true,
			Path:          bonsaiPath,
			Deletable:     true,
		},
		{
			Name:          "Qwen3-0.6B-4bit",
			Format:        "directory",
			Architecture:  "qwen3",
			ContextLength: previewValue(int64(40960)),
			SizeBytes:     previewValue(int64(420000000)),
			Available:     true,
			Path:          mlxPath,
			Deletable:     true,
		},
		{
			Name:          "Custom-Local-Llama-8B-Q5_K_M.gguf",
			Format:        "gguf",
			Architecture:  "llama",
			ContextLength: previewValue(int64(8192)),
			SizeBytes:     previewValue(int64(6150000000)),
			Available:     true,
			Path:          customPath,
			Deletable:     true,
		},
		{
			Name:          "Qwen3-0.6B-Q8_0.gguf",
			Format:        "gguf",
			Architecture:  "qwen3",
			ContextLength: previewValue(int64(40960)),
			SizeBytes:     previewValue(int64(639446688)),
			Available:     true,
			Path:          qwen06Path,
			Deletable:     true,
		},
		{
			Name:          "DeepSeek-R1-Distill-32B-Q4_K_M.gguf",
			Format:        "gguf",
			Architecture:  "qwen2",
			ContextLength: previewValue(int64(32768)),
			SizeBytes:     previewValue(int64(19 << 30)),
			Available:     false,
			Reason:        "path_missing",
			Path:          offlinePath,
			Deletable:     false,
		},
	}
	s.registry.TotalModelBytes = 2497280256 + 5993834848 + 420000000 + 6150000000 + 639446688 + (19 << 30)
	s.model = "Qwen3-4B-Q4_K_M.gguf"

	if s.modelEvidence == nil {
		s.modelEvidence = map[string]core.ModelEvidenceSummary{}
	}
	s.modelEvidence[core.NormalizeModelEvidenceKey("Qwen3-4B-Q4_K_M.gguf")] = core.ModelEvidenceSummary{
		Best: &core.EngineSpeedRecord{Engine: "llama-cpp", TokensPerSecond: 68.4, ReportRef: "preview-report"},
		ByEngine: []core.EngineSpeedRecord{
			{Engine: "llama-cpp", TokensPerSecond: 68.4, ReportRef: "preview-report"},
			{Engine: "lmstudio", TokensPerSecond: 61.2, ReportRef: "preview-report"},
		},
	}
	s.modelEvidence[core.NormalizeModelEvidenceKey("Ternary-Bonsai-2.5-27B-PTQ1_0.gguf")] = core.ModelEvidenceSummary{
		Best: &core.EngineSpeedRecord{Engine: "llama-cpp", TokensPerSecond: 34.8, ReportRef: "preview-report"},
		ByEngine: []core.EngineSpeedRecord{
			{Engine: "llama-cpp", TokensPerSecond: 34.8, ReportRef: "preview-report"},
		},
	}

	qwenEntry, _ := core.CatalogEntryByID("model-qwen3-4b-q4km")
	smolEntry, _ := core.CatalogEntryByID("model-smollm2-135m")
	s.downloads = []core.DownloadTask{
		{
			TaskId:          "preview-dl-qwen4b-done",
			Kind:            "model",
			State:           "done",
			SourceUrl:       qwenEntry.MirrorURL,
			OutName:         "qwen3-4b-q4km",
			OutDir:          qwen4bDir,
			FileName:        previewValue("Qwen3-4B-Q4_K_M.gguf"),
			DownloadedBytes: qwenEntry.Bytes,
			TotalBytes:      previewValue(qwenEntry.Bytes),
		},
		{
			TaskId:          "preview-dl-smollm2-active",
			Kind:            "model",
			State:           "downloading",
			SourceUrl:       smolEntry.MirrorURL,
			OutName:         "smollm2-135m",
			OutDir:          modelsRoot + "/smollm2-135m",
			FileName:        previewValue("SmolLM2-135M-Instruct-Q4_K_M.gguf"),
			DownloadedBytes: smolEntry.Bytes / 2,
			TotalBytes:      previewValue(smolEntry.Bytes),
			BytesPerSecond:  previewValue(float64(18 << 20)),
		},
	}
}
