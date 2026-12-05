package core

import (
	"inferyard/studio/internal/l10n"
	"strings"
)

const (
	StrataCatalogVersion  = "v0.2.26"
	strataCatalogHomepage = "https://github.com/Niko1221/Strata"
	strataCatalogReleases = "https://github.com/Niko1221/Strata/releases"
	strataCatalogTagURL   = "https://github.com/Niko1221/Strata/releases/tag/v0.2.26"
	strataCatalogDownload = "https://github.com/Niko1221/Strata/releases/download/v0.2.26/"
)

// strataPinnedTerminals mirrors the CLI's pinned official Terminal archives per platform.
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

func strataTerminalBuild(platform, variantKey, noteKey string) EnginePlatformBuild {
	artifact, ok := strataPinnedTerminals[platform]
	if !ok {
		artifact = EngineArtifact{}
	}
	artifact.Label = l10n.TR("core.engine_catalog.artifact.strata_terminal")
	artifact.URL = strataCatalogDownload + artifact.Filename
	feed := EngineArtifact{
		Role: "update_feed", Label: l10n.TR("core.engine_catalog.artifact.strata_feed"),
		Version: StrataCatalogVersion, Filename: "strata-feed.json", URL: strataCatalogDownload + "strata-feed.json",
	}
	artifacts := []EngineArtifact{}
	if ok {
		artifacts = append(artifacts, artifact, feed)
	}
	return EnginePlatformBuild{
		ID: "engine-strata-" + strings.ReplaceAll(platform, "/", "-"), Platform: platform,
		Variant:        l10n.TR(variantKey),
		AcquireMode:    EngineAcquireManagedSetup,
		Artifacts:      artifacts,
		InstallCommand: "inferyard engine prepare-strata --out ./strata",
		Note:           l10n.TR(noteKey),
	}
}

func strataProvider() EngineCatalogProvider {
	return StaticEngineProvider{
		Family: EngineFamilyCatalog{
			ID:             "strata",
			Name:           "Strata",
			Description:    l10n.TR("core.engine_catalog.description.strata"),
			ModelFormat:    "strata",
			HomepageURL:    strataCatalogHomepage,
			ReleasesURL:    strataCatalogReleases,
			SupportsWizard: true,
			ExternalApp:    false,
			Releases: []EngineRelease{
				{
					ID:           "strata-v0.2.26",
					Version:      StrataCatalogVersion,
					Revision:     StrataCatalogVersion,
					Distribution: "Niko1221",
					Channel:      ReleaseStable,
					Recommended:  true,
					ReleaseURL:   strataCatalogTagURL,
					Builds: []EnginePlatformBuild{
						strataTerminalBuild("darwin/arm64", "core.engine_catalog.variant.strata_macos", "core.engine_catalog.note.strata_macos"),
						strataTerminalBuild("linux/amd64", "core.engine_catalog.variant.strata_linux", "core.engine_catalog.note.strata_linux"),
						strataTerminalBuild("windows/amd64", "core.engine_catalog.variant.strata_windows", "core.engine_catalog.note.strata_win"),
					},
				},
			},
		},
	}
}
