package core

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	buildVersionPattern      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])b(\d{3,})(?:[^0-9]|$)`)
	semverVersionPattern     = regexp.MustCompile(`(?i)^v?(\d+)\.(\d+)(?:\.(\d+))?(?:-([0-9a-zA-Z.-]+))?(?:\.post(\d+))?(?:\+[0-9a-zA-Z.-]+)?$`)
	pythonSiteVersionPattern = regexp.MustCompile(`(?i)python3\.(\d+)`)
)

type parsedSemver struct {
	major, minor, patch int
	pre                 string
	post                int
}

type semver = parsedSemver

func (v parsedSemver) string() string { return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch) }

func parseSemver(raw string) (semver, bool) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if trimmed == "" || strings.Count(trimmed, ".") != 2 || strings.ContainsAny(trimmed, "-+") {
		return semver{}, false
	}
	v, ok := parseSemverVersion(trimmed)
	if !ok || v.pre != "" || v.post != 0 {
		return semver{}, false
	}
	return v, true
}

func compareSemver(a, b semver) int {
	return cmp.Or(cmp.Compare(a.major, b.major), cmp.Compare(a.minor, b.minor), cmp.Compare(a.patch, b.patch))
}

func parseBuildVersion(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if _, ok := parseSemverVersion(s); ok {
		return 0, false
	}
	m := buildVersionPattern.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil && n > 0
}

func parseSemverVersion(raw string) (parsedSemver, bool) {
	m := semverVersionPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) < 3 {
		return parsedSemver{}, false
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	patch, post := 0, 0
	var err3, err4 error
	if m[3] != "" {
		patch, err3 = strconv.Atoi(m[3])
	}
	if len(m) > 5 && m[5] != "" {
		post, err4 = strconv.Atoi(m[5])
	}
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || major < 0 || minor < 0 || patch < 0 || post < 0 {
		return parsedSemver{}, false
	}
	return parsedSemver{major: major, minor: minor, patch: patch, pre: m[4], post: post}, true
}

func isKnownEngineVersion(s string) bool {
	if _, ok := parseSemverVersion(s); ok {
		return true
	}
	_, ok := parseBuildVersion(s)
	return ok
}

func CompareEngineVersions(installed, latest string) (int, bool) {
	return compareEngineVersions(installed, latest)
}

func compareEngineVersions(installed, latest string) (int, bool) {
	if a, ok := parseSemverVersion(installed); ok {
		b, okB := parseSemverVersion(latest)
		if !okB {
			return 0, false
		}
		return compareEngineSemver(a, b)
	}
	if a, ok := parseBuildVersion(installed); ok {
		b, okB := parseBuildVersion(latest)
		if !okB {
			return 0, false
		}
		return cmp.Compare(a, b), true
	}
	return 0, false
}

func compareEngineSemver(a, b parsedSemver) (int, bool) {
	if c := compareSemver(a, b); c != 0 {
		return c, true
	}
	if a.pre != b.pre {
		if a.pre == "" {
			return 1, true
		}
		if b.pre == "" {
			return -1, true
		}
		if c, ok := comparePrerelease(a.pre, b.pre); !ok || c != 0 {
			return c, ok
		}
	}
	return cmp.Compare(a.post, b.post), true
}

func comparePrerelease(a, b string) (int, bool) {
	partsA, partsB := strings.Split(strings.ToLower(a), "."), strings.Split(strings.ToLower(b), ".")
	for i := range min(len(partsA), len(partsB)) {
		if partsA[i] == partsB[i] {
			continue
		}
		numA, errA := strconv.Atoi(partsA[i])
		numB, errB := strconv.Atoi(partsB[i])
		if errA == nil && errB == nil {
			return cmp.Compare(numA, numB), true
		}
		return 0, false
	}
	return cmp.Compare(len(partsA), len(partsB)), true
}

func normalizeCatalogFamilyID(candidates ...string) string {
	for _, raw := range candidates {
		lower := strings.ToLower(strings.TrimSpace(raw))
		if lower == "" {
			continue
		}
		switch {
		case lower == "llama-cpp" || lower == "llama.cpp" || lower == "llama_cpp" || strings.Contains(lower, "llama"):
			return "llama-cpp"
		case strings.Contains(lower, "polystrata"):
			return "polystrata"
		case strings.Contains(lower, "strata"):
			return "strata"
		case strings.Contains(lower, "mlx"):
			return "mlx-lm"
		case strings.Contains(lower, "vllm"):
			return "vllm"
		case lower == "lm studio" || lower == "lm-studio" || strings.Contains(lower, "lmstudio"):
			return "lmstudio"
		}
	}
	return ""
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

func defaultPyMinor(raw string) (string, int) {
	s := cmp.Or(strings.TrimSpace(raw), "12")
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		n = 12
	}
	return s, n
}

func vllmCacheKey(platform, pyMinor string) string {
	if platform == "darwin/arm64" {
		s, _ := defaultPyMinor(pyMinor)
		return "vllm:darwin/arm64:cp3" + s
	}
	return "vllm:pypi"
}

func parsePythonMinor(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "3.") {
		return ""
	}
	rest := strings.TrimPrefix(trimmed, "3.")
	if idx := strings.IndexByte(rest, '.'); idx > 0 {
		rest = rest[:idx]
	}
	if rest == "" {
		return ""
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return rest
}

func abi3WheelCompatible(lowerName string, targetMinor int) bool {
	idx := strings.Index(lowerName, "-abi3-")
	if idx < 0 {
		return false
	}
	prefix := lowerName[:idx]
	cpIdx := strings.LastIndex(prefix, "cp3")
	if cpIdx < 0 {
		return false
	}
	n, err := strconv.Atoi(prefix[cpIdx+3:])
	return err == nil && n > 0 && n <= targetMinor
}

func wheelsMatchPythonMinor(urls []string, pyMinor string) bool {
	if len(urls) == 0 {
		return false
	}
	minorStr, targetMinor := defaultPyMinor(pyMinor)
	cpDash, cpDot := "cp3"+minorStr+"-", "cp3"+minorStr+"."
	for _, u := range urls {
		lower := strings.ToLower(strings.TrimSpace(u))
		if !strings.Contains(lower, cpDash) && !strings.Contains(lower, cpDot) && !abi3WheelCompatible(lower, targetMinor) {
			return false
		}
	}
	return true
}

func remoteLlamaDistribution(entry registryEntry, version string) string {
	for _, s := range []string{version, entry.engine.Version, entry.engine.Distribution, entry.path} {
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
	c, ok := compareEngineVersions(info.InstalledVersion, info.LatestVersion)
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
		if normalizeCatalogFamilyID(entry.engine.Family, entry.family, entry.engine.Name, entry.path) != familyID {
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
	minorStr, targetMinor := defaultPyMinor(pyMinor)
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
		} else if abi3WheelCompatible(lower, targetMinor) {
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
	minorStr, _ := defaultPyMinor(pyMinor)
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
