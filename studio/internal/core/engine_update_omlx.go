package core

import (
	"context"
	"fmt"
	"inferyard/studio/internal/core/version"
	"net/http"
	"sort"
	"strings"
)

const omlxGitHubRepo = "jundot/omlx"

func isPrereleaseOMLXTag(tag string) bool {
	lower := strings.ToLower(strings.TrimSpace(tag))
	if lower == "" {
		return true
	}
	if containsAnySub(lower, "rc", "dev", "alpha", "beta") {
		return true
	}
	if _, pre, ok := version.ParseCLISemver(lower); ok && pre {
		return true
	}
	if sv, ok := version.ParseSemverVersion(lower); ok && sv.Pre != "" {
		return true
	}
	return false
}

func matchMacOSOMLXWheel(assets []remoteReleaseAsset, pyMinor string) (remoteReleaseAsset, bool) {
	minorStr, targetMinor := version.DefaultPyMinor(pyMinor)
	cpTag := "cp3" + minorStr + "-"
	exactPair := "cp3" + minorStr + "-cp3" + minorStr + "-"
	var exactUniversal, exactOther, abi3 []remoteReleaseAsset
	for _, a := range assets {
		lower := strings.ToLower(strings.TrimSpace(a.Name))
		if !strings.HasPrefix(lower, "omlx-") || !strings.HasSuffix(lower, ".whl") || !strings.Contains(lower, "macosx_") {
			continue
		}
		switch {
		case strings.Contains(lower, exactPair) && strings.Contains(lower, "universal2.whl"):
			exactUniversal = append(exactUniversal, a)
		case strings.Contains(lower, cpTag):
			exactOther = append(exactOther, a)
		case version.ABI3WheelCompatible(lower, targetMinor):
			abi3 = append(abi3, a)
		}
	}
	for _, group := range [][]remoteReleaseAsset{exactUniversal, exactOther, abi3} {
		if len(group) > 0 {
			return group[0], true
		}
	}
	return remoteReleaseAsset{}, false
}

func (m *engineUpdateManager) fetchDarwinOMLXViaWeb(ctx context.Context, client *http.Client, key, minorStr string) (remoteEngineRelease, error) {
	rel, err := m.fallbackGitHubReleaseViaWeb(ctx, client, githubReleaseTarget{
		key: key, family: "omlx", dist: "GitHub", repo: omlxGitHubRepo, platform: "darwin/arm64", pyMinor: minorStr,
	})
	if err != nil {
		return remoteEngineRelease{}, err
	}
	if isPrereleaseOMLXTag(rel.Version) {
		return remoteEngineRelease{}, fmt.Errorf("latest omlx release %s is prerelease", rel.Version)
	}
	wheel, ok := matchMacOSOMLXWheel(rel.Assets, minorStr)
	if !ok {
		return remoteEngineRelease{}, fmt.Errorf("missing macOS wheel for omlx %s (cp3%s)", rel.Version, minorStr)
	}
	rel.Version = strings.TrimPrefix(strings.TrimSpace(rel.Version), "v")
	rel.WheelURLs = []string{wheel.URL}
	return rel, nil
}

func (m *engineUpdateManager) selectLatestOMLXRelease(payloads []githubReleasePayload, key, minorStr string) (remoteEngineRelease, error) {
	var matched []remoteEngineRelease
	for _, p := range payloads {
		if p.Draft || p.Prerelease || isPrereleaseOMLXTag(p.TagName) {
			continue
		}
		rel := m.releaseFromGitHubPayload(key, "omlx", "GitHub", p)
		wheel, ok := matchMacOSOMLXWheel(rel.Assets, minorStr)
		if !ok {
			continue
		}
		rel.Version = strings.TrimPrefix(strings.TrimSpace(rel.Version), "v")
		rel.WheelURLs = []string{wheel.URL}
		matched = append(matched, rel)
	}
	if len(matched) == 0 {
		return remoteEngineRelease{}, fmt.Errorf("missing stable macOS wheel for omlx (cp3%s)", minorStr)
	}
	sort.SliceStable(matched, func(i, j int) bool {
		c, ok := version.CompareEngineVersions(matched[i].Version, matched[j].Version)
		return ok && c > 0
	})
	return matched[0], nil
}

func (m *engineUpdateManager) fetchDarwinOMLXRelease(ctx context.Context, client *http.Client, key, pyMinor string) (remoteEngineRelease, error) {
	minorStr, _ := version.DefaultPyMinor(pyMinor)
	listURL := strings.TrimRight(m.opts.GitHubAPIBase, "/") + "/repos/" + omlxGitHubRepo + "/releases?per_page=10"
	var payloads []githubReleasePayload
	status, err := httpGetJSON(ctx, client, listURL, "application/vnd.github+json", "InferYard-Studio/"+Version, maxEngineUpdateResponseBytes, &payloads)
	if err != nil {
		if isGitHubRateLimitStatus(status) && m.isDefaultGitHubAPI() {
			return m.fetchDarwinOMLXViaWeb(ctx, client, key, minorStr)
		}
		return remoteEngineRelease{}, err
	}
	return m.selectLatestOMLXRelease(payloads, key, minorStr)
}
