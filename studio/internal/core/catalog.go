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
		{ID: "engine-omlx", Kind: CatalogEngine, Title: "oMLX 0.8.5", Family: "omlx", URL: "https://github.com/jundot/omlx/releases/download/v0.8.5/omlx-0.8.5-cp312-cp312-macosx_15_0_universal2.whl", Bytes: 41764404, SHA256: "97b89298d279ee1cad8b501cea2da539cce828d95f7faace339030a921a907cf", Revision: "0.8.5", Platform: "darwin/arm64", Reason: pyVenvReason},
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

func catalogModelEntries() []CatalogEntry {
	return unifiedModelCatalogEntries()
}
