package core

import "inferyard/studio/internal/l10n"

func catalogModelEntries() []CatalogEntry {
	base := []CatalogEntry{
		{
			ID: "model-bonsai-2.5-27b-ptq1", Kind: CatalogModel, Title: l10n.TR("core.catalog.model.bonsai_2_5_27b_ptq1.title"),
			Family: "llama-cpp", Publisher: "PrismML", Architecture: "Ternary-Bonsai", Parameters: "27B", Quantization: "PTQ1_0",
			RecommendedContext: 16384, MinRAMBytes: 17179869184,
			Summary:     l10n.TR("core.catalog.model.bonsai_2_5_27b_ptq1.summary"),
			URL:         "https://huggingface.co/prism-ml/Ternary-Bonsai-2.5-27B-GGUF/blob/28a7093cc25bc151cc2b284c5570f12ce343fdcf/Ternary-Bonsai-2.5-27B-PTQ1_0.gguf",
			MirrorLabel: "ModelScope", MirrorURL: "https://modelscope.cn/prism-ml/Ternary-Bonsai-2.5-27B-GGUF/blob/7d514b3e5efec2964456e23ddf012cc209b71ca8/Ternary-Bonsai-2.5-27B-PTQ1_0.gguf",
			Bytes: 5993834848, SHA256: "929560ec9d37cf3cadd4b00cc87b51c570082a628dd830b4692dc0b2ed18dbbe",
			Revision: "28a7093cc25bc151cc2b284c5570f12ce343fdcf", Platform: "any",
		},
		{
			ID: "model-bonsai-2.5-27b-pq2", Kind: CatalogModel, Title: l10n.TR("core.catalog.model.bonsai_2_5_27b_pq2.title"),
			Family: "llama-cpp", Publisher: "PrismML", Architecture: "Ternary-Bonsai", Parameters: "27B", Quantization: "PQ2_0",
			RecommendedContext: 8192, MinRAMBytes: 25769803776,
			Summary:     l10n.TR("core.catalog.model.bonsai_2_5_27b_pq2.summary"),
			URL:         "https://huggingface.co/prism-ml/Ternary-Bonsai-2.5-27B-GGUF/blob/28a7093cc25bc151cc2b284c5570f12ce343fdcf/Ternary-Bonsai-2.5-27B-PQ2_0.gguf",
			MirrorLabel: "ModelScope", MirrorURL: "https://modelscope.cn/prism-ml/Ternary-Bonsai-2.5-27B-GGUF/blob/7d514b3e5efec2964456e23ddf012cc209b71ca8/Ternary-Bonsai-2.5-27B-PQ2_0.gguf",
			Bytes: 7253354848, SHA256: "103a11c94324029d8bae3f8152f30bba414730064cfb77438f8589db72e1aa85",
			Revision: "28a7093cc25bc151cc2b284c5570f12ce343fdcf", Platform: "any",
		},
		{
			ID: "model-qwen3-0.6b-q8", Kind: CatalogModel, Title: l10n.TR("core.catalog.model.qwen3_0_6b_q8.title"),
			Family: "llama-cpp", Publisher: "Qwen", Architecture: "Qwen3", Parameters: "0.6B", Quantization: "Q8_0",
			RecommendedContext: 8192, MinRAMBytes: 2147483648,
			Summary:     l10n.TR("core.catalog.model.qwen3_0_6b_q8.summary"),
			URL:         "https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/blob/23749fefcc72300e3a2ad315e1317431b06b590a/Qwen3-0.6B-Q8_0.gguf",
			MirrorLabel: "ModelScope", MirrorURL: "https://modelscope.cn/Qwen/Qwen3-0.6B-GGUF/blob/6abe20cd0aed577f4d0b267935868ecae190aee9/Qwen3-0.6B-Q8_0.gguf",
			Bytes: 639446688, SHA256: "9465e63a22add5354d9bb4b99e90117043c7124007664907259bd16d043bb031",
			Revision: "23749fefcc72300e3a2ad315e1317431b06b590a", Platform: "any",
		},
		{
			ID: "model-smollm2-135m", Kind: CatalogModel, Title: l10n.TR("core.catalog.model.smollm2_135m.title"),
			Family: "llama-cpp", Publisher: "Unsloth", Architecture: "SmolLM2", Parameters: "135M", Quantization: "Q4_K_M",
			RecommendedContext: 4096, MinRAMBytes: 1073741824,
			Summary:     l10n.TR("core.catalog.model.smollm2_135m.summary"),
			URL:         "https://huggingface.co/unsloth/SmolLM2-135M-Instruct-GGUF/blob/9e6855bc4be717fca1ef21360a1db4b29d5c559a/SmolLM2-135M-Instruct-Q4_K_M.gguf",
			MirrorLabel: "ModelScope", MirrorURL: "https://modelscope.cn/unsloth/SmolLM2-135M-Instruct-GGUF/blob/ab7503b32520dd6196451f996a8a9f8b42b7fb38/SmolLM2-135M-Instruct-Q4_K_M.gguf",
			Bytes: 105454144, SHA256: "ed5fa30c487b282ec156c29062f1222e5c20875a944ac98289dbd242e947f747",
			Revision: "9e6855bc4be717fca1ef21360a1db4b29d5c559a", Platform: "any",
		},
		{
			ID: "model-qwen3-4b-q4km", Kind: CatalogModel, Title: l10n.TR("core.catalog.model.qwen3_4b_q4km.title"),
			Family: "llama-cpp", Publisher: "Qwen", Architecture: "Qwen3", Parameters: "4B", Quantization: "Q4_K_M",
			RecommendedContext: 8192, MinRAMBytes: 6442450944,
			Summary:     l10n.TR("core.catalog.model.qwen3_4b_q4km.summary"),
			URL:         "https://huggingface.co/Qwen/Qwen3-4B-GGUF/blob/bc640142c66e1fdd12af0bd68f40445458f3869b/Qwen3-4B-Q4_K_M.gguf",
			MirrorLabel: "ModelScope", MirrorURL: "https://modelscope.cn/Qwen/Qwen3-4B-GGUF/blob/8cca206c792af04f8d452368bd30b43ec18007f1/Qwen3-4B-Q4_K_M.gguf",
			Bytes: 2497280256, SHA256: "7485fe6f11af29433bc51cab58009521f205840f5b4ae3a32fa7f92e8534fdf5",
			Revision: "bc640142c66e1fdd12af0bd68f40445458f3869b", Platform: "any",
		},
		{
			ID: "model-qwen3-0.6b-mlx", Kind: CatalogModel, Format: "directory", Title: l10n.TR("core.catalog.model.qwen3_0_6b_mlx.title"),
			Family: "mlx-lm", Publisher: "mlx-community", Architecture: "Qwen3", Parameters: "0.6B", Quantization: "4-bit",
			RecommendedContext: 8192, MinRAMBytes: 2147483648,
			Summary:  l10n.TR("core.catalog.model.qwen3_0_6b_mlx.summary"),
			URL:      "https://huggingface.co/mlx-community/Qwen3-0.6B-4bit/tree/73e3e38d981303bc594367cd910ea6eb48349da8",
			Revision: "73e3e38d981303bc594367cd910ea6eb48349da8", Platform: "darwin/arm64",
			Note: l10n.TR("core.catalog.model.qwen3_0_6b_mlx.note"),
		},
	}
	return append(append(base, catalogBenchmarkModelEntries()...), catalogStrataPackModelEntries()...)
}

func catalogStrataPackModelEntries() []CatalogEntry {
	const polyRepo = "https://github.com/simplexai-labs/PolyStrata"
	return []CatalogEntry{
		{
			ID: "polystrata-qwen38-coder-iq1-m", Kind: CatalogModel, Format: "strata_pack",
			Title: l10n.TR("core.catalog.model.polystrata_qwen38_coder_iq1_m.title"),
			Family: "polystrata", Publisher: "PolyStrata", Architecture: "Qwen3.8-MoE", Parameters: "Flash-Next", Quantization: "IQ1_M",
			RecommendedContext: 32768, MinRAMBytes: 34359738368,
			HomepageURL:      polyRepo,
			Summary:          l10n.TR("core.catalog.model.polystrata_qwen38_coder_iq1_m.summary"),
			Bytes:            58400000000,
			Platform:         "any",
			PolystrataFamily: "coder",
			PolystrataModel:  "IQ1_M",
		},
		{
			ID: "polystrata-qwen38-q2-0", Kind: CatalogModel, Format: "strata_pack",
			Title: l10n.TR("core.catalog.model.polystrata_qwen38_q2_0.title"),
			Family: "polystrata", Publisher: "PolyStrata", Architecture: "Qwen3.8-MoE", Parameters: "Flash-Next", Quantization: "Q2_0",
			RecommendedContext: 32768, MinRAMBytes: 51539607552,
			HomepageURL:      polyRepo,
			Summary:          l10n.TR("core.catalog.model.polystrata_qwen38_q2_0.summary"),
			Bytes:            66400000000,
			Platform:         "any",
			PolystrataFamily: "qwen",
			PolystrataModel:  "Q2_0",
		},
		{
			ID: "polystrata-qwen38-iq3-xxs", Kind: CatalogModel, Format: "strata_pack",
			Title: l10n.TR("core.catalog.model.polystrata_qwen38_iq3_xxs.title"),
			Family: "polystrata", Publisher: "PolyStrata", Architecture: "Qwen3.8-MoE", Parameters: "Flash-Next", Quantization: "IQ3_XXS",
			RecommendedContext: 32768, MinRAMBytes: 64424509440,
			HomepageURL:      polyRepo,
			Summary:          l10n.TR("core.catalog.model.polystrata_qwen38_iq3_xxs.summary"),
			Bytes:            75800000000,
			Platform:         "any",
			PolystrataFamily: "qwen",
			PolystrataModel:  "IQ3_XXS",
		},
		{
			ID: "polystrata-qwen38-iq3-s", Kind: CatalogModel, Format: "strata_pack",
			Title: l10n.TR("core.catalog.model.polystrata_qwen38_iq3_s.title"),
			Family: "polystrata", Publisher: "PolyStrata", Architecture: "Qwen3.8-MoE", Parameters: "Flash-Next", Quantization: "IQ3_S",
			RecommendedContext: 32768, MinRAMBytes: 66571993088,
			HomepageURL:      polyRepo,
			Summary:          l10n.TR("core.catalog.model.polystrata_qwen38_iq3_s.summary"),
			Bytes:            83600000000,
			Platform:         "any",
			PolystrataFamily: "qwen",
			PolystrataModel:  "IQ3_S",
		},
	}
}
