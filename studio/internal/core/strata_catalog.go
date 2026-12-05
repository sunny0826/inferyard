package core

import (
	"inferyard/studio/internal/l10n"
	"strings"
)

const (
	strataCatalogVersion  = "v0.2.26"
	strataCatalogHomepage = "https://github.com/Niko1221/Strata"
	strataCatalogReleases = "https://github.com/Niko1221/Strata/releases"
	strataCatalogTagURL   = "https://github.com/Niko1221/Strata/releases/tag/v0.2.26"
	strataCatalogDownload = "https://github.com/Niko1221/Strata/releases/download/v0.2.26/"
)

func strataCatalogArtifact(role, labelKey, filename string, size int64, sha string) EngineArtifact {
	return EngineArtifact{
		Role: role, Label: l10n.TR(labelKey), Version: strataCatalogVersion,
		Filename: filename, URL: strataCatalogDownload + filename, Bytes: size, SHA256: sha,
	}
}

func strataProvider() EngineCatalogProvider {
	mac := strataCatalogArtifact(
		"installer", "core.engine_catalog.artifact.strata_macos_installer",
		"Strata-0.2.26-macos-arm64.dmg", 153715531,
		"a6ece5facc9b8d46c77ed753eb51f477daa2fc432609072595fb8ee4c236f41e",
	)
	linux := strataCatalogArtifact(
		"installer", "core.engine_catalog.artifact.strata_linux_installer",
		"Strata-0.2.26-linux-x86_64.AppImage", 294115832,
		"0343491ed519fe80641e920e47392ea07f683ec3f20b9e65db79839922095731",
	)
	windows := strataCatalogArtifact(
		"installer", "core.engine_catalog.artifact.strata_windows_installer",
		"Strata-0.2.26-windows-x64-setup.exe", 102881156,
		"19c9a08eca463d54180ca51b20986f3de06a6fd220cb35c818865f43d79b78f3",
	)
	feed := strataCatalogArtifact(
		"update_feed", "core.engine_catalog.artifact.strata_feed",
		"strata-feed.json", 56863,
		"b9b8479f77d4ece0be52cac0b979999350dea402e5a1e268745b1fcf3e1b1054",
	)
	feedURL := strings.TrimSuffix(strataCatalogDownload, "/")
	unixInstall := "STRATA_FEED=" + feedURL + " curl -fsSL " + strataCatalogDownload + "install.sh | bash"
	windowsInstall := "powershell -ExecutionPolicy Bypass -Command \"$env:STRATA_FEED=" + feedURL + "; iwr -useb " + strataCatalogDownload + "install.ps1 | iex\""
	return StaticEngineProvider{
		Family: EngineFamilyCatalog{
			ID:             "strata",
			Name:           "Strata",
			Description:    l10n.TR("core.engine_catalog.description.strata"),
			ModelFormat:    "strata",
			HomepageURL:    strataCatalogHomepage,
			ReleasesURL:    strataCatalogReleases,
			SupportsWizard: true,
			ExternalApp:    true,
			Releases: []EngineRelease{
				{
					ID:           "strata-v0.2.26",
					Version:      strataCatalogVersion,
					Revision:     strataCatalogVersion,
					Distribution: "Niko1221",
					Channel:      ReleaseStable,
					Recommended:  true,
					ReleaseURL:   strataCatalogTagURL,
					Builds: []EnginePlatformBuild{
						{
							ID: "engine-strata-macos-arm64", Platform: "darwin/arm64",
							Variant:        l10n.TR("core.engine_catalog.variant.strata_macos"),
							AcquireMode:    EngineAcquireExternalPage,
							Artifacts:      []EngineArtifact{mac, feed},
							InstallCommand: unixInstall,
							Note:           l10n.TR("core.engine_catalog.note.strata_official_installer"),
						},
						{
							ID: "engine-strata-linux-x64", Platform: "linux/amd64",
							Variant:        l10n.TR("core.engine_catalog.variant.strata_linux"),
							AcquireMode:    EngineAcquireExternalPage,
							Artifacts:      []EngineArtifact{linux, feed},
							InstallCommand: unixInstall,
							Note:           l10n.TR("core.engine_catalog.note.strata_official_installer"),
						},
						{
							ID: "engine-strata-windows-x64", Platform: "windows/amd64",
							Variant:        l10n.TR("core.engine_catalog.variant.strata_windows"),
							AcquireMode:    EngineAcquireExternalPage,
							Artifacts:      []EngineArtifact{windows, feed},
							InstallCommand: windowsInstall,
							Note:           l10n.TR("core.engine_catalog.note.strata_official_installer"),
						},
					},
				},
			},
		},
	}
}
