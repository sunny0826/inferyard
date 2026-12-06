package core

import (
	"inferyard/studio/internal/l10n"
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
	Role     string
	Label    string
	Version  string
	Filename string
	URL      string
	Bytes    int64
	SHA256   string
}

type EngineManagedVenvSpec struct {
	Python    string
	Packages  []string
	WheelURLs []string
}

type EnginePlatformBuild struct {
	ID             string
	Platform       string
	Variant        string
	AcquireMode    EngineAcquireMode
	Profile        string
	Artifacts      []EngineArtifact
	ManagedSpec    *EngineManagedVenvSpec
	InstallCommand string
	Note           string
}

type EngineRelease struct {
	ID           string
	Version      string
	Revision     string
	Distribution string
	Channel      ReleaseChannel
	Recommended  bool
	ReleaseURL   string
	Builds       []EnginePlatformBuild
}

type EngineFamilyCatalog struct {
	ID             string
	Name           string
	Description    string
	ModelFormat    string
	HomepageURL    string
	ReleasesURL    string
	SupportsWizard bool
	ExternalApp    bool
	Releases       []EngineRelease
}

type EngineCatalogProvider interface {
	FamilyID() string
	Catalog() EngineFamilyCatalog
}

type StaticEngineProvider struct {
	Family EngineFamilyCatalog
}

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
	if incoming.ID == "" {
		incoming.ID = provider.FamilyID()
		if incoming.ID == "" {
			return
		}
	}
	existing, ok := r.families[incoming.ID]
	if !ok {
		r.order = append(r.order, incoming.ID)
		r.families[incoming.ID] = incoming
		return
	}
	for _, pair := range [][2]*string{
		{&existing.Name, &incoming.Name},
		{&existing.Description, &incoming.Description},
		{&existing.ModelFormat, &incoming.ModelFormat},
		{&existing.HomepageURL, &incoming.HomepageURL},
		{&existing.ReleasesURL, &incoming.ReleasesURL},
	} {
		if *pair[0] == "" {
			*pair[0] = *pair[1]
		}
	}
	existing.SupportsWizard = existing.SupportsWizard || incoming.SupportsWizard
	existing.ExternalApp = existing.ExternalApp || incoming.ExternalApp
	for _, rel := range incoming.Releases {
		replaced := false
		for i := range existing.Releases {
			if existing.Releases[i].ID == rel.ID && rel.ID != "" {
				existing.Releases[i] = rel
				replaced = true
				break
			}
		}
		if !replaced {
			existing.Releases = append(existing.Releases, rel)
		}
	}
	r.families[incoming.ID] = existing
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
	switch ch {
	case ReleaseStable:
		return 0
	case ReleaseLatest:
		return 1
	case ReleasePreRelease:
		return 2
	case ReleaseSnapshot:
		return 3
	default:
		return 4
	}
}

func SortEngineReleases(releases []EngineRelease) []EngineRelease {
	out := clone(releases)
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := ReleaseChannelRank(out[i].Channel), ReleaseChannelRank(out[j].Channel)
		if ri != rj {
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
		builds := rel.BuildsForPlatform(platform)
		if len(builds) == 0 {
			continue
		}
		copied := clone(rel)
		copied.Builds = builds
		filtered = append(filtered, copied)
	}
	return SortEngineReleases(filtered)
}

func (r EngineRelease) Platforms() []string {
	var platforms []string
	seen := make(map[string]bool, len(r.Builds))
	for _, build := range r.Builds {
		if build.Platform == "" || seen[build.Platform] {
			continue
		}
		seen[build.Platform] = true
		platforms = append(platforms, build.Platform)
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
	return b.AcquireMode == EngineAcquireManagedVenv && b.ManagedSpec != nil &&
		(b.Platform == currentPlatform || b.Platform == "any")
}

func lookupTranslatedLabel[K comparable](m map[K]string, key K, fallback string) string {
	if trKey, ok := m[key]; ok {
		return l10n.TR(trKey)
	}
	return fallback
}

func ChannelLabel(ch ReleaseChannel) string {
	return lookupTranslatedLabel(map[ReleaseChannel]string{
		ReleaseStable:     "core.engine_catalog.channel.stable",
		ReleaseLatest:     "core.engine_catalog.channel.latest",
		ReleasePreRelease: "core.engine_catalog.channel.prerelease",
		ReleaseSnapshot:   "core.engine_catalog.channel.snapshot",
	}, ch, string(ch))
}

func DistributionLabel(dist string) string {
	return lookupTranslatedLabel(map[string]string{
		"ggml-org": "core.engine_catalog.distribution.ggml_org",
		"prismml":  "core.engine_catalog.distribution.prismml",
	}, strings.ToLower(strings.TrimSpace(dist)), dist)
}

func AcquireModeLabel(mode EngineAcquireMode) string {
	return lookupTranslatedLabel(map[EngineAcquireMode]string{
		EngineAcquireDirect:        "core.engine_catalog.acquire.direct",
		EngineAcquireManagedSetup:  "core.engine_catalog.acquire.managed_setup",
		EngineAcquireManagedVenv:   "core.engine_catalog.acquire.managed_venv",
		EngineAcquireManualArchive: "core.engine_catalog.acquire.manual_archive",
		EngineAcquireExternalPage:  "core.engine_catalog.acquire.external_page",
	}, mode, string(mode))
}

func ModelFormatLabel(format string) string {
	if format == "gguf" {
		return "GGUF"
	}
	return lookupTranslatedLabel(map[string]string{
		"directory":   "core.engine_catalog.model_format.directory",
		"strata_pack": "core.engine_catalog.model_format.polystrata_pack",
		"strata":      "core.engine_catalog.model_format.strata",
		"ninfer":      "core.engine_catalog.model_format.ninfer",
	}, format, format)
}
