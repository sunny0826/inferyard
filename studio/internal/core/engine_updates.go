package core

import (
	"cmp"
	"context"
	"encoding/json"
	"inferyard/studio/internal/core/version"
	"os"
	"path/filepath"
	"strings"
)

type EngineUpdateAction string

const (
	EngineUpdateActionNone     EngineUpdateAction = ""
	EngineUpdateActionDownload EngineUpdateAction = "download"
	EngineUpdateActionManaged  EngineUpdateAction = "managed"
	EngineUpdateActionVenv     EngineUpdateAction = "venv"
	EngineUpdateActionDrawer   EngineUpdateAction = "drawer"
	EngineUpdateActionExternal EngineUpdateAction = "external"
)

type EngineUpdateInfo struct {
	Engine           string             `json:"engine"`
	Family           string             `json:"family,omitempty"`
	InstalledVersion string             `json:"installed_version"`
	LatestVersion    string             `json:"latest_version"`
	ReleaseID        string             `json:"release_id,omitempty"`
	ReleaseVersion   string             `json:"release_version,omitempty"`
	ReleaseURL       string             `json:"release_url,omitempty"`
	DownloadURL      string             `json:"download_url,omitempty"`
	PrebuiltURL      string             `json:"prebuilt_url,omitempty"`
	PrebuiltSHA256   string             `json:"prebuilt_sha256,omitempty"`
	ArchiveSHA256    string             `json:"archive_sha256,omitempty"`
	WheelURLs        []string           `json:"wheel_urls,omitempty"`
	AssetName        string             `json:"asset_name,omitempty"`
	AssetBytes       int64              `json:"asset_bytes,omitempty"`
	Distribution     string             `json:"distribution,omitempty"`
	Variant          string             `json:"variant,omitempty"`
	Source           string             `json:"source,omitempty"`
	Action           EngineUpdateAction `json:"action,omitempty"`
	HintCommand      string             `json:"hint_command,omitempty"`
	LatestInstalled  bool               `json:"latest_installed,omitempty"`
	HasUpdate        bool               `json:"has_update"`
}

func (u EngineUpdateInfo) CanOneClickUpdate() bool {
	return u.HasUpdate && !u.LatestInstalled && (u.Action == EngineUpdateActionDownload ||
		u.Action == EngineUpdateActionManaged ||
		u.Action == EngineUpdateActionVenv)
}

func latestComparableCatalogVersion(family EngineFamilyCatalog, installed, dist, platform string) (latest, releaseID string, hasUpdate, comparable bool) {
	releases := catalogReleasesForUpdate(family, dist, platform)
	var bestVer, bestID string
	for _, rel := range releases {
		ver := strings.TrimSpace(rel.Version)
		if ver == "" || installed == "" {
			continue
		}
		if _, ok := version.CompareEngineVersions(installed, ver); !ok {
			continue
		}
		if bestVer == "" {
			bestVer, bestID = ver, rel.ID
		} else if c, ok2 := version.CompareEngineVersions(bestVer, ver); ok2 && c < 0 {
			bestVer, bestID = ver, rel.ID
		}
	}
	if bestVer != "" {
		c, ok := version.CompareEngineVersions(installed, bestVer)
		return bestVer, bestID, ok && c < 0, true
	}
	for _, rel := range releases {
		if ver := strings.TrimSpace(rel.Version); ver != "" {
			return ver, rel.ID, false, false
		}
	}
	return "", "", false, false
}

func installedVersionFromRegistryEntry(entry registryEntry) string {
	if entry.installation != "" {
		if ver := readInstallationVersion(entry.installation); ver != "" {
			return ver
		}
	} else if entry.path != "" {
		for _, dir := range uniqueCleanPaths([]string{filepath.Dir(entry.path), filepath.Dir(filepath.Dir(entry.path))}) {
			if receipt, ok := readManagedEngineReceipt(dir); ok && strings.TrimSpace(receipt.Version) != "" {
				return strings.TrimSpace(receipt.Version)
			}
		}
	}
	if entry.receipt != "" {
		if raw, err := os.ReadFile(entry.receipt); err == nil {
			var doc struct {
				EngineRelease string `json:"engine_release"`
			}
			if json.Unmarshal(raw, &doc) == nil && strings.TrimSpace(doc.EngineRelease) != "" {
				return strings.TrimSpace(doc.EngineRelease)
			}
		}
	}
	for _, candidate := range []string{entry.displayName, entry.engine.Name} {
		for _, part := range strings.Split(candidate, "·") {
			if seg := strings.TrimSpace(part); version.IsKnownEngineVersion(seg) {
				return seg
			}
		}
	}
	return ""
}

func readInstallationVersion(instPath string) string {
	decl, ok := readInstallationDecl(instPath)
	if !ok {
		return ""
	}
	if v := strings.TrimSpace(decl.Version); v != "" {
		return v
	}
	roots := uniqueCleanPaths([]string{strings.TrimSpace(decl.WorkingDirectory), filepath.Dir(instPath)})
	if decl.Family == "polystrata" {
		for _, root := range roots {
			if ver := readPolystrataReceiptVersion(root); ver != "" {
				return ver
			}
		}
	}
	if decl.Family == "strata" {
		return strataInstalledVersion(roots)
	}
	for _, root := range roots {
		for _, sub := range polystrataBuildJSONSubpaths() {
			if ver := readBuildJSONVersion(filepath.Join(root, sub)); ver != "" {
				return ver
			}
		}
	}
	return ""
}

func venvUpgradeSupported(familyID, platform string) bool {
	return familyID == "mlx-lm" || (familyID == "vllm" && platform != "darwin/arm64" && platform != "darwin/amd64")
}

func catalogDirectArtifactFor(family EngineFamilyCatalog, releaseID, platform string, wantCUDA bool) (string, string, int64, string) {
	for _, rel := range family.Releases {
		if releaseID != "" && rel.ID != releaseID {
			continue
		}
		for i := range rel.Builds {
			b := &rel.Builds[i]
			if (!b.CanDirectDownloadOn(platform) && b.AcquireMode != EngineAcquireManagedSetup) || (b.Platform != platform && b.Platform != "any") {
				continue
			}
			isCUDA := strings.Contains(strings.ToLower(b.Variant), "cuda") || strings.Contains(strings.ToLower(b.Profile), "cuda")
			if family.ID == "llama-cpp" && wantCUDA != isCUDA {
				continue
			}
			if len(b.Artifacts) > 0 {
				a := b.Artifacts[0]
				return a.URL, a.Filename, b.TotalBytes(), rel.ReleaseURL
			}
		}
		return "", "", 0, rel.ReleaseURL
	}
	return "", "", 0, family.ReleasesURL
}

func (s *Service) EngineUpdates() map[string]EngineUpdateInfo {
	checks, reg := s.EngineChecks(), s.registry()
	versionByName := make(map[string]string, len(reg.engines))
	probeCtx := cmp.Or[context.Context](s.ctx, context.Background())
	for _, entry := range reg.engines {
		fam := version.NormalizeCatalogFamilyID(entry.engine.Family, entry.family, entry.engine.Name, entry.path)
		if ver := s.extractInstalledVersion(probeCtx, entry, fam, false); ver != "" {
			versionByName[entry.engine.Name] = ver
		}
	}
	var remote map[string]remoteEngineRelease
	platform := CurrentPlatform()
	if s != nil && s.engineUpdater != nil {
		remote = s.engineUpdater.remoteSnapshot()
		platform = cmp.Or(strings.TrimSpace(s.engineUpdater.opts.Platform), platform)
	}
	updates := evaluateEngineUpdates(reg.engines, versionByName, checks, remote, platform, false, s.detectInstalledVenvPythonMinor("vllm"))
	if s.paths != nil && len(s.paths.ReadOnlyEngines) > 0 {
		for _, entry := range reg.engines {
			if !isReadOnlyEnginePath(entry.rawPath, entry.path, s.paths) {
				continue
			}
			if info, ok := updates[entry.engine.Name]; ok && info.Action == EngineUpdateActionVenv {
				info.Action = EngineUpdateActionDrawer
				updates[entry.engine.Name] = info
			}
		}
	}
	return updates
}

func resolveVLLMRemoteRelease(remote map[string]remoteEngineRelease, platform, pyMinor string) (remoteEngineRelease, bool) {
	canonRem, hasCanon := remote[version.VLLMCacheKey(platform, pyMinor)]
	legacyRem, hasLegacy := remote["vllm"]
	legacyOK := hasLegacy && ((platform == "darwin/arm64" && len(legacyRem.WheelURLs) > 0 && version.WheelsMatchPythonMinor(legacyRem.WheelURLs, pyMinor)) || (platform != "darwin/arm64" && len(legacyRem.WheelURLs) == 0))
	switch {
	case hasCanon && legacyOK && legacyRem.FetchedAt.After(canonRem.FetchedAt):
		return legacyRem, true
	case hasCanon:
		return canonRem, true
	case legacyOK:
		return legacyRem, true
	default:
		return remoteEngineRelease{}, false
	}
}

func evaluateEngineUpdates(
	engines []registryEntry, versionByName map[string]string, checks EngineCheckOverview,
	remote map[string]remoteEngineRelease, platform string, remoteNode bool, defaultVLLMPyMinor string,
) map[string]EngineUpdateInfo {
	out := map[string]EngineUpdateInfo{}
	entryByName := make(map[string]registryEntry, len(engines))
	familyByName := make(map[string]string, len(engines))
	for _, entry := range engines {
		entryByName[entry.engine.Name] = entry
		if fam := version.NormalizeCatalogFamilyID(entry.engine.Family, entry.family, entry.engine.Name, entry.path); fam != "" {
			familyByName[entry.engine.Name] = fam
		}
	}
	catalog := DefaultEngineCatalog()
	evaluate := func(name string, elig EngineEligibility) {
		familyID := version.NormalizeCatalogFamilyID(elig.Family, familyByName[name], name)
		family, ok := catalog.FamilyByID(familyID)
		if familyID == "" || !ok {
			return
		}
		entry, hasEntry := entryByName[name]
		verifiedRelease := ""
		if elig.State == EngineCheckEligible {
			verifiedRelease = strings.TrimSpace(elig.Release)
		}
		candidates := []string{strings.TrimSpace(elig.Version), strings.TrimSpace(versionByName[name]), strings.TrimSpace(entry.engine.Version), verifiedRelease}
		dist, remoteKey := "", familyID
		if familyID == "llama-cpp" {
			instHint := cmp.Or(strings.TrimSpace(versionByName[name]), strings.TrimSpace(entry.engine.Version))
			if remoteNode {
				dist = remoteLlamaDistribution(entry, instHint)
			} else {
				dist = detectLlamaDistribution(entry, instHint, verifiedRelease)
			}
			remoteKey = "llama-cpp:" + dist
		}

		var installed, latest, releaseID string
		var hasUpdate, matched bool
		for _, cand := range candidates {
			if cand == "" {
				continue
			}
			if installed == "" {
				installed = cand
			}
			if l, rID, upd, comparable := latestComparableCatalogVersion(family, cand, dist, platform); comparable {
				installed, latest, releaseID, hasUpdate, matched = cand, l, rID, upd, true
				break
			}
		}
		if !matched {
			latest, releaseID, hasUpdate, _ = latestComparableCatalogVersion(family, installed, dist, platform)
		}

		source, wantCUDA, variant := "catalog", false, ""
		if hasEntry {
			if remoteNode {
				wantCUDA = strings.Contains(strings.ToLower(entry.engine.Distribution), "cuda")
			} else {
				wantCUDA = isCUDAEngineEntry(entry)
			}
		}
		if familyID == "llama-cpp" {
			variant = "cpu"
			if wantCUDA {
				variant = "cuda"
			}
		}
		pyMinor := cmp.Or(version.ParsePythonMinor(entry.engine.Python), strings.TrimSpace(defaultVLLMPyMinor), "12")
		downloadURL, assetName, assetBytes, releaseURL := catalogDirectArtifactFor(family, releaseID, platform, wantCUDA)
		archiveSHA256, prebuiltURL, prebuiltSHA256, installedBackend := "", "", "", ""
		if familyID == "strata" {
			if art, ok := strataTerminalArtifact(platform); ok {
				archiveSHA256 = art.SHA256
			}
		}
		if familyID == "polystrata" {
			if !remoteNode && hasEntry && entry.installation != "" {
				declWorkDir, _ := readPolystrataInstallDirs(entry.installation)
				installedBackend = readPolystrataBackend(cmp.Or(strings.TrimSpace(declWorkDir), filepath.Dir(entry.installation)))
			}
			if spec, hasSpec := defaultPolystrataPrebuilt(platform); hasSpec && installedBackend != "hip" {
				prebuiltURL, prebuiltSHA256 = spec.URL, spec.SHA256
			}
		}
		var wheelURLs []string
		if hasUpdate && familyID == "vllm" && (platform != "darwin/arm64" || pyMinor == "12") {
			wheelURLs = catalogManagedWheelURLs(family, releaseID, platform)
		}

		rem, hasRem := remote[remoteKey]
		if familyID == "vllm" {
			rem, hasRem = resolveVLLMRemoteRelease(remote, platform, pyMinor)
		}
		if hasRem && strings.TrimSpace(rem.Version) != "" && !(familyID == "vllm" && platform == "darwin/arm64" && len(rem.WheelURLs) == 0) {
			llamaAsset, hasLlamaAsset := remoteReleaseAsset{}, false
			if familyID == "llama-cpp" {
				llamaAsset, hasLlamaAsset = matchLlamaReleaseAsset(rem.Assets, platform, wantCUDA)
			}
			isHomebrew := !remoteNode && familyID == "llama-cpp" && hasEntry && isHomebrewEnginePath(resolveEngineExecutablePath(entry))
			if familyID != "llama-cpp" || hasLlamaAsset || isHomebrew {
				remVer := strings.TrimSpace(rem.Version)
				for _, cand := range candidates {
					if cand == "" {
						continue
					}
					c, comparable := version.CompareEngineVersions(cand, remVer)
					if !comparable {
						continue
					}
					preferRemote := !matched
					if !preferRemote && latest != "" {
						if rCmp, ok2 := version.CompareEngineVersions(latest, remVer); ok2 && rCmp <= 0 {
							preferRemote = true
						}
					}
					if preferRemote {
						installed, latest, hasUpdate, source = cand, remVer, c < 0, "remote"
						releaseID = matchingCatalogReleaseID(family, remVer, platform)
						releaseURL = cmp.Or(strings.TrimSpace(rem.ReleaseURL), releaseURL)
						dist = cmp.Or(strings.TrimSpace(rem.Distribution), dist)
						if len(rem.WheelURLs) > 0 && platform == "darwin/arm64" {
							wheelURLs = append([]string(nil), rem.WheelURLs...)
						}
						switch familyID {
						case "llama-cpp":
							downloadURL, assetName, assetBytes = "", "", 0
							if hasLlamaAsset {
								downloadURL, assetName, assetBytes = llamaAsset.URL, llamaAsset.Name, llamaAsset.Bytes
							}
						case "polystrata":
							if releaseID == "" && strings.TrimSpace(rem.DownloadURL) != "" {
								downloadURL, assetName, assetBytes = strings.TrimSpace(rem.DownloadURL), filepath.Base(strings.TrimSpace(rem.DownloadURL)), 0
								prebuiltURL, prebuiltSHA256 = "", ""
								if pb, hasPB := matchPolystrataPrebuiltAsset(rem.Assets, platform, installedBackend); hasPB {
									prebuiltURL, prebuiltSHA256, assetName, assetBytes = pb.URL, pb.SHA256, pb.Name, pb.Bytes
								}
							}
						case "strata":
							archiveSHA256 = ""
							if asset, hasAsset := matchStrataTerminalAsset(rem.Assets, platform); hasAsset {
								downloadURL, assetName, assetBytes, archiveSHA256 = asset.URL, asset.Name, asset.Bytes, asset.SHA256
							}
						}
					}
					break
				}
			}
		}

		info := EngineUpdateInfo{
			Engine: name, Family: familyID, InstalledVersion: installed, LatestVersion: latest,
			ReleaseID: releaseID, ReleaseVersion: latest, ReleaseURL: releaseURL,
			DownloadURL: downloadURL, PrebuiltURL: prebuiltURL, PrebuiltSHA256: prebuiltSHA256, ArchiveSHA256: archiveSHA256,
			WheelURLs: wheelURLs, AssetName: assetName, AssetBytes: assetBytes, Distribution: dist, Variant: variant, Source: source, HasUpdate: hasUpdate,
		}
		info.Action, info.HintCommand = resolveEngineUpdateAction(info, entry, hasEntry, platform, remoteNode)
		out[name] = info
	}

	for name, elig := range checks.Engines {
		evaluate(name, elig)
	}
	for _, entry := range engines {
		if name := entry.engine.Name; name != "" {
			if _, exists := out[name]; !exists {
				evaluate(name, EngineEligibility{Family: entry.engine.Family})
			}
		}
	}
	markSideBySideLatestInstalled(out)
	return out
}

func matchingCatalogReleaseID(family EngineFamilyCatalog, version, platform string) string {
	want := strings.TrimSpace(version)
	if want == "" {
		return ""
	}
	releases := family.Releases
	if strings.TrimSpace(platform) != "" {
		releases = family.ReleasesForPlatform(platform, false)
	}
	for _, rel := range releases {
		if strings.EqualFold(strings.TrimSpace(rel.Version), want) {
			return rel.ID
		}
	}
	return ""
}

func resolveEngineUpdateAction(info EngineUpdateInfo, entry registryEntry, hasEntry bool, platform string, remoteNode bool) (EngineUpdateAction, string) {
	if !info.HasUpdate || info.LatestInstalled {
		return EngineUpdateActionNone, ""
	}
	switch info.Family {
	case "llama-cpp":
		if !remoteNode && hasEntry && isHomebrewEnginePath(resolveEngineExecutablePath(entry)) {
			return EngineUpdateActionDrawer, "brew upgrade llama.cpp"
		}
		if strings.TrimSpace(info.DownloadURL) != "" {
			if platform == "windows/amd64" {
				if catEntry, ok := CatalogEntryByURL(info.DownloadURL); !ok || strings.TrimSpace(catEntry.Profile) == "" {
					return EngineUpdateActionDrawer, ""
				}
			}
			return EngineUpdateActionDownload, ""
		}
	case "polystrata":
		if !remoteNode && strings.TrimSpace(info.DownloadURL) != "" && strings.TrimSpace(info.PrebuiltURL) != "" && isHex64(info.PrebuiltSHA256) {
			return EngineUpdateActionManaged, ""
		}
	case "mlx-lm", "vllm":
		venvReady := hasEntry && ((!remoteNode && venvPythonPath(entry) != "") || (remoteNode && entry.engine.InstallMode == "managed_venv" && entry.engine.Deletable))
		if venvReady && (venvUpgradeSupported(info.Family, platform) || (info.Family == "vllm" && platform == "darwin/arm64" && len(info.WheelURLs) > 0)) {
			return EngineUpdateActionVenv, ""
		}
	case "strata":
		if !remoteNode && strings.TrimSpace(info.DownloadURL) != "" && isHex64(info.ArchiveSHA256) {
			return EngineUpdateActionManaged, ""
		}
	case "lmstudio":
		return EngineUpdateActionExternal, ""
	}
	return EngineUpdateActionDrawer, ""
}
