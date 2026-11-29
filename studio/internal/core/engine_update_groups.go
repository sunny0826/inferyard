package core

import (
	"strconv"
	"strings"
)

func vllmCacheKey(platform, pyMinor string) string {
	if platform == "darwin/arm64" {
		if strings.TrimSpace(pyMinor) == "" {
			pyMinor = "12"
		}
		return "vllm:darwin/arm64:cp3" + strings.TrimSpace(pyMinor)
	}
	return "vllm:pypi"
}

func parsePythonMinor(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "3.") {
		rest := strings.TrimPrefix(trimmed, "3.")
		if idx := strings.IndexByte(rest, '.'); idx > 0 {
			rest = rest[:idx]
		}
		if rest != "" {
			for _, r := range rest {
				if r < '0' || r > '9' {
					return ""
				}
			}
			return rest
		}
	}
	return ""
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
	if strings.TrimSpace(pyMinor) == "" {
		pyMinor = "12"
	}
	targetMinor, err := strconv.Atoi(strings.TrimSpace(pyMinor))
	if err != nil || targetMinor <= 0 {
		targetMinor = 12
	}
	cpTagDash := "cp3" + strings.TrimSpace(pyMinor) + "-"
	cpTagDot := "cp3" + strings.TrimSpace(pyMinor) + "."
	for _, u := range urls {
		lower := strings.ToLower(strings.TrimSpace(u))
		if !strings.Contains(lower, cpTagDash) && !strings.Contains(lower, cpTagDot) && !abi3WheelCompatible(lower, targetMinor) {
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
	k := info.Family
	if k == "" {
		k = info.Engine
	}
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

func countUpdatableEngineTargets(updates map[string]EngineUpdateInfo) int {
	if len(updates) == 0 {
		return 0
	}
	type groupState struct {
		hasUpdate  bool
		hasCurrent bool
	}
	groups := map[string]groupState{}
	for name, info := range updates {
		key := engineUpdateGroupKey(name, info)
		st := groups[key]
		if info.HasUpdate {
			st.hasUpdate = true
		} else if strings.TrimSpace(info.InstalledVersion) != "" && strings.TrimSpace(info.LatestVersion) != "" {
			if cmp, ok := compareEngineVersions(info.InstalledVersion, info.LatestVersion); ok && cmp >= 0 {
				st.hasCurrent = true
			}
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
		if !info.HasUpdate && strings.TrimSpace(info.InstalledVersion) != "" && strings.TrimSpace(info.LatestVersion) != "" {
			if cmp, ok := compareEngineVersions(info.InstalledVersion, info.LatestVersion); ok && cmp >= 0 {
				covered[engineUpdateGroupKey(name, info)] = true
			}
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
	for _, a := range next.Assets {
		merged = append(merged, a)
		if a.URL != "" {
			seen[a.URL] = struct{}{}
		}
	}
	for _, a := range prev.Assets {
		if a.URL != "" {
			if _, ok := seen[a.URL]; ok {
				continue
			}
			seen[a.URL] = struct{}{}
		}
		merged = append(merged, a)
	}
	next.Assets = merged
	return next
}
