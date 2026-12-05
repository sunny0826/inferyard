package core

import (
	"context"
	"encoding/json"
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
	var bestComparable, bestReleaseID string
	for _, rel := range releases {
		ver := strings.TrimSpace(rel.Version)
		if ver == "" {
			continue
		}
		if installed != "" {
			if _, ok := compareEngineVersions(installed, ver); ok {
				if bestComparable == "" {
					bestComparable = ver
					bestReleaseID = rel.ID
				} else if cmp, ok2 := compareEngineVersions(bestComparable, ver); ok2 && cmp < 0 {
					bestComparable = ver
					bestReleaseID = rel.ID
				}
			}
		}
	}
	if bestComparable != "" {
		cmp, ok := compareEngineVersions(installed, bestComparable)
		return bestComparable, bestReleaseID, ok && cmp < 0, true
	}
	for _, rel := range releases {
		ver := strings.TrimSpace(rel.Version)
		if ver != "" {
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
			seg := strings.TrimSpace(part)
			if seg == "" {
				continue
			}
			if _, ok := parseSemverVersion(seg); ok {
				return seg
			}
			if _, ok := parseBuildVersion(seg); ok {
				return seg
			}
		}
	}
	return ""
}

func readInstallationVersion(instPath string) string {
	raw, err := installationBytes(instPath)
	if err != nil {
		return ""
	}
	var decl struct {
		Family           string `json:"family"`
		Version          string `json:"version"`
		WorkingDirectory string `json:"working_directory"`
	}
	if json.Unmarshal(raw, &decl) != nil {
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
		// The engine component BUILD.json carries a Terminal build number, not the Strata release.
		return strataInstalledVersion(roots)
	}
	subpaths := polystrataBuildJSONSubpaths()
	for _, root := range roots {
		for _, sub := range subpaths {
			if ver := readBuildJSONVersion(filepath.Join(root, sub)); ver != "" {
				return ver
			}
		}
	}
	return ""
}

func venvUpgradeSupported(familyID, platform string) bool {
	switch familyID {
	case "mlx-lm":
		return true
	case "vllm":
		return platform != "darwin/arm64" && platform != "darwin/amd64"
	default:
		return false
	}
}

func catalogDirectArtifactFor(family EngineFamilyCatalog, releaseID, platform string, wantCUDA bool) (string, string, int64, string) {
	for _, rel := range family.Releases {
		if releaseID != "" && rel.ID != releaseID {
			continue
		}
		for i := range rel.Builds {
			b := &rel.Builds[i]
			if !b.CanDirectDownloadOn(platform) && b.AcquireMode != EngineAcquireManagedSetup {
				continue
			}
			if b.Platform != platform && b.Platform != "any" {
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

// EngineUpdates compares locally checked/registered engine versions against cached upstream
// releases and the built-in engine catalog, reporting update availability and actionable modes.
func (s *Service) EngineUpdates() map[string]EngineUpdateInfo {
	checks := s.EngineChecks()
	reg := s.registry()

	versionByName := make(map[string]string, len(reg.engines))
	for _, entry := range reg.engines {
		fam := normalizeCatalogFamilyID(entry.engine.Family, entry.family, entry.engine.Name, entry.path)
		if ver := s.extractInstalledVersion(context.Background(), entry, fam, false); ver != "" {
			versionByName[entry.engine.Name] = ver
		}
	}

	var remote map[string]remoteEngineRelease
	platform := CurrentPlatform()
	if s != nil && s.engineUpdater != nil {
		remote = s.engineUpdater.remoteSnapshot()
		if strings.TrimSpace(s.engineUpdater.opts.Platform) != "" {
			platform = s.engineUpdater.opts.Platform
		}
	}
	return evaluateEngineUpdates(reg.engines, versionByName, checks, remote, platform, false, s.detectInstalledVenvPythonMinor("vllm"))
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
		if fam := normalizeCatalogFamilyID(entry.engine.Family, entry.family, entry.engine.Name, entry.path); fam != "" {
			familyByName[entry.engine.Name] = fam
		}
	}
	catalog := DefaultEngineCatalog()
	evaluate := func(name string, elig EngineEligibility) {
		familyID := normalizeCatalogFamilyID(elig.Family, familyByName[name], name)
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
			instHint := strings.TrimSpace(versionByName[name])
			if instHint == "" {
				instHint = strings.TrimSpace(entry.engine.Version)
			}
			if remoteNode {
				dist = remoteLlamaDistribution(entry, instHint)
			} else {
				dist = detectLlamaDistribution(entry, instHint, verifiedRelease)
			}
			remoteKey = "llama-cpp:" + dist
		}

		// 1. Evaluate catalog baseline.
		var installed, latest, releaseID string
		var hasUpdate, matched bool
		for _, cand := range candidates {
			if cand == "" {
				continue
			}
			if installed == "" {
				installed = cand
			}
			l, rID, upd, comparable := latestComparableCatalogVersion(family, cand, dist, platform)
			if comparable {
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
		pyMinor := parsePythonMinor(entry.engine.Python)
		if pyMinor == "" {
			pyMinor = strings.TrimSpace(defaultVLLMPyMinor)
		}
		if pyMinor == "" {
			pyMinor = "12"
		}
		downloadURL, assetName, assetBytes, releaseURL := catalogDirectArtifactFor(family, releaseID, platform, wantCUDA)
		archiveSHA256 := ""
		if familyID == "strata" {
			if art, ok := strataTerminalArtifact(platform); ok {
				archiveSHA256 = art.SHA256
			}
		}
		prebuiltURL, prebuiltSHA256 := "", ""
		installedBackend := ""
		if familyID == "polystrata" {
			if !remoteNode && hasEntry && entry.installation != "" {
				declWorkDir, _ := readPolystrataInstallDirs(entry.installation)
				instDir := strings.TrimSpace(declWorkDir)
				if instDir == "" {
					instDir = filepath.Dir(entry.installation)
				}
				installedBackend = readPolystrataBackend(instDir)
			}
			if spec, hasSpec := defaultPolystrataPrebuilt(platform); hasSpec && installedBackend != "hip" {
				prebuiltURL, prebuiltSHA256 = spec.URL, spec.SHA256
			}
		}
		var wheelURLs []string
		if hasUpdate && familyID == "vllm" && (platform != "darwin/arm64" || pyMinor == "12") {
			wheelURLs = catalogManagedWheelURLs(family, releaseID, platform)
		}

		// 2. Overlay remote upstream release when available and comparable.
		rem, ok := remote[remoteKey]
		if familyID == "vllm" {
			canonKey := vllmCacheKey(platform, pyMinor)
			canonRem, hasCanon := remote[canonKey]
			legacyRem, hasLegacy := remote["vllm"]
			legacyCompatible := hasLegacy && ((platform == "darwin/arm64" && len(legacyRem.WheelURLs) > 0 && wheelsMatchPythonMinor(legacyRem.WheelURLs, pyMinor)) || (platform != "darwin/arm64" && len(legacyRem.WheelURLs) == 0))
			switch {
			case hasCanon && legacyCompatible && legacyRem.FetchedAt.After(canonRem.FetchedAt):
				rem, ok = legacyRem, true
			case hasCanon:
				rem, ok = canonRem, true
			case legacyCompatible:
				rem, ok = legacyRem, true
			default:
				rem, ok = remoteEngineRelease{}, false
			}
		}
		if ok && strings.TrimSpace(rem.Version) != "" && !(familyID == "vllm" && platform == "darwin/arm64" && len(rem.WheelURLs) == 0) {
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
					cmp, comparable := compareEngineVersions(cand, remVer)
					if !comparable {
						continue
					}
					preferRemote := !matched
					if !preferRemote && latest != "" {
						if rCmp, ok2 := compareEngineVersions(latest, remVer); ok2 && rCmp <= 0 {
							preferRemote = true
						}
					}
					if preferRemote {
						installed, latest, hasUpdate, source = cand, remVer, cmp < 0, "remote"
						releaseID = matchingCatalogReleaseID(family, remVer, platform)
						if strings.TrimSpace(rem.ReleaseURL) != "" {
							releaseURL = strings.TrimSpace(rem.ReleaseURL)
						}
						if strings.TrimSpace(rem.Distribution) != "" {
							dist = strings.TrimSpace(rem.Distribution)
						}
						if len(rem.WheelURLs) > 0 && platform == "darwin/arm64" {
							wheelURLs = append([]string(nil), rem.WheelURLs...)
						}
						if familyID == "llama-cpp" {
							if hasLlamaAsset {
								downloadURL, assetName, assetBytes = llamaAsset.URL, llamaAsset.Name, llamaAsset.Bytes
							} else {
								downloadURL, assetName, assetBytes = "", "", 0
							}
						} else if familyID == "polystrata" && releaseID == "" && strings.TrimSpace(rem.DownloadURL) != "" {
							downloadURL, assetName, assetBytes = strings.TrimSpace(rem.DownloadURL), filepath.Base(strings.TrimSpace(rem.DownloadURL)), 0
							if pb, hasPB := matchPolystrataPrebuiltAsset(rem.Assets, platform, installedBackend); hasPB {
								prebuiltURL, prebuiltSHA256, assetName, assetBytes = pb.URL, pb.SHA256, pb.Name, pb.Bytes
							} else {
								prebuiltURL, prebuiltSHA256 = "", ""
							}
						} else if familyID == "strata" {
							// Only a release that ships a Terminal archive for this platform is a one-click upgrade;
							// a tag seen without its assets (for example after GitHub rate limiting) must not reuse the old archive.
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
			DownloadURL: downloadURL, PrebuiltURL: prebuiltURL, PrebuiltSHA256: prebuiltSHA256,
			ArchiveSHA256: archiveSHA256,
			WheelURLs:     wheelURLs, AssetName: assetName,
			AssetBytes: assetBytes, Distribution: dist, Variant: variant, Source: source, HasUpdate: hasUpdate,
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
		return EngineUpdateActionDrawer, ""
	case "polystrata":
		if !remoteNode && strings.TrimSpace(info.DownloadURL) != "" && strings.TrimSpace(info.PrebuiltURL) != "" && isHex64(info.PrebuiltSHA256) {
			return EngineUpdateActionManaged, ""
		}
		return EngineUpdateActionDrawer, ""
	case "mlx-lm", "vllm":
		venvReady := hasEntry && ((!remoteNode && venvPythonPath(entry) != "") || (remoteNode && entry.engine.InstallMode == "managed_venv" && entry.engine.Deletable))
		if venvReady && (venvUpgradeSupported(info.Family, platform) || (info.Family == "vllm" && platform == "darwin/arm64" && len(info.WheelURLs) > 0)) {
			return EngineUpdateActionVenv, ""
		}
		return EngineUpdateActionDrawer, ""
	case "strata":
		if !remoteNode && strings.TrimSpace(info.DownloadURL) != "" && isHex64(info.ArchiveSHA256) {
			return EngineUpdateActionManaged, ""
		}
		return EngineUpdateActionDrawer, ""
	case "lmstudio":
		return EngineUpdateActionExternal, ""
	default:
		return EngineUpdateActionDrawer, ""
	}
}
