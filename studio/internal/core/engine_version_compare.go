package core

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	buildVersionPattern  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])b(\d{3,})(?:[^0-9]|$)`)
	semverVersionPattern = regexp.MustCompile(`(?i)^v?(\d+)\.(\d+)(?:\.(\d+))?(?:-([0-9a-zA-Z.-]+))?(?:\.post(\d+))?(?:\+[0-9a-zA-Z.-]+)?$`)
)

type parsedSemver struct {
	major, minor, patch int
	pre                 string
	post                int
}

type semver = parsedSemver

func (v parsedSemver) string() string {
	return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch)
}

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
	if c := cmp.Compare(a.major, b.major); c != 0 {
		return c
	}
	if c := cmp.Compare(a.minor, b.minor); c != 0 {
		return c
	}
	return cmp.Compare(a.patch, b.patch)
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
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func parseSemverVersion(raw string) (parsedSemver, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return parsedSemver{}, false
	}
	m := semverVersionPattern.FindStringSubmatch(s)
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

func CompareEngineVersions(installed, latest string) (int, bool) {
	return compareEngineVersions(installed, latest)
}

func compareEngineVersions(installed, latest string) (int, bool) {
	if a, okA := parseSemverVersion(installed); okA {
		b, okB := parseSemverVersion(latest)
		if !okB {
			return 0, false
		}
		return compareEngineSemver(a, b)
	}
	if a, okA := parseBuildVersion(installed); okA {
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
	partsA := strings.Split(strings.ToLower(a), ".")
	partsB := strings.Split(strings.ToLower(b), ".")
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
		case lower == "llama-cpp" || lower == "llama.cpp" || lower == "llama_cpp" || strings.Contains(lower, "llama-server") || strings.Contains(lower, "llama"):
			return "llama-cpp"
		case lower == "polystrata" || strings.Contains(lower, "polystrata"):
			return "polystrata"
		case lower == "strata" || strings.Contains(lower, "strata"):
			return "strata"
		case lower == "mlx-lm" || lower == "mlx_lm" || strings.Contains(lower, "mlx"):
			return "mlx-lm"
		case lower == "vllm" || strings.Contains(lower, "vllm"):
			return "vllm"
		case lower == "lmstudio" || lower == "lm studio" || lower == "lm-studio" || strings.Contains(lower, "lmstudio"):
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
