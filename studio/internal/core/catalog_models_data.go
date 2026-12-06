package core

import (
	"inferyard/studio/internal/l10n"
	"strings"
)

type catalogModelSpec struct {
	id, format, family, pub, arch, params, quant string
	ctx, minRAM, bytes                           int64
	repo, rev, msRev, file, sha, platform, note  string
	psFamily, psModel                            string
}

var catalogModelKeyReplacer = strings.NewReplacer("-", "_", ".", "_")

func buildCatalogModel(m catalogModelSpec) CatalogEntry {
	l10nKey := catalogModelKeyReplacer.Replace(strings.TrimPrefix(m.id, "model-"))
	entry := CatalogEntry{
		ID: m.id, Kind: CatalogModel, Format: m.format,
		Title: l10n.TR("core.catalog.model." + l10nKey + ".title"),
		Family: m.family, Publisher: m.pub, Architecture: m.arch,
		Parameters: m.params, Quantization: m.quant,
		RecommendedContext: m.ctx, MinRAMBytes: m.minRAM,
		Summary:  l10n.TR("core.catalog.model." + l10nKey + ".summary"),
		Bytes:    m.bytes, SHA256: m.sha, Revision: m.rev, Platform: m.platform,
		PolystrataFamily: m.psFamily, PolystrataModel: m.psModel,
	}
	if m.note != "" {
		entry.Note = l10n.TR("core.catalog.model." + m.note + ".note")
	}
	if m.format == "strata_pack" {
		entry.Family, entry.Publisher, entry.Architecture, entry.Parameters = "polystrata", "PolyStrata", "Qwen3.8-MoE", "Flash-Next"
		entry.RecommendedContext, entry.HomepageURL, entry.Platform = 32768, "https://github.com/simplexai-labs/PolyStrata", "any"
		return entry
	}
	if entry.Platform == "" {
		entry.Platform = "any"
	}
	if m.repo != "" && m.rev != "" {
		if m.format == "directory" {
			entry.URL = "https://huggingface.co/" + m.repo + "/tree/" + m.rev
			if m.msRev != "" {
				entry.MirrorLabel = "ModelScope"
				entry.MirrorURL = "https://modelscope.cn/" + m.repo + "/tree/" + m.msRev
			}
		} else {
			entry.URL = "https://huggingface.co/" + m.repo + "/blob/" + m.rev + "/" + m.file
			if m.msRev != "" {
				entry.MirrorLabel = "ModelScope"
				entry.MirrorURL = "https://modelscope.cn/" + m.repo + "/blob/" + m.msRev + "/" + m.file
			}
		}
	}
	return entry
}

const giB = int64(1 << 30)

var catalogModelSpecs = []catalogModelSpec{
	// Base starter & ternary models
	{id: "model-bonsai-2.5-27b-ptq1", family: "llama-cpp", pub: "PrismML", arch: "Ternary-Bonsai", params: "27B", quant: "PTQ1_0", ctx: 16384, minRAM: 16 * giB,
		repo: "prism-ml/Ternary-Bonsai-2.5-27B-GGUF", rev: "28a7093cc25bc151cc2b284c5570f12ce343fdcf", msRev: "7d514b3e5efec2964456e23ddf012cc209b71ca8",
		file: "Ternary-Bonsai-2.5-27B-PTQ1_0.gguf", bytes: 5993834848, sha: "929560ec9d37cf3cadd4b00cc87b51c570082a628dd830b4692dc0b2ed18dbbe"},
	{id: "model-bonsai-2.5-27b-pq2", family: "llama-cpp", pub: "PrismML", arch: "Ternary-Bonsai", params: "27B", quant: "PQ2_0", ctx: 8192, minRAM: 24 * giB,
		repo: "prism-ml/Ternary-Bonsai-2.5-27B-GGUF", rev: "28a7093cc25bc151cc2b284c5570f12ce343fdcf", msRev: "7d514b3e5efec2964456e23ddf012cc209b71ca8",
		file: "Ternary-Bonsai-2.5-27B-PQ2_0.gguf", bytes: 7253354848, sha: "103a11c94324029d8bae3f8152f30bba414730064cfb77438f8589db72e1aa85"},
	{id: "model-qwen3-0.6b-q8", family: "llama-cpp", pub: "Qwen", arch: "Qwen3", params: "0.6B", quant: "Q8_0", ctx: 8192, minRAM: 2 * giB,
		repo: "Qwen/Qwen3-0.6B-GGUF", rev: "23749fefcc72300e3a2ad315e1317431b06b590a", msRev: "6abe20cd0aed577f4d0b267935868ecae190aee9",
		file: "Qwen3-0.6B-Q8_0.gguf", bytes: 639446688, sha: "9465e63a22add5354d9bb4b99e90117043c7124007664907259bd16d043bb031"},
	{id: "model-smollm2-135m", family: "llama-cpp", pub: "Unsloth", arch: "SmolLM2", params: "135M", quant: "Q4_K_M", ctx: 4096, minRAM: 1 * giB,
		repo: "unsloth/SmolLM2-135M-Instruct-GGUF", rev: "9e6855bc4be717fca1ef21360a1db4b29d5c559a", msRev: "ab7503b32520dd6196451f996a8a9f8b42b7fb38",
		file: "SmolLM2-135M-Instruct-Q4_K_M.gguf", bytes: 105454144, sha: "ed5fa30c487b282ec156c29062f1222e5c20875a944ac98289dbd242e947f747"},
	{id: "model-qwen3-4b-q4km", family: "llama-cpp", pub: "Qwen", arch: "Qwen3", params: "4B", quant: "Q4_K_M", ctx: 8192, minRAM: 6 * giB,
		repo: "Qwen/Qwen3-4B-GGUF", rev: "bc640142c66e1fdd12af0bd68f40445458f3869b", msRev: "8cca206c792af04f8d452368bd30b43ec18007f1",
		file: "Qwen3-4B-Q4_K_M.gguf", bytes: 2497280256, sha: "7485fe6f11af29433bc51cab58009521f205840f5b4ae3a32fa7f92e8534fdf5"},
	{id: "model-qwen3-0.6b-mlx", format: "directory", family: "mlx-lm", pub: "mlx-community", arch: "Qwen3", params: "0.6B", quant: "4-bit", ctx: 8192, minRAM: 2 * giB,
		repo: "mlx-community/Qwen3-0.6B-4bit", rev: "73e3e38d981303bc594367cd910ea6eb48349da8", platform: "darwin/arm64", note: "qwen3_0_6b_mlx"},

	// Benchmark directory & NInfer & GGUF models
	{id: "model-qwen3.6-35b-a3b-mlx-8bit", format: "directory", family: "mlx-lm", pub: "mlx-community", arch: "Qwen3.6-MoE", params: "35B-A3B", quant: "8-bit", ctx: 32768, minRAM: 52 * giB,
		repo: "mlx-community/Qwen3.6-35B-A3B-8bit", rev: "e06a74e6236a60c8367e1a3214e83d8b61b637b0", msRev: "e06a74e6236a60c8367e1a3214e83d8b61b637b0", platform: "darwin/arm64", note: "qwen3_0_6b_mlx"},
	{id: "model-qwen3.8-27b-mlx-4bit", format: "directory", family: "mlx-lm", pub: "mlx-community", arch: "Qwen3.8", params: "27B", quant: "4-bit", ctx: 8192, minRAM: 24 * giB,
		repo: "mlx-community/Qwen3.8-27B-4bit", rev: "b935172e4bb5dcd0543774a34748fb92422e3027", msRev: "3cd4c20ef4f52da286fd260c71a4118832fdc69b", platform: "darwin/arm64", note: "qwen3_0_6b_mlx"},
	{id: "model-qwen3.6-35b-a3b-mlx-4bit", format: "directory", family: "mlx-lm", pub: "mlx-community", arch: "Qwen3.6-MoE", params: "35B-A3B", quant: "4-bit", ctx: 8192, minRAM: 28 * giB,
		repo: "mlx-community/Qwen3.6-35B-A3B-4bit", rev: "38740b847e4cb78f352aba30aa41c76e08e6eb46", msRev: "b4212ebb5451871e7288cb15a9aab3a8f63c9146", platform: "darwin/arm64", note: "qwen3_0_6b_mlx"},
	{id: "model-qwen3-next-80b-a3b-mlx-4bit", format: "directory", family: "mlx-lm", pub: "mlx-community", arch: "Qwen3-Next-MoE", params: "80B-A3B", quant: "4-bit", ctx: 8192, minRAM: 58 * giB,
		repo: "mlx-community/Qwen3-Next-80B-A3B-Instruct-4bit", rev: "d8a069bfa8ae87d3d468412e1034acae19b5892b", msRev: "d8a069bfa8ae87d3d468412e1034acae19b5892b", platform: "darwin/arm64", note: "qwen3_0_6b_mlx"},
	{id: "model-gpt-oss-20b-mxfp4-q8", format: "directory", family: "vllm", pub: "mlx-community", arch: "GPT-OSS", params: "20B", quant: "MXFP4-Q8", ctx: 8192, minRAM: 24 * giB,
		repo: "mlx-community/gpt-oss-20b-MXFP4-Q8", rev: "773a7da77e569019bb0fd17a554b263738d669a3", msRev: "ec284fc15d404bdf608c5b59d893130a0c21515f", platform: "darwin/arm64", note: "vllm_metal_dir"},
	{id: "model-qwen3.5-9b-mlx-4bit", format: "directory", family: "mlx-lm", pub: "mlx-community", arch: "Qwen3.5", params: "9B", quant: "4-bit", ctx: 8192, minRAM: 8 * giB,
		repo: "mlx-community/Qwen3.5-9B-MLX-4bit", rev: "938d8919941c6e7efd3c7150eff7fe9d12afa631", msRev: "baae285ecfd82650ada26475c898f3d2aef4af72", platform: "darwin/arm64", note: "qwen3_0_6b_mlx"},
	{id: "model-bonsai-2.5-27b-ptq1-ninfer", format: "ninfer", family: "ninfer", pub: "WaveCut", arch: "Ternary-Bonsai", params: "27B", quant: "PTQ1_0", ctx: 8192, minRAM: 16 * giB,
		repo: "WaveCut/Ternary-Bonsai-2.5-27B-PTQ1_0-NInfer-v3", rev: "3b51a02412ebcd15879b821f8611bfbc5c634b66",
		file: "Ternary-Bonsai-2.5-27B-PTQ1_0-ninfer-v3.ninfer", bytes: 6625487872, sha: "76cc0056489a279d046b0395deaa6840ad4ca1757dfd509c915e84c2d64237ed", platform: "windows/amd64", note: "ninfer_container"},
	{id: "model-qwen3.5-9b-ninfer", format: "ninfer", family: "ninfer", pub: "ruwwww", arch: "Qwen3.5", params: "9B", quant: "Groupwise-INT", ctx: 8192, minRAM: 12 * giB,
		repo: "ruwwww/qwen3.5-9b-ninfer", rev: "b8578339ebcb415d7b29db13fb948b2be92afb19",
		file: "qwen3_5_9b.ninfer", bytes: 6514051328, sha: "5e823ea5b4df7c75c630cb5ff90017cf17769c68bbf9545640cf981af5ec7bd6", platform: "windows/amd64", note: "ninfer_container"},
	{id: "model-qwen3.5-4b-ninfer", format: "ninfer", family: "ninfer", pub: "v381654729", arch: "Qwen3.5", params: "4B", quant: "Groupwise-INT", ctx: 8192, minRAM: 8 * giB,
		repo: "v381654729/qwen3.5-4b-ninfer", rev: "743a5a6ccbb79cab6ccac0ea20420caa4c64f25e",
		file: "qwen3_5_4b.ninfer", bytes: 3641012992, sha: "480d63e61cbc8d5e1375daf9b766a1dab1cd0df7668fb388ea3a45f98d6372cb", platform: "windows/amd64", note: "ninfer_container"},
	{id: "model-qwen4-35b-a3b-q4km", family: "llama-cpp", pub: "ggml-org", arch: "Qwen4-MoE", params: "35B-A3B", quant: "Q4_K_M", ctx: 8192, minRAM: 44 * giB,
		repo: "ggml-org/Qwen4-35B-A3B-GGUF", rev: "139730111990ae9f6dee8c4660d15a3b7a127c95",
		file: "Qwen4-35B-A3B-Q4_K_M.gguf", bytes: 36007915136, sha: "064e8f1ca0dd253ca8e6ee0120824aec43c005163654e69f7f770bf640197dea", note: "qwen4_gguf"},
	{id: "model-qwen4-35b-a3b-ud-q6kxl", family: "llama-cpp", pub: "Unsloth", arch: "Qwen4-MoE", params: "35B-A3B", quant: "UD-Q6_K_XL", ctx: 8192, minRAM: 52 * giB,
		repo: "unsloth/Qwen4-35B-A3B-GGUF", rev: "85a51187d937d87d799be9a10fa30732ee31432c", msRev: "0cf55b45d14d0748b18b60b317acef3f8acf6091",
		file: "UD-Q6_K_XL/Qwen4-35B-A3B-UD-Q6_K_XL-00001-of-00002.gguf", bytes: 52211487008, sha: "a118df0d15e0aa29a5d436b2e3e5c457e89a6193ac5f5d5dae2c6b12ec1bafc4", note: "qwen4_gguf"},
	{id: "model-glm-5.3-flash-152e-iq2xxs", family: "llama-cpp", pub: "lapadatbogdan", arch: "GLM-5-MoE", params: "152E", quant: "IQ2_XXS", ctx: 8192, minRAM: 58 * giB,
		repo: "lapadatbogdan/GLM-5.3-Flash-Coder-RCO-152E-GGUF", rev: "22b67db7dc99aa82e45e32042f933181067bb6cf",
		file: "GLM-5.3-Flash-Coder-RCO-152E-IQ2_XXS.gguf", bytes: 47447306496, sha: "4fa2efdfde5565ca135753c4b34838e85b032e24af17ba12ccb8ba3dc4fce3f7"},
	{id: "model-qwen3-8b-q4km", family: "llama-cpp", pub: "Qwen", arch: "Qwen3", params: "8B", quant: "Q4_K_M", ctx: 8192, minRAM: 10 * giB,
		repo: "Qwen/Qwen3-8B-GGUF", rev: "7c41481f57cb95916b40956ab2f0b139b296d974", msRev: "c38f9307f3d23c914614557de83d66c0104f942c",
		file: "Qwen3-8B-Q4_K_M.gguf", bytes: 5027783488, sha: "d98cdcbd03e17ce47681435b5150e34c1417f50b5c0019dd560e4882c5745785"},
	{id: "model-qwen3.5-9b-ud-q4kxl", family: "llama-cpp", pub: "Unsloth", arch: "Qwen3.5", params: "9B", quant: "UD-Q4_K_XL", ctx: 8192, minRAM: 12 * giB,
		repo: "unsloth/Qwen3.5-9B-GGUF", rev: "3885219b6810b007914f3a7950a8d1b469d598a5", msRev: "ae90f0d1c1be2b9250b0ef68265615f6fe3c777b",
		file: "Qwen3.5-9B-UD-Q4_K_XL.gguf", bytes: 5966095584, sha: "6f5d30666c2d8ae16a306e616d95341dcf3cc46810df84d7e6f5a7d1e4c1b293"},
	{id: "model-lfm2-8b-a1b-ud-q4kxl", family: "llama-cpp", pub: "Unsloth", arch: "LFM2-MoE", params: "8B-A1B", quant: "UD-Q4_K_XL", ctx: 8192, minRAM: 10 * giB,
		repo: "unsloth/LFM2-8B-A1B-GGUF", rev: "01c1c9ba807324289806d69f5895e11aff6de784", msRev: "75b3a9dba806d44575141cf6ea66ca7acc3933ad",
		file: "LFM2-8B-A1B-UD-Q4_K_XL.gguf", bytes: 4743625792, sha: "3d802eb863d99a34c41b4f016faa2786d37dcff0bf15b626766d5be0fc20e14a"},
	{id: "model-lfm2-8b-a1b-q4km", family: "llama-cpp", pub: "Unsloth", arch: "LFM2-MoE", params: "8B-A1B", quant: "Q4_K_M", ctx: 4096, minRAM: 8 * giB,
		repo: "unsloth/LFM2-8B-A1B-GGUF", rev: "01c1c9ba807324289806d69f5895e11aff6de784", msRev: "75b3a9dba806d44575141cf6ea66ca7acc3933ad",
		file: "LFM2-8B-A1B-Q4_K_M.gguf", bytes: 5044780096, sha: "62ca7cc69465f60a0e9507bc67345bc0ea17656602226b4ad2c6fa71011415ed"},
	{id: "model-gemma4-26b-a4b-ud-q4km", family: "llama-cpp", pub: "Unsloth", arch: "Gemma4-MoE", params: "26B-A4B", quant: "UD-Q4_K_M", ctx: 4096, minRAM: 24 * giB,
		repo: "unsloth/gemma-4-26B-A4B-it-GGUF", rev: "c099eb48e663fd284577b04978a94ffccb261841", msRev: "be9a5cf3f885eea0a44addf7ec49ba82737c6292",
		file: "gemma-4-26B-A4B-it-UD-Q4_K_M.gguf", bytes: 16947541728, sha: "f2c28b3dc4776931ac6f879e11f203dec637ea0f14267a86ec8f6165f63f293f"},
	{id: "model-qwen3.6-35b-a3b-ud-q4kxl", family: "llama-cpp", pub: "Unsloth", arch: "Qwen3.6-MoE", params: "35B-A3B", quant: "UD-Q4_K_XL", ctx: 4096, minRAM: 34 * giB,
		repo: "unsloth/Qwen3.6-35B-A3B-GGUF", rev: "a483e9e6cbd595906af30beda3187c2663a1118c", msRev: "a2a9fd3585d658243e64acd133f247980392f82b",
		file: "Qwen3.6-35B-A3B-UD-Q4_K_XL.gguf", bytes: 22360456160, sha: "707a55a8a4397ecde44de0c499d3e68c1ad1d240d1da65826b4949d1043f4450"},
	{id: "model-qwen3-1.7b-q4km", family: "llama-cpp", pub: "Unsloth", arch: "Qwen3", params: "1.7B", quant: "Q4_K_M", ctx: 4096, minRAM: 3 * giB,
		repo: "unsloth/Qwen3-1.7B-GGUF", rev: "d7f544eead698dbd1f15126ef60b45a1e1933222", msRev: "1e3f49488e445e2148d2e065ea0612c320da65c3",
		file: "Qwen3-1.7B-Q4_K_M.gguf", bytes: 1107409472, sha: "b139949c5bd74937ad8ed8c8cf3d9ffb1e99c866c823204dc42c0d91fa181897"},

	// PolyStrata Packs
	{id: "polystrata-qwen38-coder-iq1-m", format: "strata_pack", quant: "IQ1_M", minRAM: 32 * giB, bytes: 58400000000, psFamily: "coder", psModel: "IQ1_M"},
	{id: "polystrata-qwen38-q2-0", format: "strata_pack", quant: "Q2_0", minRAM: 48 * giB, bytes: 66400000000, psFamily: "qwen", psModel: "Q2_0"},
	{id: "polystrata-qwen38-iq3-xxs", format: "strata_pack", quant: "IQ3_XXS", minRAM: 60 * giB, bytes: 75800000000, psFamily: "qwen", psModel: "IQ3_XXS"},
	{id: "polystrata-qwen38-iq3-s", format: "strata_pack", quant: "IQ3_S", minRAM: 62 * giB, bytes: 83600000000, psFamily: "qwen", psModel: "IQ3_S"},
}

func catalogModelEntries() []CatalogEntry {
	out := make([]CatalogEntry, len(catalogModelSpecs))
	for i, spec := range catalogModelSpecs {
		out[i] = buildCatalogModel(spec)
	}
	return out
}
