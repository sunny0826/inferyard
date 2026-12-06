package core

import (
	"inferyard/studio/internal/l10n"
	"net/url"
	"path"
	"strings"
)

const (
	StrataCatalogVersion  = "v0.2.26"
	strataCatalogHomepage = "https://github.com/Niko1221/Strata"
	strataCatalogReleases = "https://github.com/Niko1221/Strata/releases"
	strataCatalogTagURL   = "https://github.com/Niko1221/Strata/releases/tag/v0.2.26"
	strataCatalogDownload = "https://github.com/Niko1221/Strata/releases/download/v0.2.26/"
)

var strataPinnedTerminals = map[string]EngineArtifact{
	"darwin/arm64": {
		Role: "engine", Version: StrataCatalogVersion,
		Filename: "strata-control-0.1.74-macos-arm64.tar.gz", Bytes: 43619808,
		SHA256: "2af3bf02d75b07cbc6f9ec0cea8fac41ffafb486ee0f50b91d7567affb8b1bc9",
	},
	"linux/amd64": {
		Role: "engine", Version: StrataCatalogVersion,
		Filename: "strata-control-0.1.74.1-linux-x86_64.tar.gz", Bytes: 96458643,
		SHA256: "62de4006570bc270df2aae22432e78506812d99f9cfd2062d8d7d6798b12f7bd",
	},
	"windows/amd64": {
		Role: "engine", Version: StrataCatalogVersion,
		Filename: "strata-control-0.1.74.1-windows-x86_64.zip", Bytes: 63424306,
		SHA256: "ffc4848e65bacccc64487c9a1e0db330e5406edf2dfc8371828b916585f8cc68",
	},
}

func DefaultEngineCatalog() *EngineCatalogRegistry {
	return NewEngineCatalogRegistry(
		polystrataProvider(),
		strataProvider(),
		upstreamLlamaCppProvider(),
		prismLlamaCppProvider(),
		mlxLMProvider(),
		vllmProvider(),
		ninferProvider(),
		lmStudioProvider(),
	)
}

func catalogEntryOrPanic(id string) CatalogEntry {
	entry, ok := CatalogEntryByID(id)
	if !ok {
		panic("missing catalog entry: " + id)
	}
	return entry
}

func urlFilename(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Path == "" {
		return ""
	}
	base := path.Base(u.Path)
	if base == "." || base == "/" {
		return ""
	}
	return base
}

func artifactFromCatalog(id, role, label, version string) EngineArtifact {
	entry := catalogEntryOrPanic(id)
	if version == "" {
		version = entry.Revision
	}
	return EngineArtifact{
		Role: role, Label: label, Version: version,
		Filename: urlFilename(entry.URL), URL: entry.URL, Bytes: entry.Bytes, SHA256: entry.SHA256,
	}
}

func trOpt(key string) string {
	if key == "" {
		return ""
	}
	return l10n.TR(key)
}

func catalogBuild(id, platform, variant string, mode EngineAcquireMode, label, version, noteKey string, extra ...EngineArtifact) EnginePlatformBuild {
	entry := catalogEntryOrPanic(id)
	arts := append([]EngineArtifact{artifactFromCatalog(id, "engine", label, version)}, extra...)
	return EnginePlatformBuild{
		ID: id, Platform: platform, Variant: variant, AcquireMode: mode,
		Profile: entry.Profile, Artifacts: arts, Note: trOpt(noteKey),
	}
}

func releasePageBuild(id, platform, variant, version, releaseURL, installCmd, noteKey string) EnginePlatformBuild {
	return EnginePlatformBuild{
		ID: id, Platform: platform, Variant: variant, AcquireMode: EngineAcquireExternalPage,
		Artifacts:      []EngineArtifact{{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", version), Version: version, URL: releaseURL}},
		InstallCommand: installCmd,
		Note:           trOpt(noteKey),
	}
}

func linuxCUDARuntimeArtifacts() []EngineArtifact {
	return []EngineArtifact{
		artifactFromCatalog("runtime-linux-cuda-cudart", "runtime", "CUDA 12.8 (cudart)", "12.8.90"),
		artifactFromCatalog("runtime-linux-cuda-cublas", "runtime", "CUDA 12.8 (cuBLAS)", "12.8.5.5"),
	}
}

func llamaCppFamily(releasesURL string, releases ...EngineRelease) EngineCatalogProvider {
	return StaticEngineProvider{Family: EngineFamilyCatalog{
		ID: "llama-cpp", Name: "llama.cpp", Description: l10n.TR("core.engine_catalog.description.llama_cpp"),
		ModelFormat: "gguf", HomepageURL: "https://github.com/ggml-org/llama.cpp", ReleasesURL: releasesURL,
		SupportsWizard: true, Releases: releases,
	}}
}

func prismLlamaCppProvider() EngineCatalogProvider {
	winCUDA := catalogEntryOrPanic("engine-windows-cuda-x64")
	const b12232, b10743 = "prism-b12232-f702476", "prism-b10743-adfffbe"
	return llamaCppFamily("https://github.com/PrismML-Eng/llama.cpp/releases",
		EngineRelease{
			ID: "llama-cpp-prism-b12232", Version: b12232, Revision: b12232, Distribution: "PrismML",
			Channel: ReleaseStable, ReleaseURL: "https://github.com/PrismML-Eng/llama.cpp/releases/tag/" + b12232,
			Builds: []EnginePlatformBuild{
				catalogBuild("engine-macos-arm64", "darwin/arm64", "Metal / CPU", EngineAcquireDirect, "llama-server", b12232, ""),
				catalogBuild("engine-macos-x64", "darwin/amd64", "CPU", EngineAcquireDirect, "llama-server", b12232, ""),
				catalogBuild("engine-linux-x64", "linux/amd64", "CPU", EngineAcquireDirect, "llama-server", b12232, ""),
				catalogBuild("engine-linux-cuda-x64", "linux/amd64", "CUDA 12.8", EngineAcquireDirect, "llama-server (CUDA 12.8)", b12232, "core.engine_catalog.note.llama_linux_cuda", linuxCUDARuntimeArtifacts()...),
				catalogBuild("engine-linux-arm64", "linux/arm64", "CPU", EngineAcquireManualArchive, "llama-server", b12232, "core.engine_catalog.note.download_extract_register"),
			},
		},
		EngineRelease{
			ID: "llama-cpp-prism-b10743", Version: b10743, Revision: b10743, Distribution: "PrismML",
			Channel: ReleaseStable, ReleaseURL: "https://github.com/PrismML-Eng/llama.cpp/releases/tag/" + b10743,
			Builds: []EnginePlatformBuild{
				catalogBuild("engine-windows-x64", "windows/amd64", "CPU", EngineAcquireDirect, "llama-server", b10743, ""),
				catalogBuild("engine-windows-cuda-x64", "windows/amd64", "CUDA 12.4", EngineAcquireDirect, "llama-server (CUDA 12.4)", b10743, "core.engine_catalog.note.llama_win_cuda",
					EngineArtifact{Role: "runtime", Label: "CUDA 12.4 (cudart)", Version: "12.4", Filename: urlFilename(winCUDA.RuntimeURL), URL: winCUDA.RuntimeURL, Bytes: winCUDA.RuntimeBytes, SHA256: winCUDA.RuntimeSHA256},
				),
			},
		},
	)
}

func upstreamLlamaCppProvider() EngineCatalogProvider {
	const (
		b12973URL = "https://github.com/ggml-org/llama.cpp/releases/tag/b12973"
		v100URL   = "https://github.com/ggml-org/llama.cpp/releases/tag/v1.0.0"
		b11146URL = "https://github.com/ggml-org/llama.cpp/releases/tag/b11146"
		regNote   = "core.engine_catalog.note.download_extract_register"
		dlNote    = "core.engine_catalog.note.download_and_extract_register"
		gpuNote   = "core.engine_catalog.note.gpu_archive_register"
		brewNote  = "core.engine_catalog.note.homebrew_or_release_register"
		shNote    = "core.engine_catalog.note.script_or_release_register"
	)
	return llamaCppFamily("https://github.com/ggml-org/llama.cpp/releases",
		EngineRelease{
			ID: "llama-cpp-upstream-b12973", Version: "b12973", Revision: "b12973-59b716523", Distribution: "ggml-org",
			Channel: ReleaseSnapshot, Recommended: true, ReleaseURL: b12973URL,
			Builds: []EnginePlatformBuild{
				catalogBuild("engine-upstream-b12973-macos-arm64", "darwin/arm64", "Metal / CPU", EngineAcquireDirect, "llama-server", "b12973", ""),
				catalogBuild("engine-upstream-b12973-macos-x64", "darwin/amd64", "CPU", EngineAcquireManualArchive, "llama-server", "b12973", regNote),
				catalogBuild("engine-upstream-b12973-linux-x64", "linux/amd64", "CPU", EngineAcquireDirect, "llama-server", "b12973", ""),
				catalogBuild("engine-upstream-b12973-linux-cuda-x64", "linux/amd64", "CUDA 12.8", EngineAcquireDirect, "llama-server (CUDA 12.8)", "b12973", "core.engine_catalog.note.llama_linux_cuda", linuxCUDARuntimeArtifacts()...),
				catalogBuild("engine-upstream-b12973-linux-arm64", "linux/arm64", "CPU", EngineAcquireManualArchive, "llama-server", "b12973", regNote),
				catalogBuild("engine-upstream-b12973-win-x64", "windows/amd64", "CPU", EngineAcquireManualArchive, "llama-server", "b12973", regNote),
				releasePageBuild("llama-upstream-b12973-win-cuda-x64", "windows/amd64", "CUDA 12.4", "b12973", b12973URL, "", gpuNote),
			},
		},
		EngineRelease{
			ID: "llama-cpp-upstream-v1.0.0", Version: "v1.0.0", Revision: "v1.0.0", Distribution: "ggml-org",
			Channel: ReleaseStable, ReleaseURL: v100URL,
			Builds: []EnginePlatformBuild{
				releasePageBuild("llama-upstream-v1.0.0-macos-arm64", "darwin/arm64", "Metal / CPU", "v1.0.0", v100URL, "brew install llama.cpp", brewNote),
				releasePageBuild("llama-upstream-v1.0.0-macos-x64", "darwin/amd64", "CPU", "v1.0.0", v100URL, "brew install llama.cpp", brewNote),
				releasePageBuild("llama-upstream-v1.0.0-win-x64", "windows/amd64", "CPU / CUDA", "v1.0.0", v100URL, "irm https://llama.app/install.ps1 | iex", shNote),
				releasePageBuild("llama-upstream-v1.0.0-linux-x64", "linux/amd64", "CPU / CUDA", "v1.0.0", v100URL, "curl -LsSf https://llama.app/install.sh | sh", shNote),
				releasePageBuild("llama-upstream-v1.0.0-linux-arm64", "linux/arm64", "CPU", "v1.0.0", v100URL, "curl -LsSf https://llama.app/install.sh | sh", ""),
			},
		},
		EngineRelease{
			ID: "llama-cpp-upstream-b11146", Version: "b11146", Revision: "b11146-7fe450e19", Distribution: "ggml-org",
			Channel: ReleaseSnapshot, ReleaseURL: b11146URL,
			Builds: []EnginePlatformBuild{
				releasePageBuild("llama-upstream-b11146-macos-arm64", "darwin/arm64", "Metal / CPU", "b11146", b11146URL, "", dlNote),
				releasePageBuild("llama-upstream-b11146-macos-x64", "darwin/amd64", "CPU", "b11146", b11146URL, "", dlNote),
				releasePageBuild("llama-upstream-b11146-win-x64", "windows/amd64", "CPU / CUDA", "b11146", b11146URL, "", gpuNote),
				releasePageBuild("llama-upstream-b11146-linux-x64", "linux/amd64", "CPU", "b11146", b11146URL, "", dlNote),
				releasePageBuild("llama-upstream-b11146-linux-arm64", "linux/arm64", "CPU", "b11146", b11146URL, "", ""),
			},
		},
	)
}

func polystrataProvider() EngineCatalogProvider {
	sourceArtifact := artifactFromCatalog("engine-polystrata", "source", "PolyStrata v0.2.20-poly.5", "v0.2.20-poly.5")
	build := func(id, platform, variant, outFlag, backend, noteKey string) EnginePlatformBuild {
		arts := []EngineArtifact{sourceArtifact}
		if pb, ok := polystrataPrebuiltArtifact(platform); ok {
			arts = append(arts, pb)
		}
		cmd := "inferyard engine prepare-polystrata --engine-only --out " + outFlag + " --backend " + backend
		if spec, ok := defaultPolystrataPrebuilt(platform); ok {
			cmd += " --prebuilt-source " + spec.URL
		}
		return EnginePlatformBuild{
			ID: id, Platform: platform, Variant: variant, AcquireMode: EngineAcquireManagedSetup,
			Artifacts: arts, InstallCommand: cmd, Note: l10n.TR(noteKey),
		}
	}
	return StaticEngineProvider{Family: EngineFamilyCatalog{
		ID: "polystrata", Name: "PolyStrata", Description: l10n.TR("core.engine_catalog.description.polystrata"),
		ModelFormat: "gguf", HomepageURL: "https://github.com/simplexai-labs/PolyStrata",
		ReleasesURL: "https://github.com/simplexai-labs/PolyStrata/releases", SupportsWizard: true,
		Releases: []EngineRelease{{
			ID: "polystrata-v0.2.20-poly.5", Version: "v0.2.20-poly.5", Revision: "v0.2.20-poly.5",
			Distribution: "simplexai-labs", Channel: ReleaseStable, Recommended: true,
			ReleaseURL: "https://github.com/simplexai-labs/PolyStrata/releases/tag/v0.2.20-poly.5",
			Builds: []EnginePlatformBuild{
				build("engine-polystrata-macos-arm64", "darwin/arm64", "Apple Silicon (Metal)", "./polystrata", "metal", "core.engine_catalog.note.polystrata_macos"),
				build("engine-polystrata-win-x64", "windows/amd64", "NVIDIA CUDA", `.\polystrata`, "cuda", "core.engine_catalog.note.polystrata_win"),
				build("engine-polystrata-linux-x64", "linux/amd64", "NVIDIA CUDA", "./polystrata", "cuda", "core.engine_catalog.note.polystrata_linux"),
			},
		}},
	}}
}

func strataTerminalBuild(platform, variantKey, noteKey string) EnginePlatformBuild {
	var artifacts []EngineArtifact
	if artifact, ok := strataPinnedTerminals[platform]; ok {
		artifact.Label = l10n.TR("core.engine_catalog.artifact.strata_terminal")
		artifact.URL = strataCatalogDownload + artifact.Filename
		artifacts = []EngineArtifact{
			artifact,
			{Role: "update_feed", Label: l10n.TR("core.engine_catalog.artifact.strata_feed"), Version: StrataCatalogVersion, Filename: "strata-feed.json", URL: strataCatalogDownload + "strata-feed.json"},
		}
	}
	return EnginePlatformBuild{
		ID: "engine-strata-" + strings.ReplaceAll(platform, "/", "-"), Platform: platform,
		Variant: l10n.TR(variantKey), AcquireMode: EngineAcquireManagedSetup, Artifacts: artifacts,
		InstallCommand: "inferyard engine prepare-strata --out ./strata", Note: l10n.TR(noteKey),
	}
}

func strataProvider() EngineCatalogProvider {
	return StaticEngineProvider{Family: EngineFamilyCatalog{
		ID: "strata", Name: "Strata", Description: l10n.TR("core.engine_catalog.description.strata"),
		ModelFormat: "strata", HomepageURL: strataCatalogHomepage, ReleasesURL: strataCatalogReleases, SupportsWizard: true,
		Releases: []EngineRelease{{
			ID: "strata-v0.2.26", Version: StrataCatalogVersion, Revision: StrataCatalogVersion,
			Distribution: "Niko1221", Channel: ReleaseStable, Recommended: true, ReleaseURL: strataCatalogTagURL,
			Builds: []EnginePlatformBuild{
				strataTerminalBuild("darwin/arm64", "core.engine_catalog.variant.strata_macos", "core.engine_catalog.note.strata_macos"),
				strataTerminalBuild("linux/amd64", "core.engine_catalog.variant.strata_linux", "core.engine_catalog.note.strata_linux"),
				strataTerminalBuild("windows/amd64", "core.engine_catalog.variant.strata_windows", "core.engine_catalog.note.strata_win"),
			},
		}},
	}}
}

func mlxLMProvider() EngineCatalogProvider {
	return StaticEngineProvider{Family: EngineFamilyCatalog{
		ID: "mlx-lm", Name: "mlx-lm", Description: l10n.TR("core.engine_catalog.description.mlx_lm"),
		ModelFormat: "directory", HomepageURL: "https://github.com/ml-explore/mlx-lm",
		ReleasesURL: "https://pypi.org/project/mlx-lm/#history", SupportsWizard: true,
		Releases: []EngineRelease{{
			ID: "mlx-lm-0.32.2", Version: "0.32.2", Revision: "0.32.2", Distribution: "PyPI",
			Channel: ReleaseStable, Recommended: true, ReleaseURL: "https://pypi.org/project/mlx-lm/0.32.2/",
			Builds: []EnginePlatformBuild{{
				ID: "engine-mlx-lm-macos-arm64", Platform: "darwin/arm64", Variant: "Python venv", AcquireMode: EngineAcquireManagedVenv,
				Artifacts: []EngineArtifact{
					artifactFromCatalog("engine-mlx-lm", "engine", "mlx-lm", "0.32.2"),
					artifactFromCatalog("runtime-mlx", "runtime", "mlx", "0.32.4"),
				},
				ManagedSpec:    &EngineManagedVenvSpec{Python: "3.12", WheelURLs: []string{catalogEntryOrPanic("engine-mlx-lm").URL, catalogEntryOrPanic("runtime-mlx").URL}},
				InstallCommand: "uv venv ~/.venvs/mlx-lm --python 3.12 && uv pip install --python ~/.venvs/mlx-lm/bin/python mlx-lm==0.32.2 mlx==0.32.4",
				Note:           l10n.TR("core.engine_catalog.note.python_venv_register"),
			}},
		}},
	}}
}

func vllmProvider() EngineCatalogProvider {
	tagURL := "https://github.com/vllm-project/vllm/releases/tag/v0.31.0"
	linuxCmd := "uv venv ~/.venvs/vllm --python 3.12 && uv pip install --python ~/.venvs/vllm/bin/python vllm==0.31.0"
	relArt := []EngineArtifact{{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "vLLM v0.31.0"), Version: "v0.31.0", URL: tagURL}}
	return StaticEngineProvider{Family: EngineFamilyCatalog{
		ID: "vllm", Name: "vLLM", Description: l10n.TR("core.engine_catalog.description.vllm"),
		ModelFormat: "directory", HomepageURL: "https://github.com/vllm-project/vllm",
		ReleasesURL: "https://github.com/vllm-project/vllm/releases", SupportsWizard: true,
		Releases: []EngineRelease{{
			ID: "vllm-0.31.0", Version: "0.31.0", Revision: "v0.31.0", Distribution: "GitHub",
			Channel: ReleaseStable, Recommended: true, ReleaseURL: tagURL,
			Builds: []EnginePlatformBuild{
				{
					ID: "engine-vllm-macos-arm64", Platform: "darwin/arm64", Variant: "CPU + vllm-metal", AcquireMode: EngineAcquireManagedVenv,
					Artifacts: []EngineArtifact{
						artifactFromCatalog("engine-vllm", "engine", "vLLM (CPU)", "v0.31.0"),
						artifactFromCatalog("engine-vllm-metal", "plugin", "vllm-metal", "0.31.0"),
					},
					ManagedSpec:    &EngineManagedVenvSpec{Python: "3.12", WheelURLs: []string{catalogEntryOrPanic("engine-vllm").URL, catalogEntryOrPanic("engine-vllm-metal").URL}},
					InstallCommand: "uv venv ~/.venvs/vllm --python 3.12 && uv pip install --python ~/.venvs/vllm/bin/python vllm-0.31.0+cpu-cp312-cp312-macosx_11_0_arm64.whl vllm_metal-0.31.0-cp312-cp312-macosx_15_0_arm64.whl",
					Note:           l10n.TR("core.engine_catalog.note.python_venv_register"),
				},
				{
					ID: "engine-vllm-linux-x64", Platform: "linux/amd64", Variant: "CUDA", AcquireMode: EngineAcquireManagedVenv,
					Artifacts: relArt, ManagedSpec: &EngineManagedVenvSpec{Python: "3.12", Packages: []string{"vllm==0.31.0"}}, InstallCommand: linuxCmd,
				},
				{
					ID: "engine-vllm-linux-arm64", Platform: "linux/arm64", Variant: "CUDA / CPU", AcquireMode: EngineAcquireExternalPage,
					Artifacts: relArt, InstallCommand: linuxCmd,
				},
			},
		}},
	}}
}

func ninferProvider() EngineCatalogProvider {
	builds := make([]EnginePlatformBuild, 0, 4)
	for _, g := range []struct{ series, sm string }{
		{"40", "sm_89"}, {"50", "sm_120"}, {"30", "sm_86"}, {"20", "sm_75"},
	} {
		builds = append(builds, catalogBuild(
			"engine-ninfer-win-cuda-rtx"+g.series+"-x64", "windows/amd64",
			"CUDA 13.2 · RTX "+g.series+" ("+g.sm+")", EngineAcquireDirect,
			"ninfer-kvmem-server (RTX "+g.series+")", "0.19.ninfer1", "core.engine_catalog.note.ninfer_win_cuda",
		))
	}
	return StaticEngineProvider{Family: EngineFamilyCatalog{
		ID: "ninfer", Name: "NInfer", Description: l10n.TR("core.engine_catalog.description.ninfer"),
		ModelFormat: "ninfer", HomepageURL: "https://github.com/kvmem/kvmem",
		ReleasesURL: "https://github.com/kvmem/kvmem/releases", SupportsWizard: true,
		Releases: []EngineRelease{{
			ID: "ninfer-0.19.ninfer1", Version: "0.19.ninfer1", Revision: "v0.19.1", Distribution: "KVMem",
			Channel: ReleaseStable, Recommended: true, ReleaseURL: "https://github.com/kvmem/kvmem/releases/tag/v0.19.1",
			Builds: builds,
		}},
	}}
}

func lmStudioProvider() EngineCatalogProvider {
	entry := catalogEntryOrPanic("engine-lmstudio")
	latest := l10n.TR("core.engine_catalog.channel.latest")
	return StaticEngineProvider{Family: EngineFamilyCatalog{
		ID: "lmstudio", Name: "LM Studio", Description: l10n.TR("core.engine_catalog.description.lmstudio"),
		ModelFormat: "gguf", HomepageURL: "https://lmstudio.ai", ReleasesURL: entry.URL,
		SupportsWizard: true, ExternalApp: true,
		Releases: []EngineRelease{{
			ID: "lmstudio-official", Version: latest, Revision: "official", Distribution: "LM Studio",
			Channel: ReleaseStable, Recommended: true, ReleaseURL: entry.URL,
			Builds: []EnginePlatformBuild{{
				ID: "engine-lmstudio-any", Platform: "any", Variant: l10n.TR("core.engine_catalog.variant.desktop_app"),
				AcquireMode: EngineAcquireExternalPage,
				Artifacts:   []EngineArtifact{{Role: "release_page", Label: l10n.TR("core.engine_catalog.artifact.lmstudio_download"), Version: latest, URL: entry.URL}},
				Note:        l10n.TR("core.engine_catalog.note.lmstudio_register"),
			}},
		}},
	}}
}
