package core

import (
	"inferyard/studio/internal/l10n"
	"net/url"
	"path"
)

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
		Role:     role,
		Label:    label,
		Version:  version,
		Filename: urlFilename(entry.URL),
		URL:      entry.URL,
		Bytes:    entry.Bytes,
		SHA256:   entry.SHA256,
	}
}

func prismLlamaCppProvider() EngineCatalogProvider {
	winCUDA := catalogEntryOrPanic("engine-windows-cuda-x64")
	return StaticEngineProvider{
		Family: EngineFamilyCatalog{
			ID:             "llama-cpp",
			Name:           "llama.cpp",
			Description:    l10n.TR("core.engine_catalog.description.llama_cpp"),
			ModelFormat:    "gguf",
			HomepageURL:    "https://github.com/ggml-org/llama.cpp",
			ReleasesURL:    "https://github.com/PrismML-Eng/llama.cpp/releases",
			SupportsWizard: true,
			Releases: []EngineRelease{
				{
					ID:           "llama-cpp-prism-b12232",
					Version:      "prism-b12232-f702476",
					Revision:     "prism-b12232-f702476",
					Distribution: "PrismML",
					Channel:      ReleaseStable,
					Recommended:  false,
					ReleaseURL:   "https://github.com/PrismML-Eng/llama.cpp/releases/tag/prism-b12232-f702476",
					Builds: []EnginePlatformBuild{
						{
							ID:          "engine-macos-arm64",
							Platform:    "darwin/arm64",
							Variant:     "Metal / CPU",
							AcquireMode: EngineAcquireDirect,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-macos-arm64", "engine", "llama-server", "prism-b12232-f702476"),
							},
						},
						{
							ID:          "engine-macos-x64",
							Platform:    "darwin/amd64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireDirect,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-macos-x64", "engine", "llama-server", "prism-b12232-f702476"),
							},
						},
						{
							ID:          "engine-linux-x64",
							Platform:    "linux/amd64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireDirect,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-linux-x64", "engine", "llama-server", "prism-b12232-f702476"),
							},
						},
						{
							ID:          "engine-linux-cuda-x64",
							Platform:    "linux/amd64",
							Variant:     "CUDA 12.8",
							AcquireMode: EngineAcquireDirect,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-linux-cuda-x64", "engine", "llama-server (CUDA 12.8)", "prism-b12232-f702476"),
								artifactFromCatalog("runtime-linux-cuda-cudart", "runtime", "CUDA 12.8 (cudart)", "12.8.90"),
								artifactFromCatalog("runtime-linux-cuda-cublas", "runtime", "CUDA 12.8 (cuBLAS)", "12.8.5.5"),
							},
							Note: l10n.TR("core.engine_catalog.note.llama_linux_cuda"),
						},
						{
							ID:          "engine-linux-arm64",
							Platform:    "linux/arm64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireManualArchive,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-linux-arm64", "engine", "llama-server", "prism-b12232-f702476"),
							},
							Note: l10n.TR("core.engine_catalog.note.download_extract_register"),
						},
					},
				},
				{
					ID:           "llama-cpp-prism-b10743",
					Version:      "prism-b10743-adfffbe",
					Revision:     "prism-b10743-adfffbe",
					Distribution: "PrismML",
					Channel:      ReleaseStable,
					Recommended:  false,
					ReleaseURL:   "https://github.com/PrismML-Eng/llama.cpp/releases/tag/prism-b10743-adfffbe",
					Builds: []EnginePlatformBuild{
						{
							ID:          "engine-windows-x64",
							Platform:    "windows/amd64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireDirect,
							Profile:     catalogEntryOrPanic("engine-windows-x64").Profile,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-windows-x64", "engine", "llama-server", "prism-b10743-adfffbe"),
							},
						},
						{
							ID:          "engine-windows-cuda-x64",
							Platform:    "windows/amd64",
							Variant:     "CUDA 12.4",
							AcquireMode: EngineAcquireDirect,
							Profile:     winCUDA.Profile,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-windows-cuda-x64", "engine", "llama-server (CUDA 12.4)", "prism-b10743-adfffbe"),
								{
									Role:     "runtime",
									Label:    "CUDA 12.4 (cudart)",
									Version:  "12.4",
									Filename: urlFilename(winCUDA.RuntimeURL),
									URL:      winCUDA.RuntimeURL,
									Bytes:    winCUDA.RuntimeBytes,
									SHA256:   winCUDA.RuntimeSHA256,
								},
							},
							Note: l10n.TR("core.engine_catalog.note.llama_win_cuda"),
						},
					},
				},
			},
		},
	}
}

func upstreamLlamaCppProvider() EngineCatalogProvider {
	b12973URL := "https://github.com/ggml-org/llama.cpp/releases/tag/b12973"
	v100URL := "https://github.com/ggml-org/llama.cpp/releases/tag/v1.0.0"
	b11146URL := "https://github.com/ggml-org/llama.cpp/releases/tag/b11146"
	return StaticEngineProvider{
		Family: EngineFamilyCatalog{
			ID:             "llama-cpp",
			Name:           "llama.cpp",
			Description:    l10n.TR("core.engine_catalog.description.llama_cpp"),
			ModelFormat:    "gguf",
			HomepageURL:    "https://github.com/ggml-org/llama.cpp",
			ReleasesURL:    "https://github.com/ggml-org/llama.cpp/releases",
			SupportsWizard: true,
			Releases: []EngineRelease{
				{
					ID:           "llama-cpp-upstream-b12973",
					Version:      "b12973",
					Revision:     "b12973-59b716523",
					Distribution: "ggml-org",
					Channel:      ReleaseSnapshot,
					Recommended:  true,
					ReleaseURL:   b12973URL,
					Builds: []EnginePlatformBuild{
						{
							ID:          "engine-upstream-b12973-macos-arm64",
							Platform:    "darwin/arm64",
							Variant:     "Metal / CPU",
							AcquireMode: EngineAcquireDirect,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-upstream-b12973-macos-arm64", "engine", "llama-server", "b12973"),
							},
						},
						{
							ID:          "engine-upstream-b12973-macos-x64",
							Platform:    "darwin/amd64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireManualArchive,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-upstream-b12973-macos-x64", "engine", "llama-server", "b12973"),
							},
							Note: l10n.TR("core.engine_catalog.note.download_extract_register"),
						},
						{
							ID:          "engine-upstream-b12973-linux-x64",
							Platform:    "linux/amd64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireDirect,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-upstream-b12973-linux-x64", "engine", "llama-server", "b12973"),
							},
						},
						{
							ID:          "engine-upstream-b12973-linux-cuda-x64",
							Platform:    "linux/amd64",
							Variant:     "CUDA 12.8",
							AcquireMode: EngineAcquireDirect,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-upstream-b12973-linux-cuda-x64", "engine", "llama-server (CUDA 12.8)", "b12973"),
								artifactFromCatalog("runtime-linux-cuda-cudart", "runtime", "CUDA 12.8 (cudart)", "12.8.90"),
								artifactFromCatalog("runtime-linux-cuda-cublas", "runtime", "CUDA 12.8 (cuBLAS)", "12.8.5.5"),
							},
							Note: l10n.TR("core.engine_catalog.note.llama_linux_cuda"),
						},
						{
							ID:          "engine-upstream-b12973-linux-arm64",
							Platform:    "linux/arm64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireManualArchive,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-upstream-b12973-linux-arm64", "engine", "llama-server", "b12973"),
							},
							Note: l10n.TR("core.engine_catalog.note.download_extract_register"),
						},
						{
							ID:          "engine-upstream-b12973-win-x64",
							Platform:    "windows/amd64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireManualArchive,
							Artifacts: []EngineArtifact{
								artifactFromCatalog("engine-upstream-b12973-win-x64", "engine", "llama-server", "b12973"),
							},
							Note: l10n.TR("core.engine_catalog.note.download_extract_register"),
						},
						{
							ID:          "llama-upstream-b12973-win-cuda-x64",
							Platform:    "windows/amd64",
							Variant:     "CUDA 12.4",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "b12973"), Version: "b12973", URL: b12973URL},
							},
							Note: l10n.TR("core.engine_catalog.note.gpu_archive_register"),
						},
					},
				},
				{
					ID:           "llama-cpp-upstream-v1.0.0",
					Version:      "v1.0.0",
					Revision:     "v1.0.0",
					Distribution: "ggml-org",
					Channel:      ReleaseStable,
					Recommended:  false,
					ReleaseURL:   v100URL,
					Builds: []EnginePlatformBuild{
						{
							ID:          "llama-upstream-v1.0.0-macos-arm64",
							Platform:    "darwin/arm64",
							Variant:     "Metal / CPU",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "v1.0.0"), Version: "v1.0.0", URL: v100URL},
							},
							InstallCommand: "brew install llama.cpp",
							Note:           l10n.TR("core.engine_catalog.note.homebrew_or_release_register"),
						},
						{
							ID:          "llama-upstream-v1.0.0-macos-x64",
							Platform:    "darwin/amd64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "v1.0.0"), Version: "v1.0.0", URL: v100URL},
							},
							InstallCommand: "brew install llama.cpp",
							Note:           l10n.TR("core.engine_catalog.note.homebrew_or_release_register"),
						},
						{
							ID:          "llama-upstream-v1.0.0-win-x64",
							Platform:    "windows/amd64",
							Variant:     "CPU / CUDA",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "v1.0.0"), Version: "v1.0.0", URL: v100URL},
							},
							InstallCommand: "irm https://llama.app/install.ps1 | iex",
							Note:           l10n.TR("core.engine_catalog.note.script_or_release_register"),
						},
						{
							ID:          "llama-upstream-v1.0.0-linux-x64",
							Platform:    "linux/amd64",
							Variant:     "CPU / CUDA",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "v1.0.0"), Version: "v1.0.0", URL: v100URL},
							},
							InstallCommand: "curl -LsSf https://llama.app/install.sh | sh",
							Note:           l10n.TR("core.engine_catalog.note.script_or_release_register"),
						},
						{
							ID:          "llama-upstream-v1.0.0-linux-arm64",
							Platform:    "linux/arm64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "v1.0.0"), Version: "v1.0.0", URL: v100URL},
							},
							InstallCommand: "curl -LsSf https://llama.app/install.sh | sh",
						},
					},
				},
				{
					ID:           "llama-cpp-upstream-b11146",
					Version:      "b11146",
					Revision:     "b11146-7fe450e19",
					Distribution: "ggml-org",
					Channel:      ReleaseSnapshot,
					Recommended:  false,
					ReleaseURL:   b11146URL,
					Builds: []EnginePlatformBuild{
						{
							ID:          "llama-upstream-b11146-macos-arm64",
							Platform:    "darwin/arm64",
							Variant:     "Metal / CPU",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "b11146"), Version: "b11146", URL: b11146URL},
							},
							Note: l10n.TR("core.engine_catalog.note.download_and_extract_register"),
						},
						{
							ID:          "llama-upstream-b11146-macos-x64",
							Platform:    "darwin/amd64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "b11146"), Version: "b11146", URL: b11146URL},
							},
							Note: l10n.TR("core.engine_catalog.note.download_and_extract_register"),
						},
						{
							ID:          "llama-upstream-b11146-win-x64",
							Platform:    "windows/amd64",
							Variant:     "CPU / CUDA",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "b11146"), Version: "b11146", URL: b11146URL},
							},
							Note: l10n.TR("core.engine_catalog.note.gpu_archive_register"),
						},
						{
							ID:          "llama-upstream-b11146-linux-x64",
							Platform:    "linux/amd64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "b11146"), Version: "b11146", URL: b11146URL},
							},
							Note: l10n.TR("core.engine_catalog.note.download_and_extract_register"),
						},
						{
							ID:          "llama-upstream-b11146-linux-arm64",
							Platform:    "linux/arm64",
							Variant:     "CPU",
							AcquireMode: EngineAcquireExternalPage,
							Artifacts: []EngineArtifact{
								{Role: "release_page", Label: l10n.TRf("core.engine_catalog.artifact.release_page", "version", "b11146"), Version: "b11146", URL: b11146URL},
							},
						},
					},
				},
			},
		},
	}
}
