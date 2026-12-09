package core

import (
	"cmp"
	"inferyard/studio/internal/core/version"
	"inferyard/studio/internal/l10n"
	"slices"
	"sort"
	"strings"
)

type EngineAcquireMode string

const (
	EngineAcquireDirect        EngineAcquireMode = "direct_download"
	EngineAcquireManagedSetup  EngineAcquireMode = "managed_setup"
	EngineAcquireManagedVenv   EngineAcquireMode = "managed_venv"
	EngineAcquireManualArchive EngineAcquireMode = "manual_archive"
	EngineAcquireExternalPage  EngineAcquireMode = "external_page"
)

type ReleaseChannel string

const (
	ReleaseStable     ReleaseChannel = "stable"
	ReleaseLatest     ReleaseChannel = "latest"
	ReleasePreRelease ReleaseChannel = "prerelease"
	ReleaseSnapshot   ReleaseChannel = "snapshot"
)

type EngineArtifact struct {
	Role, Label, Version, Filename, URL, SHA256 string
	Bytes                                       int64
}

type EngineManagedVenvSpec struct {
	Python    string
	Packages  []string
	WheelURLs []string
}

type EnginePlatformBuild struct {
	ID, Platform, Variant string
	AcquireMode           EngineAcquireMode
	Profile               string
	Artifacts             []EngineArtifact
	ManagedSpec           *EngineManagedVenvSpec
	InstallCommand, Note  string
}

type EngineRelease struct {
	ID, Version, Revision, Distribution string
	Channel                             ReleaseChannel
	Recommended                         bool
	ReleaseURL                          string
	Builds                              []EnginePlatformBuild
}

type EngineFamilyCatalog struct {
	ID, Name, Description, ModelFormat, HomepageURL, ReleasesURL string
	SupportsWizard, ExternalApp                                  bool
	Releases                                                     []EngineRelease
}

type EngineCatalogProvider interface {
	FamilyID() string
	Catalog() EngineFamilyCatalog
}

type StaticEngineProvider struct{ Family EngineFamilyCatalog }

func (p StaticEngineProvider) FamilyID() string             { return p.Family.ID }
func (p StaticEngineProvider) Catalog() EngineFamilyCatalog { return clone(p.Family) }

type EngineCatalogRegistry struct {
	order    []string
	families map[string]EngineFamilyCatalog
}

func NewEngineCatalogRegistry(providers ...EngineCatalogProvider) *EngineCatalogRegistry {
	reg := &EngineCatalogRegistry{families: map[string]EngineFamilyCatalog{}}
	for _, provider := range providers {
		reg.Register(provider)
	}
	return reg
}

func (r *EngineCatalogRegistry) Register(provider EngineCatalogProvider) {
	if r == nil || provider == nil {
		return
	}
	if r.families == nil {
		r.families = map[string]EngineFamilyCatalog{}
	}
	incoming := clone(provider.Catalog())
	incoming.ID = cmp.Or(incoming.ID, provider.FamilyID())
	if incoming.ID == "" {
		return
	}
	existing, ok := r.families[incoming.ID]
	if !ok {
		r.order = append(r.order, incoming.ID)
		r.families[incoming.ID] = incoming
		return
	}
	existing.Name = cmp.Or(existing.Name, incoming.Name)
	existing.Description = cmp.Or(existing.Description, incoming.Description)
	existing.ModelFormat = cmp.Or(existing.ModelFormat, incoming.ModelFormat)
	existing.HomepageURL = cmp.Or(existing.HomepageURL, incoming.HomepageURL)
	existing.ReleasesURL = cmp.Or(existing.ReleasesURL, incoming.ReleasesURL)
	existing.SupportsWizard = existing.SupportsWizard || incoming.SupportsWizard
	existing.ExternalApp = existing.ExternalApp || incoming.ExternalApp
	existing.Releases = mergeEngineReleases(existing.Releases, incoming.Releases)
	r.families[incoming.ID] = existing
}

func mergeEngineReleases(existing, incoming []EngineRelease) []EngineRelease {
	out := slices.Clone(existing)
	for _, rel := range incoming {
		replaced := false
		for i := range out {
			if out[i].ID == rel.ID && rel.ID != "" {
				out[i], replaced = rel, true
				break
			}
		}
		if !replaced {
			out = append(out, rel)
		}
	}
	return out
}

func (r *EngineCatalogRegistry) Families() []EngineFamilyCatalog {
	if r == nil {
		return nil
	}
	out := make([]EngineFamilyCatalog, 0, len(r.order))
	for _, id := range r.order {
		fam := clone(r.families[id])
		fam.Releases = SortEngineReleases(fam.Releases)
		out = append(out, fam)
	}
	return out
}

func (r *EngineCatalogRegistry) FamilyByID(id string) (EngineFamilyCatalog, bool) {
	if r == nil || r.families == nil {
		return EngineFamilyCatalog{}, false
	}
	fam, ok := r.families[id]
	if !ok {
		return EngineFamilyCatalog{}, false
	}
	out := clone(fam)
	out.Releases = SortEngineReleases(out.Releases)
	return out, true
}

func ReleaseChannelRank(ch ReleaseChannel) int {
	if rank, ok := map[ReleaseChannel]int{ReleaseStable: 0, ReleaseLatest: 1, ReleasePreRelease: 2, ReleaseSnapshot: 3}[ch]; ok {
		return rank
	}
	return 4
}

func SortEngineReleases(releases []EngineRelease) []EngineRelease {
	out := clone(releases)
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := ReleaseChannelRank(out[i].Channel), ReleaseChannelRank(out[j].Channel); ri != rj {
			return ri < rj
		}
		return out[i].Recommended && !out[j].Recommended
	})
	return out
}

func matchesCatalogPlatform(buildPlatform, wanted string) bool {
	return wanted == "" || wanted == "all" || buildPlatform == wanted || buildPlatform == "any"
}

func (f EngineFamilyCatalog) ReleasesForPlatform(platform string, stableOnly bool) []EngineRelease {
	var filtered []EngineRelease
	for _, rel := range f.Releases {
		if stableOnly && rel.Channel != ReleaseStable && rel.Channel != ReleaseLatest {
			continue
		}
		if builds := rel.BuildsForPlatform(platform); len(builds) > 0 {
			copied := clone(rel)
			copied.Builds = builds
			filtered = append(filtered, copied)
		}
	}
	return SortEngineReleases(filtered)
}

func (r EngineRelease) Platforms() []string {
	var platforms []string
	seen := make(map[string]bool, len(r.Builds))
	for _, build := range r.Builds {
		if build.Platform != "" && !seen[build.Platform] {
			seen[build.Platform] = true
			platforms = append(platforms, build.Platform)
		}
	}
	return platforms
}

func (r EngineRelease) BuildsForPlatform(platform string) []EnginePlatformBuild {
	var builds []EnginePlatformBuild
	for _, build := range r.Builds {
		if matchesCatalogPlatform(build.Platform, platform) {
			builds = append(builds, clone(build))
		}
	}
	return builds
}

func (b EnginePlatformBuild) PrimaryURL() string {
	if len(b.Artifacts) == 0 {
		return ""
	}
	return b.Artifacts[0].URL
}

func (b EnginePlatformBuild) TotalBytes() int64 {
	var total int64
	for _, artifact := range b.Artifacts {
		if artifact.Bytes > 0 {
			total += artifact.Bytes
		}
	}
	return total
}

func (b EnginePlatformBuild) CanDirectDownloadOn(currentPlatform string) bool {
	return b.AcquireMode == EngineAcquireDirect && (b.Platform == currentPlatform || b.Platform == "any")
}

func (b EnginePlatformBuild) CanManagedVenvInstallOn(currentPlatform string) bool {
	return b.AcquireMode == EngineAcquireManagedVenv && b.ManagedSpec != nil && (b.Platform == currentPlatform || b.Platform == "any")
}

func lookupTranslatedLabel[K comparable](m map[K]string, key K, fallback string) string {
	if trKey, ok := m[key]; ok {
		return l10n.TR(trKey)
	}
	return fallback
}

func ChannelLabel(ch ReleaseChannel) string {
	return lookupTranslatedLabel(map[ReleaseChannel]string{
		ReleaseStable: "core.engine_catalog.channel.stable", ReleaseLatest: "core.engine_catalog.channel.latest",
		ReleasePreRelease: "core.engine_catalog.channel.prerelease", ReleaseSnapshot: "core.engine_catalog.channel.snapshot",
	}, ch, string(ch))
}

func DistributionLabel(dist string) string {
	return lookupTranslatedLabel(map[string]string{
		"ggml-org": "core.engine_catalog.distribution.ggml_org", "prismml": "core.engine_catalog.distribution.prismml",
	}, strings.ToLower(strings.TrimSpace(dist)), dist)
}

func AcquireModeLabel(mode EngineAcquireMode) string {
	return lookupTranslatedLabel(map[EngineAcquireMode]string{
		EngineAcquireDirect: "core.engine_catalog.acquire.direct", EngineAcquireManagedSetup: "core.engine_catalog.acquire.managed_setup",
		EngineAcquireManagedVenv: "core.engine_catalog.acquire.managed_venv", EngineAcquireManualArchive: "core.engine_catalog.acquire.manual_archive",
		EngineAcquireExternalPage: "core.engine_catalog.acquire.external_page",
	}, mode, string(mode))
}

func ModelFormatLabel(format string) string {
	if format == "gguf" {
		return "GGUF"
	}
	return lookupTranslatedLabel(map[string]string{
		"directory": "core.engine_catalog.model_format.directory", "strata_pack": "core.engine_catalog.model_format.polystrata_pack",
		"strata": "core.engine_catalog.model_format.strata", "ninfer": "core.engine_catalog.model_format.ninfer",
	}, format, format)
}

func EngineFamilyHomepageURL(family, name, version, distribution string) string {
	return engineHomepageURL(DefaultEngineCatalog(), family, name, version, distribution)
}

func engineHomepageURL(catalog *EngineCatalogRegistry, family, name, ver, distribution string) string {
	if catalog == nil {
		return ""
	}
	familyID := strings.ToLower(strings.TrimSpace(family))
	fam, ok := catalog.FamilyByID(familyID)
	if !ok {
		if familyID = version.NormalizeCatalogFamilyID(family, name); familyID == "" {
			return ""
		}
		if fam, ok = catalog.FamilyByID(familyID); !ok {
			return ""
		}
	}
	if familyID == "llama-cpp" {
		if IsPrismLlamaEngine(name, ver, distribution) {
			return "https://github.com/PrismML-Eng/llama.cpp"
		}
		return "https://github.com/ggml-org/llama.cpp"
	}
	return strings.TrimSpace(fam.HomepageURL)
}

func IsPrismLlamaEngine(name, version, distribution string) bool {
	for _, sample := range []string{name, version, distribution} {
		if strings.Contains(strings.ToLower(sample), "prism") {
			return true
		}
	}
	return false
}
