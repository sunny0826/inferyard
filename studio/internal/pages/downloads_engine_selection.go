package pages

import (
	"slices"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func resolveEnginePlatform(saved, host string, platforms []string) string {
	for _, candidate := range []string{saved, host, "any"} {
		if candidate != "" && slices.Contains(platforms, candidate) {
			return candidate
		}
	}
	return platforms[0]
}

func isCUDAEngineBuild(b core.EnginePlatformBuild) bool {
	return strings.Contains(strings.ToLower(b.Variant), "cuda") ||
		strings.Contains(strings.ToLower(b.Profile), "cuda")
}

func hardwareHasNVIDIAGPU(hw deviceObject) bool {
	for _, raw := range hw.object("gpu").list("devices") {
		gpu := deviceItem(raw)
		vendor := strings.ToLower(strings.TrimSpace(gpu.valueWithMissing("vendor", "")))
		name := strings.ToLower(strings.TrimSpace(gpu.valueWithMissing("name", "")))
		if vendor == "nvidia" || hasAnySubstring(name, "nvidia", "geforce", "rtx", "quadro", "tesla") {
			return true
		}
	}
	return false
}

func nodePrefersCUDA(node core.NodeSnapshot) bool {
	if hasAnySubstring(strings.ToLower(node.Record.HardwareSummary), "nvidia", "geforce", "rtx", "quadro", "tesla") {
		return true
	}
	if snap, err := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot); err == nil && snap != nil {
		return hardwareHasNVIDIAGPU(nodeHardware(snap))
	}
	return false
}

func (s *viewState) localPrefersCUDA() bool {
	if rec, ok := core.ParseStarterRecommendation(s.device.Snapshot); ok && rec.Backend == "cuda" {
		return true
	}
	if snap, err := parseDeviceSnapshot(s.device.Snapshot); err == nil && snap != nil {
		return hardwareHasNVIDIAGPU(nodeHardware(snap))
	}
	return false
}

func (s *viewState) isCatalogEngineBuildInstalled(famID string, rel core.EngineRelease, build core.EnginePlatformBuild, hostPlatform string) bool {
	if !s.isCatalogEngineReleaseInstalled(famID, rel) {
		return false
	}
	if famID != "llama-cpp" || len(rel.BuildsForPlatform(hostPlatform)) <= 1 {
		return true
	}
	wantCUDA := isCUDAEngineBuild(build)
	wantVer := normalizeCatalogEngineVersion(rel.Version)
	for _, eng := range s.registry.Engines {
		matchFam := eng.Family == famID || (eng.Family == "" && strings.Contains(strings.ToLower(eng.Name), "llama"))
		if !matchFam {
			continue
		}
		el := s.eligibility(eng.Name)
		verMatch := wantVer == "" ||
			normalizeCatalogEngineVersion(eng.Version) == wantVer ||
			normalizeCatalogEngineVersion(el.Version) == wantVer ||
			(el.State == core.EngineCheckEligible && normalizeCatalogEngineVersion(el.Release) == wantVer) ||
			strings.Contains(strings.ToLower(eng.Name), wantVer)
		if !verMatch {
			continue
		}
		gotCUDA := strings.Contains(strings.ToLower(eng.Distribution), "cuda") ||
			strings.Contains(strings.ToLower(eng.Path), "cuda") ||
			strings.Contains(strings.ToLower(eng.Name), "cuda")
		if gotCUDA == wantCUDA {
			return true
		}
	}
	return false
}

func pickEngineBuildForPlatform(st *downloadsUIState, familyID string, rel core.EngineRelease, platform string) core.EnginePlatformBuild {
	return pickEngineBuildForPlatformPref(st, familyID, rel, platform, false)
}

func pickEngineBuildForPlatformPref(st *downloadsUIState, familyID string, rel core.EngineRelease, platform string, preferCUDA bool) core.EnginePlatformBuild {
	builds := rel.BuildsForPlatform(platform)
	if len(builds) == 0 {
		return rel.Builds[0]
	}
	return pickEngineBuildForIDPref(st.selectedBuild[familyID], builds, preferCUDA)
}

func pickEngineBuildForID(wantID string, builds []core.EnginePlatformBuild) core.EnginePlatformBuild {
	return pickEngineBuildForIDPref(wantID, builds, false)
}

func pickEngineBuildForIDPref(wantID string, builds []core.EnginePlatformBuild, preferCUDA bool) core.EnginePlatformBuild {
	for _, b := range builds {
		if b.ID == wantID {
			return b
		}
	}
	if preferCUDA {
		for _, b := range builds {
			if isCUDAEngineBuild(b) {
				return b
			}
		}
	}
	return builds[0]
}

func engineReleaseOptionLabel(rel core.EngineRelease) string {
	label := rel.Version + " · " + rel.Distribution + " · " + core.ChannelLabel(rel.Channel)
	if rel.Recommended {
		return l10n.TRf("downloads.engine_drawer.release_recommended", "label", label)
	}
	return label
}

func engineReleaseLink(family core.EngineFamilyCatalog, rel core.EngineRelease) string {
	if rel.ReleaseURL != "" {
		return rel.ReleaseURL
	}
	if family.ReleasesURL != "" {
		return family.ReleasesURL
	}
	return family.HomepageURL
}

func engineChannelState(ch core.ReleaseChannel) stateKind {
	switch ch {
	case core.ReleaseStable, core.ReleaseLatest:
		return stateSuccess
	case core.ReleasePreRelease:
		return stateWarning
	default:
		return stateNeutral
	}
}
