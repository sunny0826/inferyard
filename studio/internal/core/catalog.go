package core

import (
	"inferyard/studio/internal/l10n"
	"runtime"
	"strings"
)

type CatalogKind string

const (
	CatalogEngine CatalogKind = "engine"
	CatalogModel  CatalogKind = "model"

	catalogEngineBase               = "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12232-f702476/"
	catalogEngineWindowsBase        = "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b10743-adfffbe/"
	catalogEngineUpstreamB12973Base = "https://github.com/ggml-org/llama.cpp/releases/download/b12973/"
	giB                             = int64(1 << 30)
)

type CatalogRuntimeArchive struct {
	URL    string
	Bytes  int64
	SHA256 string
}

type CatalogEntry struct {
	ID, Format, Title, Family, Publisher, Architecture, Parameters, Quantization string
	Kind                                                                         CatalogKind
	RecommendedContext, MinRAMBytes, Bytes, RuntimeBytes                         int64
	HomepageURL, Summary, URL, MirrorLabel, MirrorURL, SHA256, Profile           string
	RuntimeURL, RuntimeSHA256, Revision, Platform, PolystrataFamily              string
	PolystrataModel, Reason, Note                                                string
	RuntimeArchives                                                              []CatalogRuntimeArchive
}

func (e CatalogEntry) AllRuntimeArchives() []CatalogRuntimeArchive {
	if len(e.RuntimeArchives) > 0 {
		out := make([]CatalogRuntimeArchive, len(e.RuntimeArchives))
		copy(out, e.RuntimeArchives)
		return out
	}
	if e.RuntimeURL != "" {
		return []CatalogRuntimeArchive{{URL: e.RuntimeURL, Bytes: e.RuntimeBytes, SHA256: e.RuntimeSHA256}}
	}
	return nil
}

func (e CatalogEntry) Downloadable() bool {
	if e.Reason != "" {
		return false
	}
	switch e.Kind {
	case CatalogEngine:
		return isSupportedCatalogEngineArchive(e.URL) && validEngineSource(e.URL)
	case CatalogModel:
		if e.Format == "strata_pack" {
			return strings.TrimSpace(e.PolystrataFamily) != "" && strings.TrimSpace(e.PolystrataModel) != ""
		}
		return validSource(e.URL) || (e.Format == "directory" && validDirectorySource(e.URL))
	}
	return false
}

func isSupportedCatalogEngineArchive(source string) bool {
	lower := strings.ToLower(source)
	return (strings.Contains(lower, "/llama.cpp/releases/") || strings.Contains(lower, "/kvmem/kvmem/releases/")) && isEngineArchive(lower)
}

func Catalog() []CatalogEntry { return catalogEntries() }

func CatalogEntryByID(id string) (CatalogEntry, bool) {
	for _, entry := range catalogEntries() {
		if entry.ID == id {
			return entry, true
		}
	}
	return CatalogEntry{}, false
}

func CatalogEntryByURL(u string) (CatalogEntry, bool) {
	if u == "" {
		return CatalogEntry{}, false
	}
	for _, entry := range catalogEntries() {
		if entry.URL == u || (entry.MirrorURL != "" && entry.MirrorURL == u) {
			return entry, true
		}
	}
	return CatalogEntry{}, false
}

func CatalogEngineForPlatform(goos, goarch string) string {
	wanted := goos + "/" + goarch
	for _, entry := range catalogEntries() {
		if entry.Kind == CatalogEngine && entry.Downloadable() && (entry.Family == "" || entry.Family == "llama-cpp") && entry.Platform == wanted {
			return entry.ID
		}
	}
	return ""
}

func CatalogEngineForCurrentPlatform() string { return CatalogEngineForPlatform(runtime.GOOS, runtime.GOARCH) }
func CurrentPlatform() string                 { return runtime.GOOS + "/" + runtime.GOARCH }

func PlatformLabel(platform string) string {
	if platform == "any" {
		return l10n.TR("core.catalog.platform.any")
	}
	osName, arch, ok := strings.Cut(platform, "/")
	if !ok {
		return platform
	}
	labels := map[string]string{"darwin": "macOS", "linux": "Linux", "windows": "Windows"}
	if mapped, ok := labels[osName]; ok {
		osName = mapped
	}
	if arch == "amd64" {
		arch = "x64"
	}
	return osName + " " + arch
}

func (e CatalogEntry) DisplayName() string {
	if e.SharesTitle() {
		return e.Title + " · " + PlatformLabel(e.Platform)
	}
	return e.Title
}

func (e CatalogEntry) SharesTitle() bool {
	count := 0
	for _, other := range catalogEntries() {
		if other.Kind == e.Kind && other.Title == e.Title {
			count++
		}
	}
	return count > 1
}

func DefaultModelURL() string {
	for _, id := range []string{"model-qwen3-0.6b-q8", "model-smollm2-135m"} {
		if entry, ok := CatalogEntryByID(id); ok && entry.Downloadable() {
			return entry.URL
		}
	}
	return ""
}

func DefaultEngineURL() string {
	if id := CatalogEngineForCurrentPlatform(); id != "" {
		entry, _ := CatalogEntryByID(id)
		return entry.URL
	}
	return ""
}

var (
	linuxCUDA128Cudart = CatalogRuntimeArchive{
		URL:    "https://files.pythonhosted.org/packages/0d/9b/a997b638fcd068ad6e4d53b8551a7d30fe8b404d6f1804abf1df69838932/nvidia_cuda_runtime_cu12-12.8.90-py3-none-manylinux2014_x86_64.manylinux_2_17_x86_64.whl",
		Bytes:  954765,
		SHA256: "adade8dcbd0edf427b7204d480d6066d33902cab2a4707dcfc48a2d0fd44ab90",
	}
	linuxCUDA128Cublas = CatalogRuntimeArchive{
		URL:    "https://files.pythonhosted.org/packages/8f/b0/343560086301700f0009f8155413771e775e6e2af5bb8d73e2b895c08159/nvidia_cublas_cu12-12.8.5.5-py3-none-manylinux_2_27_x86_64.whl",
		Bytes:  594346061,
		SHA256: "9dfc0b26e565683cb15b7e273a0757ea4237948291036710a41e42207eba3e0b",
	}
	winCUDA124Cudart = CatalogRuntimeArchive{
		URL:    catalogEngineWindowsBase + "cudart-llama-bin-win-cuda-12.4-x64.zip",
		Bytes:  391443627,
		SHA256: "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6",
	}
	catalogModelKeyReplacer = strings.NewReplacer("-", "_", ".", "_")
)

func catalogEntries() []CatalogEntry {
	return append(catalogEngineEntries(), catalogModelEntries()...)
}

func catalogEngineEntries() []CatalogEntry {
	linuxCUDAArchives := []CatalogRuntimeArchive{linuxCUDA128Cudart, linuxCUDA128Cublas}
	linuxCUDANote := l10n.TR("core.catalog.engine.linux_cuda.note")
	linuxManualReason := l10n.TR("core.catalog.reason.linux_manual_engine")
	manualRegReason := l10n.TR("core.catalog.reason.manual_engine_register")
	cudaPrepareReason := l10n.TR("core.catalog.reason.cuda_runtime_prepare")
	pyVenvReason := l10n.TR("core.catalog.reason.python_wheel_venv")
	ninferNote := l10n.TR("core.catalog.engine.ninfer_win_cuda.note")
	ninferBase := "https://github.com/kvmem/kvmem/releases/download/v0.19.1/kvmem-v0.19.1-windows-x64-nvidia-"

	entries := []CatalogEntry{
		{ID: "engine-macos-arm64", Kind: CatalogEngine, Title: "llama-server", Family: "llama-cpp", URL: catalogEngineBase + "llama-prism-b12232-f702476-bin-macos-arm64.tar.gz", Bytes: 13217281, SHA256: "d39332891793dfcaf690ed86a783bd3eda30c5a855c453c179a197236243e19d", Revision: "prism-b12232-f702476", Platform: "darwin/arm64"},
		{ID: "engine-macos-x64", Kind: CatalogEngine, Title: "llama-server", Family: "llama-cpp", URL: catalogEngineBase + "llama-prism-b12232-f702476-bin-macos-x64.tar.gz", Bytes: 12636129, SHA256: "cd690318a3cc0418f723ceb31d162307835433d028cac371aaebebf16a2d9a58", Revision: "prism-b12232-f702476", Platform: "darwin/amd64"},
		{ID: "engine-linux-x64", Kind: CatalogEngine, Title: "llama-server", Family: "llama-cpp", URL: catalogEngineBase + "llama-prism-b12232-f702476-bin-ubuntu-x64.tar.gz", Bytes: 19834002, SHA256: "c768a086d35baebcd836c68d4eeecf12c5221b6c6123aeed3c8d9b15e9dedbea", Revision: "prism-b12232-f702476", Platform: "linux/amd64"},
		{ID: "engine-linux-cuda-x64", Kind: CatalogEngine, Title: "llama-server · CUDA 12.8", Family: "llama-cpp", URL: catalogEngineBase + "llama-prism-b12232-f702476-bin-linux-cuda-12.8-x64.tar.gz", Bytes: 227998718, SHA256: "5aeef1a6c543765a488920a771c4cde0931b95f4cb52dfa9aa3c7e0e106d329f", RuntimeArchives: linuxCUDAArchives, Revision: "prism-b12232-f702476", Platform: "linux/amd64", Note: linuxCUDANote},
		{ID: "engine-linux-arm64", Kind: CatalogEngine, Title: "llama-server", Family: "llama-cpp", URL: catalogEngineBase + "llama-prism-b12232-f702476-bin-ubuntu-arm64.tar.gz", Bytes: 15091998, SHA256: "fd96b0a238c8efe51abfe1f27d025d83db80583761efa860c2ac3faab5f0b3de", Revision: "prism-b12232-f702476", Platform: "linux/arm64", Reason: linuxManualReason},
		{ID: "engine-windows-x64", Kind: CatalogEngine, Title: "llama-server", Family: "llama-cpp", URL: catalogEngineWindowsBase + "llama-prism-b10743-adfffbe-bin-win-cpu-x64.zip", Bytes: 19441568, SHA256: "d0b3016c9cc4bc1385de68be034adee570277ba952dd94292ba3888b7f18cc44", Profile: "prism-b10743-adfffbe-win-cpu-x64", Revision: "prism-b10743-adfffbe", Platform: "windows/amd64"},
		{ID: "engine-windows-cuda-x64", Kind: CatalogEngine, Title: "llama-server · CUDA 12.4", Family: "llama-cpp", URL: catalogEngineWindowsBase + "llama-prism-b10743-adfffbe-bin-win-cuda-12.4-x64.zip", Bytes: 257322810, SHA256: "1b849f713bee42fda258de83770cd422e8f48dd631ce370eb0641f6458c69d87", Profile: "prism-b10743-adfffbe-win-cuda-12.4-x64", RuntimeURL: winCUDA124Cudart.URL, RuntimeBytes: winCUDA124Cudart.Bytes, RuntimeSHA256: winCUDA124Cudart.SHA256, Revision: "prism-b10743-adfffbe", Platform: "windows/amd64", Note: l10n.TR("core.catalog.engine.win_cuda.note")},
		{ID: "runtime-windows-cuda-cudart", Kind: CatalogEngine, Title: l10n.TR("core.catalog.runtime.win_cuda.title"), Family: "llama-cpp", URL: winCUDA124Cudart.URL, Bytes: winCUDA124Cudart.Bytes, SHA256: winCUDA124Cudart.SHA256, Revision: "prism-b10743-adfffbe", Platform: "windows/amd64", Reason: cudaPrepareReason},
		{ID: "engine-upstream-b12973-macos-arm64", Kind: CatalogEngine, Title: "llama-server · b12973", Family: "llama-cpp", URL: catalogEngineUpstreamB12973Base + "llama-b12973-bin-macos-arm64.tar.gz", Bytes: 17065928, SHA256: "532a020383a8f6a6431a5ea84bf8c65e5cfa8e6be6a89d1f6ef40d5a283b366e", Revision: "b12973-59b716523", Platform: "darwin/arm64"},
		{ID: "engine-upstream-b12973-macos-x64", Kind: CatalogEngine, Title: "llama-server · b12973", Family: "llama-cpp", URL: catalogEngineUpstreamB12973Base + "llama-b12973-bin-macos-x64.tar.gz", Bytes: 12778121, SHA256: "2a80b40f2e5aab0fea20d3bd06e9ab3cae88188d15dcc2d5957609b08b2365b3", Revision: "b12973-59b716523", Platform: "darwin/amd64", Reason: manualRegReason},
		{ID: "engine-upstream-b12973-linux-x64", Kind: CatalogEngine, Title: "llama-server · b12973", Family: "llama-cpp", URL: catalogEngineUpstreamB12973Base + "llama-b12973-bin-ubuntu-x64.tar.gz", Bytes: 23770836, SHA256: "ab43171d0d7abe93d89c5eb87f4e0979ed1f576a151e60ffda3562d6fd347b04", Revision: "b12973-59b716523", Platform: "linux/amd64"},
		{ID: "engine-upstream-b12973-linux-cuda-x64", Kind: CatalogEngine, Title: "llama-server · b12973 · CUDA 12.8", Family: "llama-cpp", URL: catalogEngineUpstreamB12973Base + "llama-b12973-bin-ubuntu-cuda-12.8-x64.tar.gz", Bytes: 229761544, SHA256: "82b3f9079add7d141315bb194bd8b2e875b8c00f1960f9e16227be2a38733f36", RuntimeArchives: linuxCUDAArchives, Revision: "b12973-59b716523", Platform: "linux/amd64", Note: linuxCUDANote},
		{ID: "engine-upstream-b12973-linux-arm64", Kind: CatalogEngine, Title: "llama-server · b12973", Family: "llama-cpp", URL: catalogEngineUpstreamB12973Base + "llama-b12973-bin-ubuntu-arm64.tar.gz", Bytes: 19311484, SHA256: "465f5a667489d0f5505cafe40157e19b85d41cc1850cf3cac4d8e5189933d265", Revision: "b12973-59b716523", Platform: "linux/arm64", Reason: linuxManualReason},
		{ID: "engine-upstream-b12973-win-x64", Kind: CatalogEngine, Title: "llama-server · b12973", Family: "llama-cpp", URL: catalogEngineUpstreamB12973Base + "llama-b12973-bin-win-cpu-x64.zip", Bytes: 25598826, SHA256: "617e10f8d9ad0029660fa2507c330e2141f98fb29c8712af6f4e4af7a2b3785f", Revision: "b12973-59b716523", Platform: "windows/amd64", Reason: manualRegReason},
		{ID: "runtime-linux-cuda-cudart", Kind: CatalogEngine, Title: l10n.TR("core.catalog.runtime.linux_cuda_cudart.title"), Family: "llama-cpp", URL: linuxCUDA128Cudart.URL, Bytes: linuxCUDA128Cudart.Bytes, SHA256: linuxCUDA128Cudart.SHA256, Revision: "12.8.90", Platform: "linux/amd64", Reason: cudaPrepareReason},
		{ID: "runtime-linux-cuda-cublas", Kind: CatalogEngine, Title: l10n.TR("core.catalog.runtime.linux_cuda_cublas.title"), Family: "llama-cpp", URL: linuxCUDA128Cublas.URL, Bytes: linuxCUDA128Cublas.Bytes, SHA256: linuxCUDA128Cublas.SHA256, Revision: "12.8.5.5", Platform: "linux/amd64", Reason: cudaPrepareReason},
		{ID: "engine-mlx-lm", Kind: CatalogEngine, Title: "mlx-lm 0.32.2", Family: "mlx-lm", URL: "https://files.pythonhosted.org/packages/d1/4f/000eefdeb41388782b47e7f39904cf2d9e7e49a60df5e172097c358dba8e/mlx_lm-0.32.2-py3-none-any.whl", Bytes: 546040, SHA256: "5c0991248cfff5872503d74f466d2532dd8cb7fb3670cb9be7a06d7305dadc04", Revision: "0.32.2", Platform: "darwin/arm64", Reason: pyVenvReason},
		{ID: "runtime-mlx", Kind: CatalogEngine, Title: "mlx 0.32.4", Family: "mlx-lm", URL: "https://files.pythonhosted.org/packages/6d/92/7a999dcf6460525a31e555905cdca2f835ec0d786c528e969e04cd00d158/mlx-0.32.4-cp312-cp312-macosx_15_0_arm64.whl", Bytes: 667599, SHA256: "f0604cb3015091f285c79c7b7dbfcabcfa9948248728c7bab6e0263513c3d3fe", Revision: "0.32.4", Platform: "darwin/arm64", Reason: pyVenvReason},
		{ID: "engine-vllm", Kind: CatalogEngine, Title: "vLLM 0.31.0 (CPU)", Family: "vllm", URL: "https://github.com/vllm-project/vllm/releases/download/v0.31.0/vllm-0.31.0%2Bcpu-cp312-cp312-macosx_11_0_arm64.whl", Bytes: 29500084, SHA256: "21378516a51ff15029f71168e827b94660e21b39484eb52277166f01ac7dd686", Revision: "v0.31.0", Platform: "darwin/arm64", Reason: pyVenvReason},
		{ID: "engine-vllm-metal", Kind: CatalogEngine, Title: "vllm-metal 0.31.0", Family: "vllm", URL: "https://github.com/vllm-project/vllm-metal/releases/download/v0.31.0/vllm_metal-0.31.0-cp312-cp312-macosx_15_0_arm64.whl", Bytes: 4290205, SHA256: "e2ab31296f8c42d8b65c8d5f5490f160087d1070178444870a5672e44aaacf6e", Revision: "v0.31.0", Platform: "darwin/arm64", Reason: pyVenvReason},
		{ID: "engine-lmstudio", Kind: CatalogEngine, Title: "LM Studio", Family: "lmstudio", URL: "https://lmstudio.ai/download", Platform: "any", Reason: l10n.TR("core.catalog.reason.lmstudio_manual")},
		{ID: "engine-polystrata", Kind: CatalogEngine, Title: "PolyStrata v0.2.20-poly.5", Family: "polystrata", URL: polystrataDefaultSourceURL, Bytes: polystrataDefaultSourceBytes, SHA256: polystrataDefaultSourceSHA256, Revision: "v0.2.20-poly.5", Platform: "any", Reason: l10n.TR("core.catalog.reason.polystrata_managed")},
	}
	for _, g := range []struct {
		series string
		bytes  int64
		sha256 string
	}{
		{"40", 1163191191, "9af7f0e7c51a77c452b66e176d9ae50a7a5c13f1bafc3dd242fb86395a796ecd"},
		{"50", 1069379363, "822b18bd904e3b04a015c56cc0ca4aaef04499e3e801548dd9cd9e2656528854"},
		{"30", 1169737483, "9dbfdcf1e893cd60ba05a7f8b5a60522a472c1a2a5772bcbcfcf6a2650c0ea9c"},
		{"20", 1359916065, "98afb7e9d851cda935b440a9d2a9bbf74cdedc5754ce01aee358187447f46f20"},
	} {
		entries = append(entries, CatalogEntry{
			ID: "engine-ninfer-win-cuda-rtx" + g.series + "-x64", Kind: CatalogEngine,
			Title: "NInfer 0.19.ninfer1 · RTX " + g.series + " (CUDA 13.2)", Family: "ninfer",
			URL: ninferBase + g.series + "-unified.zip", Bytes: g.bytes, SHA256: g.sha256,
			Revision: "0.19.ninfer1", Platform: "windows/amd64", Note: ninferNote,
		})
	}
	return entries
}

type catalogModelSpec struct {
	id, format, family, pub, arch, params, quant string
	ctx, minRAM, bytes                           int64
	repo, rev, msRev, file, sha, platform, note  string
	psFamily, psModel                            string
}

func buildCatalogModel(m catalogModelSpec) CatalogEntry {
	l10nKey := catalogModelKeyReplacer.Replace(strings.TrimPrefix(m.id, "model-"))
	entry := CatalogEntry{
		ID: m.id, Kind: CatalogModel, Format: m.format, Title: l10n.TR("core.catalog.model." + l10nKey + ".title"),
		Family: m.family, Publisher: m.pub, Architecture: m.arch, Parameters: m.params, Quantization: m.quant,
		RecommendedContext: m.ctx, MinRAMBytes: m.minRAM, Summary: l10n.TR("core.catalog.model." + l10nKey + ".summary"),
		Bytes: m.bytes, SHA256: m.sha, Revision: m.rev, Platform: m.platform, PolystrataFamily: m.psFamily, PolystrataModel: m.psModel,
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
		seg, suffix := "/blob/", "/"+m.file
		if m.format == "directory" {
			seg, suffix = "/tree/", ""
		}
		entry.URL = "https://huggingface.co/" + m.repo + seg + m.rev + suffix
		if m.msRev != "" {
			entry.MirrorLabel, entry.MirrorURL = "ModelScope", "https://modelscope.cn/"+m.repo+seg+m.msRev+suffix
		}
	}
	return entry
}

var catalogModelSpecs = []catalogModelSpec{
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
