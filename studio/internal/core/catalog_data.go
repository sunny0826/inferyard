package core

import "inferyard/studio/internal/l10n"

func catalogEntries() []CatalogEntry {
	return []CatalogEntry{
		{
			ID: "engine-macos-arm64", Kind: CatalogEngine, Title: "llama-server",
			Family: "llama-cpp", URL: catalogEngineBase + "llama-prism-b12232-f702476-bin-macos-arm64.tar.gz",
			Bytes: 13217281, SHA256: "d39332891793dfcaf690ed86a783bd3eda30c5a855c453c179a197236243e19d",
			Revision: "prism-b12232-f702476", Platform: "darwin/arm64",
		},
		{
			ID: "engine-macos-x64", Kind: CatalogEngine, Title: "llama-server",
			Family: "llama-cpp", URL: catalogEngineBase + "llama-prism-b12232-f702476-bin-macos-x64.tar.gz",
			Bytes: 12636129, SHA256: "cd690318a3cc0418f723ceb31d162307835433d028cac371aaebebf16a2d9a58",
			Revision: "prism-b12232-f702476", Platform: "darwin/amd64",
		},
		{
			ID: "engine-linux-x64", Kind: CatalogEngine, Title: "llama-server",
			Family: "llama-cpp", URL: catalogEngineBase + "llama-prism-b12232-f702476-bin-ubuntu-x64.tar.gz",
			Bytes: 19834002, SHA256: "c768a086d35baebcd836c68d4eeecf12c5221b6c6123aeed3c8d9b15e9dedbea",
			Revision: "prism-b12232-f702476", Platform: "linux/amd64",
		},
		{
			ID: "engine-linux-arm64", Kind: CatalogEngine, Title: "llama-server",
			Family: "llama-cpp", URL: catalogEngineBase + "llama-prism-b12232-f702476-bin-ubuntu-arm64.tar.gz",
			Bytes: 15091998, SHA256: "fd96b0a238c8efe51abfe1f27d025d83db80583761efa860c2ac3faab5f0b3de",
			Revision: "prism-b12232-f702476", Platform: "linux/arm64",
			Reason: l10n.TR("core.catalog.reason.linux_manual_engine"),
		},
		{
			ID: "engine-windows-x64", Kind: CatalogEngine, Title: "llama-server",
			Family: "llama-cpp", URL: catalogEngineWindowsBase + "llama-prism-b10743-adfffbe-bin-win-cpu-x64.zip",
			Bytes: 19441568, SHA256: "d0b3016c9cc4bc1385de68be034adee570277ba952dd94292ba3888b7f18cc44",
			Profile: "prism-b10743-adfffbe-win-cpu-x64", Revision: "prism-b10743-adfffbe", Platform: "windows/amd64",
		},
		{
			ID: "model-bonsai-2.5-27b-ptq1", Kind: CatalogModel, Title: l10n.TR("core.catalog.model.bonsai_2_5_27b_ptq1.title"),
			Family: "llama-cpp", URL: "https://huggingface.co/prism-ml/Ternary-Bonsai-2.5-27B-GGUF/blob/28a7093cc25bc151cc2b284c5570f12ce343fdcf/Ternary-Bonsai-2.5-27B-PTQ1_0.gguf",
			MirrorLabel: "ModelScope", MirrorURL: "https://modelscope.cn/prism-ml/Ternary-Bonsai-2.5-27B-GGUF/resolve/master/Ternary-Bonsai-2.5-27B-PTQ1_0.gguf",
			Bytes: 5993834848, SHA256: "929560ec9d37cf3cadd4b00cc87b51c570082a628dd830b4692dc0b2ed18dbbe",
			Revision: "28a7093cc25bc151cc2b284c5570f12ce343fdcf", Platform: "any",
		},
		{
			ID: "model-bonsai-2.5-27b-pq2", Kind: CatalogModel, Title: l10n.TR("core.catalog.model.bonsai_2_5_27b_pq2.title"),
			Family: "llama-cpp", URL: "https://huggingface.co/prism-ml/Ternary-Bonsai-2.5-27B-GGUF/blob/28a7093cc25bc151cc2b284c5570f12ce343fdcf/Ternary-Bonsai-2.5-27B-PQ2_0.gguf",
			MirrorLabel: "ModelScope", MirrorURL: "https://modelscope.cn/prism-ml/Ternary-Bonsai-2.5-27B-GGUF/resolve/master/Ternary-Bonsai-2.5-27B-PQ2_0.gguf",
			Bytes: 7253354848, SHA256: "103a11c94324029d8bae3f8152f30bba414730064cfb77438f8589db72e1aa85",
			Revision: "28a7093cc25bc151cc2b284c5570f12ce343fdcf", Platform: "any",
		},
		{
			ID: "model-qwen3-0.6b-q8", Kind: CatalogModel, Title: l10n.TR("core.catalog.model.qwen3_0_6b_q8.title"),
			Family: "llama-cpp", URL: "https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/blob/23749fefcc72300e3a2ad315e1317431b06b590a/Qwen3-0.6B-Q8_0.gguf",
			MirrorLabel: "ModelScope", MirrorURL: "https://modelscope.cn/Qwen/Qwen3-0.6B-GGUF/resolve/master/Qwen3-0.6B-Q8_0.gguf",
			Bytes: 639446688, SHA256: "9465e63a22add5354d9bb4b99e90117043c7124007664907259bd16d043bb031",
			Revision: "23749fefcc72300e3a2ad315e1317431b06b590a", Platform: "any",
		},
		{
			ID: "model-smollm2-135m", Kind: CatalogModel, Title: l10n.TR("core.catalog.model.smollm2_135m.title"),
			Family: "llama-cpp", URL: "https://huggingface.co/unsloth/SmolLM2-135M-Instruct-GGUF/blob/9e6855bc4be717fca1ef21360a1db4b29d5c559a/SmolLM2-135M-Instruct-Q4_K_M.gguf",
			MirrorLabel: "ModelScope", MirrorURL: "https://modelscope.cn/unsloth/SmolLM2-135M-Instruct-GGUF/resolve/master/SmolLM2-135M-Instruct-Q4_K_M.gguf",
			Bytes: 105454144, SHA256: "ed5fa30c487b282ec156c29062f1222e5c20875a944ac98289dbd242e947f747",
			Revision: "9e6855bc4be717fca1ef21360a1db4b29d5c559a", Platform: "any",
		},
		{
			ID: "model-qwen3-4b-q4km", Kind: CatalogModel, Title: l10n.TR("core.catalog.model.qwen3_4b_q4km.title"),
			Family: "llama-cpp", URL: "https://huggingface.co/Qwen/Qwen3-4B-GGUF/blob/bc640142c66e1fdd12af0bd68f40445458f3869b/Qwen3-4B-Q4_K_M.gguf",
			MirrorLabel: "ModelScope", MirrorURL: "https://modelscope.cn/Qwen/Qwen3-4B-GGUF/resolve/master/Qwen3-4B-Q4_K_M.gguf",
			Bytes: 2497280256, SHA256: "7485fe6f11af29433bc51cab58009521f205840f5b4ae3a32fa7f92e8534fdf5",
			Revision: "bc640142c66e1fdd12af0bd68f40445458f3869b", Platform: "any",
		},
		{
			ID: "engine-windows-cuda-x64", Kind: CatalogEngine, Title: "llama-server · CUDA 12.4",
			Family: "llama-cpp", URL: catalogEngineWindowsBase + "llama-prism-b10743-adfffbe-bin-win-cuda-12.4-x64.zip",
			Bytes: 257322810, SHA256: "1b849f713bee42fda258de83770cd422e8f48dd631ce370eb0641f6458c69d87",
			Profile:       "prism-b10743-adfffbe-win-cuda-12.4-x64",
			RuntimeURL:    catalogEngineWindowsBase + "cudart-llama-bin-win-cuda-12.4-x64.zip",
			RuntimeBytes:  391443627,
			RuntimeSHA256: "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6",
			Revision:      "prism-b10743-adfffbe", Platform: "windows/amd64",
			Note: l10n.TR("core.catalog.engine.win_cuda.note"),
		},
		{
			ID: "runtime-windows-cuda-cudart", Kind: CatalogEngine, Title: l10n.TR("core.catalog.runtime.win_cuda.title"),
			Family: "llama-cpp", URL: catalogEngineWindowsBase + "cudart-llama-bin-win-cuda-12.4-x64.zip",
			Bytes: 391443627, SHA256: "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6",
			Revision: "prism-b10743-adfffbe", Platform: "windows/amd64",
			Reason: l10n.TR("core.catalog.reason.cuda_runtime_prepare"),
		},
		{
			ID: "engine-mlx-lm", Kind: CatalogEngine, Title: "mlx-lm 0.32.2",
			Family: "mlx-lm", URL: "https://files.pythonhosted.org/packages/d1/4f/000eefdeb41388782b47e7f39904cf2d9e7e49a60df5e172097c358dba8e/mlx_lm-0.32.2-py3-none-any.whl",
			Bytes: 546040, SHA256: "5c0991248cfff5872503d74f466d2532dd8cb7fb3670cb9be7a06d7305dadc04",
			Revision: "0.32.2", Platform: "darwin/arm64",
			Reason: l10n.TR("core.catalog.reason.python_wheel_venv"),
		},
		{
			ID: "runtime-mlx", Kind: CatalogEngine, Title: "mlx 0.32.4",
			Family: "mlx-lm", URL: "https://files.pythonhosted.org/packages/6d/92/7a999dcf6460525a31e555905cdca2f835ec0d786c528e969e04cd00d158/mlx-0.32.4-cp312-cp312-macosx_15_0_arm64.whl",
			Bytes: 667599, SHA256: "f0604cb3015091f285c79c7b7dbfcabcfa9948248728c7bab6e0263513c3d3fe",
			Revision: "0.32.4", Platform: "darwin/arm64",
			Reason: l10n.TR("core.catalog.reason.python_wheel_venv"),
		},
		{
			ID: "engine-vllm", Kind: CatalogEngine, Title: "vllm 0.31.0 (CPU)",
			Family: "vllm", URL: "https://github.com/vllm-project/vllm/releases/download/v0.31.0/vllm-0.31.0%2Bcpu-cp312-cp312-macosx_11_0_arm64.whl",
			Bytes: 29500084, SHA256: "21378516a51ff15029f71168e827b94660e21b39484eb52277166f01ac7dd686",
			Revision: "v0.31.0", Platform: "darwin/arm64",
			Reason: l10n.TR("core.catalog.reason.python_wheel_venv"),
		},
		{
			ID: "engine-vllm-metal", Kind: CatalogEngine, Title: "vllm-metal 0.31.0",
			Family: "vllm", URL: "https://github.com/vllm-project/vllm-metal/releases/download/v0.31.0/vllm_metal-0.31.0-cp312-cp312-macosx_15_0_arm64.whl",
			Bytes: 4290205, SHA256: "e2ab31296f8c42d8b65c8d5f5490f160087d1070178444870a5672e44aaacf6e",
			Revision: "0.31.0", Platform: "darwin/arm64",
			Reason: l10n.TR("core.catalog.reason.python_wheel_venv"),
		},
		{
			ID: "engine-lmstudio", Kind: CatalogEngine, Title: "LM Studio",
			Family: "lmstudio", URL: "https://lmstudio.ai/download",
			Platform: "any",
			Reason:   l10n.TR("core.catalog.reason.lmstudio_manual"),
		},
		{
			ID: "engine-polystrata", Kind: CatalogEngine, Title: "PolyStrata v0.2.20-poly.5",
			Family: "polystrata", URL: polystrataDefaultSourceURL,
			Bytes: polystrataDefaultSourceBytes, SHA256: polystrataDefaultSourceSHA256,
			Revision: "v0.2.20-poly.5", Platform: "any",
			Reason: l10n.TR("core.catalog.reason.polystrata_managed"),
		},
		{
			ID: "model-qwen3-0.6b-mlx", Kind: CatalogModel, Format: "directory", Title: l10n.TR("core.catalog.model.qwen3_0_6b_mlx.title"),
			Family: "mlx-lm", URL: "https://huggingface.co/mlx-community/Qwen3-0.6B-4bit/tree/73e3e38d981303bc594367cd910ea6eb48349da8",
			Revision: "73e3e38d981303bc594367cd910ea6eb48349da8", Platform: "darwin/arm64",
			Note: l10n.TR("core.catalog.model.qwen3_0_6b_mlx.note"),
		},
	}
}
