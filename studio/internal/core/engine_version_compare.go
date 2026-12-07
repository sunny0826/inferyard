package core

import (
	"cmp"
	"context"
	"fmt"
	"inferyard/studio/internal/core/version"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
)

var pythonSiteVersionPattern = regexp.MustCompile(`(?i)python3\.(\d+)`)

func CompareEngineVersions(installed, latest string) (int, bool) {
	return version.CompareEngineVersions(installed, latest)
}

func catalogReleasesForUpdate(family EngineFamilyCatalog, dist, platform string) []EngineRelease {
	releases := family.ReleasesForPlatform(platform, false)
	if len(releases) == 0 {
		releases = family.Releases
	}
	d := strings.TrimSpace(dist)
	if d == "" {
		return releases
	}
	var matched []EngineRelease
	for _, rel := range releases {
		if strings.EqualFold(strings.TrimSpace(rel.Distribution), d) {
			matched = append(matched, rel)
		}
	}
	if len(matched) > 0 {
		return matched
	}
	return releases
}

func remoteLlamaDistribution(entry registryEntry, ver string) string {
	for _, s := range []string{ver, entry.engine.Version, entry.engine.Distribution, entry.path} {
		if strings.Contains(strings.ToLower(s), "prism") {
			return "PrismML"
		}
	}
	return "ggml-org"
}

func engineUpdateGroupKey(name string, info EngineUpdateInfo) string {
	k := cmp.Or(info.Family, info.Engine)
	if info.Distribution != "" {
		k += ":" + info.Distribution
	}
	if info.Variant != "" {
		k += ":" + info.Variant
	}
	if info.Action == EngineUpdateActionVenv {
		k += ":venv:" + name
	}
	return k
}

func engineUpdateAtLatest(info EngineUpdateInfo) bool {
	if strings.TrimSpace(info.InstalledVersion) == "" || strings.TrimSpace(info.LatestVersion) == "" {
		return false
	}
	c, ok := version.CompareEngineVersions(info.InstalledVersion, info.LatestVersion)
	return ok && c >= 0
}

func countUpdatableEngineTargets(updates map[string]EngineUpdateInfo) int {
	if len(updates) == 0 {
		return 0
	}
	type groupState struct{ hasUpdate, hasCurrent bool }
	groups := map[string]groupState{}
	for name, info := range updates {
		key := engineUpdateGroupKey(name, info)
		st := groups[key]
		if info.HasUpdate {
			st.hasUpdate = true
		} else if engineUpdateAtLatest(info) {
			st.hasCurrent = true
		}
		groups[key] = st
	}
	count := 0
	for _, st := range groups {
		if st.hasUpdate && !st.hasCurrent {
			count++
		}
	}
	return count
}

func markSideBySideLatestInstalled(updates map[string]EngineUpdateInfo) {
	covered := map[string]bool{}
	for name, info := range updates {
		if !info.HasUpdate && engineUpdateAtLatest(info) {
			covered[engineUpdateGroupKey(name, info)] = true
		}
	}
	for name, info := range updates {
		if info.HasUpdate && info.Action != EngineUpdateActionVenv && covered[engineUpdateGroupKey(name, info)] {
			info.LatestInstalled, info.Action = true, EngineUpdateActionNone
			updates[name] = info
		}
	}
}

func mergeRemoteEngineRelease(prev remoteEngineRelease, hasPrev bool, next remoteEngineRelease) remoteEngineRelease {
	if !hasPrev || !strings.EqualFold(strings.TrimSpace(prev.Version), strings.TrimSpace(next.Version)) || len(prev.Assets) == 0 {
		return next
	}
	seen := make(map[string]struct{}, len(next.Assets))
	merged := make([]remoteReleaseAsset, 0, len(next.Assets)+len(prev.Assets))
	add := func(list []remoteReleaseAsset, dedup bool) {
		for _, a := range list {
			if a.URL != "" {
				if dedup {
					if _, ok := seen[a.URL]; ok {
						continue
					}
				}
				seen[a.URL] = struct{}{}
			}
			merged = append(merged, a)
		}
	}
	add(next.Assets, false)
	add(prev.Assets, true)
	next.Assets = merged
	return next
}

func catalogManagedWheelURLs(family EngineFamilyCatalog, releaseID, platform string) []string {
	for _, rel := range family.Releases {
		if releaseID != "" && rel.ID != releaseID {
			continue
		}
		for _, b := range rel.Builds {
			if b.CanManagedVenvInstallOn(platform) && b.ManagedSpec != nil && len(b.ManagedSpec.WheelURLs) > 0 {
				return append([]string(nil), b.ManagedSpec.WheelURLs...)
			}
		}
	}
	return nil
}

func (s *Service) detectInstalledVenvPythonMinor(familyID string) string {
	for _, entry := range s.registry().engines {
		if version.NormalizeCatalogFamilyID(entry.engine.Family, entry.family, entry.engine.Name, entry.path) != familyID {
			continue
		}
		if venvRoot := venvRootFromEntry(entry); venvRoot != "" {
			for _, siteDir := range venvSitePackagesDirs(venvRoot) {
				if m := pythonSiteVersionPattern.FindStringSubmatch(filepath.ToSlash(siteDir)); len(m) >= 2 && m[1] != "" {
					return m[1]
				}
			}
		}
	}
	return "12"
}

func matchMacOSVLLMWheel(assets []remoteReleaseAsset, wantMetal bool, pyMinor string) (remoteReleaseAsset, bool) {
	minorStr, targetMinor := version.DefaultPyMinor(pyMinor)
	prefix := "vllm-"
	if wantMetal {
		prefix = "vllm_metal-"
	}
	cpTag := "cp3" + minorStr + "-"
	var exactCP, abi3 []remoteReleaseAsset
	for _, a := range assets {
		lower := strings.ToLower(strings.TrimSpace(a.Name))
		if !strings.HasPrefix(lower, prefix) || !strings.Contains(lower, "macosx_") || !strings.HasSuffix(lower, "_arm64.whl") {
			continue
		}
		if strings.Contains(lower, cpTag) {
			exactCP = append(exactCP, a)
		} else if version.ABI3WheelCompatible(lower, targetMinor) {
			abi3 = append(abi3, a)
		}
	}
	if len(exactCP) > 0 {
		return exactCP[0], true
	}
	if len(abi3) > 0 {
		return abi3[0], true
	}
	return remoteReleaseAsset{}, false
}

func (m *engineUpdateManager) fetchDarwinVLLMRelease(ctx context.Context, client *http.Client, key, pyMinor string) (remoteEngineRelease, error) {
	minorStr, _ := version.DefaultPyMinor(pyMinor)
	vllmRel, err := m.fetchGitHubRelease(ctx, client, key, "vllm", "GitHub", "vllm-project/vllm", false, "darwin/arm64", minorStr)
	if err != nil {
		return remoteEngineRelease{}, err
	}
	metalRel, err := m.fetchGitHubRelease(ctx, client, key+":metal", "vllm", "GitHub", "vllm-project/vllm-metal", false, "darwin/arm64", minorStr)
	if err != nil {
		return remoteEngineRelease{}, err
	}
	vVer := strings.TrimPrefix(strings.TrimSpace(vllmRel.Version), "v")
	mVer := strings.TrimPrefix(strings.TrimSpace(metalRel.Version), "v")
	if vVer == "" || !strings.EqualFold(vVer, mVer) {
		return remoteEngineRelease{}, fmt.Errorf("vllm (%s) and vllm-metal (%s) tag mismatch", vllmRel.Version, metalRel.Version)
	}
	coreWheel, okCore := matchMacOSVLLMWheel(vllmRel.Assets, false, minorStr)
	metalWheel, okMetal := matchMacOSVLLMWheel(metalRel.Assets, true, minorStr)
	if !okCore || !okMetal {
		return remoteEngineRelease{}, fmt.Errorf("missing macOS arm64 wheels for vllm %s (cp3%s)", vllmRel.Version, minorStr)
	}
	vllmRel.Distribution = "GitHub"
	vllmRel.WheelURLs = []string{coreWheel.URL, metalWheel.URL}
	return vllmRel, nil
}
