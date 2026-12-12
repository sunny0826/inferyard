package pages

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
)

type modelEngineInventory struct {
	ready, blocked []core.EngineAsset
	builds         []core.EngineAsset
	releases       map[string]string
}

func engineForBuild(family string, rel core.EngineRelease, build core.EnginePlatformBuild) core.EngineAsset {
	return core.EngineAsset{
		Family: family, Version: rel.Version, Distribution: rel.Distribution, Name: build.ID, IsDefault: rel.Recommended,
		Backend: core.DetectEngineBackend(core.EngineBackendQuery{
			Family: family, Variant: build.Variant, Platform: build.Platform,
		}),
	}
}

func (s *viewState) modelNinferBuildID() string {
	snapshot, _ := parseDeviceSnapshot(s.activeDevice().Snapshot)
	buildFor := func(gpu deviceObject) string {
		return starterNinferEngineIDForGPU(&core.StarterRecommendationGPU{
			Name: gpu.valueWithMissing("name", ""), ComputeCap: gpu.valueWithMissing("compute_capability", ""),
		})
	}
	if id := buildFor(snapshot.object("starter_recommendation").object("gpu")); id != "" {
		return id
	}
	for _, device := range nodeHardware(snapshot).object("gpu").list("devices") {
		if id := buildFor(deviceItem(device)); id != "" {
			return id
		}
	}
	if s.remoteView() {
		return starterNinferEngineIDForGPU(&core.StarterRecommendationGPU{Name: s.activeNode().Record.HardwareSummary})
	}
	return ""
}

// Resolve builds once per grid, using the target machine's catalog and GPU.
func (s *viewState) modelEngineInventory(engines []core.EngineAsset) modelEngineInventory {
	inv := modelEngineInventory{releases: map[string]string{}}
	inv.ready, inv.blocked = s.checkedStandaloneEngines(engines)
	remote, node := s.remoteView(), s.activeNode()
	var platform string
	var families []core.EngineFamilyCatalog
	var cuda bool
	if remote {
		platform, families, cuda = nodeTargetPlatform(node), s.remoteEngineFamilies(node), nodePrefersCUDA(node)
	} else {
		platform, families, cuda = s.downloadsHostPlatform(), s.engineCatalogRegistry().Families(), s.localPrefersCUDA()
	}
	for _, fam := range families {
		if fam.ExternalApp {
			continue
		}
		wantID := ""
		if fam.ID == "ninfer" && platform == "windows/amd64" {
			wantID = s.modelNinferBuildID()
		}
		for _, rel := range fam.Releases {
			builds := slices.DeleteFunc(rel.BuildsForPlatform(platform), func(b core.EnginePlatformBuild) bool {
				if fam.ID == "ninfer" && b.ID != wantID {
					return true
				}
				return !modelEngineBuildAvailable(b, platform, remote, cuda || wantID != "")
			})
			if len(builds) == 0 {
				continue
			}
			build := pickEngineBuildForIDPref(wantID, builds, cuda)
			inv.builds = append(inv.builds, engineForBuild(fam.ID, rel, build))
			inv.releases[build.ID] = rel.ID
		}
	}
	return inv
}

func modelEngineBuildAvailable(build core.EnginePlatformBuild, platform string, remote, cuda bool) bool {
	if isCUDAEngineBuild(build) && !cuda && !slices.Contains(core.ComputeBackendList(build.Variant), "cpu") {
		return false
	}
	if remote {
		return remoteEngineBuildInstallable(build, platform)
	}
	if build.AcquireMode == core.EngineAcquireManualArchive || build.AcquireMode == core.EngineAcquireExternalPage {
		return build.PrimaryURL() != ""
	}
	return build.CanDirectDownloadOn(platform) || build.CanManagedVenvInstallOn(platform) || build.AcquireMode == core.EngineAcquireManagedSetup
}

func (s *viewState) openModelEngineInstall(eng core.EngineAsset, releaseID string) {
	if s.remoteView() {
		st := s.remoteEngineUI()
		st.drawerStableOnly = false
		st.selectedRelease[eng.Family], st.selectedBuild[eng.Family] = releaseID, eng.Name
		s.openEngineInstallDrawer(eng.Family, true)
		return
	}
	st := s.ensureDownloadsUI()
	st.drawerStableOnly = false
	st.openEngineDrawer(eng.Family, releaseID, s.downloadsHostPlatform(), eng.Name)
}

func modelEngineLabel(eng core.EngineAsset) string {
	return strings.TrimSpace(engineFamilyTitle(eng.Family, eng.Name) + " " + core.EngineVariantLabel(eng))
}

func (s *viewState) renderModelEngineInstall(c *ui.Context, model core.ModelAsset, eng core.EngineAsset, releaseID string, recommended bool) {
	label := modelEngineLabel(eng)
	key := pick(recommended, "models.card.recommend_install", "models.card.install_engine")
	variant := pick(recommended, components.ButtonSecondary, components.ButtonGhost)
	btn := sizedIconLabelButton(c, variant, sizeSM, buttonIconLeading, remixicon.Download, trf(c, key, "engine", label)).AlignSelf(ui.Center).
		Label(trf(c, "models.card.install_engine_label", "engine", label, "model", model.Name)).
		Disabled(!s.activeNodeOnline() || s.busy)
	studioTooltipVisual(c, btn, computeBackendChoiceLabel(label+" "+core.EngineDisplayVersion(eng), eng.Backend))
	if btn.Clicked() {
		s.openModelEngineInstall(eng, releaseID)
	}
}

type modelEngineChoices struct {
	ready, install []core.EngineAsset
	releases       map[string]string
	checking       bool
}

func (s *viewState) modelEngineChoices(model core.ModelAsset, inv modelEngineInventory) modelEngineChoices {
	choices := modelEngineChoices{releases: inv.releases}
	evidence := s.modelEngineEvidence(model)
	seen := map[string]bool{}
	for _, eng := range core.RankedModelEngines(model, inv.ready, evidence) {
		if !seen[eng.Family] {
			choices.ready = append(choices.ready, eng)
			seen[eng.Family] = true
		}
	}
	// Do not offer a duplicate installation while an engine is unverified.
	for _, eng := range inv.blocked {
		if core.CompatibleStandaloneEngine(model, eng) {
			seen[cmp.Or(eng.Family, "llama-cpp")] = true
			state := s.eligibility(eng.Name).State
			choices.checking = choices.checking || state == core.EngineCheckChecking || (state == core.EngineCheckUnknown && s.engineVerifyPending)
		}
	}
	if len(choices.ready) == 0 && choices.checking {
		return choices
	}
	for _, eng := range core.RankedModelEngines(model, inv.builds, evidence) {
		if !seen[eng.Family] {
			choices.install = append(choices.install, eng)
			seen[eng.Family] = true
		}
	}
	return choices
}

func (s *viewState) renderModelEngines(c *ui.Context, model core.ModelAsset, choices modelEngineChoices) {
	if !model.Available {
		return
	}
	t := tokens(c)
	ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Start).Gap(t.Density.Row).Children(func() {
		ui.Box(c).MinWidth(installedModelIconSize).MinHeight(t.Control.XS).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
			secondaryCaption(c, tr(c, "models.card.engines")).SingleLine()
		})
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Wrap().Gap(t.Density.Tight).Children(func() {
			s.renderModelEngineOptions(c, model, choices)
		})
	})
}

func (s *viewState) renderModelEngineOptions(c *ui.Context, model core.ModelAsset, choices modelEngineChoices) {
	for i, eng := range choices.ready {
		label, kind := modelEngineLabel(eng), stateNeutral
		if i == 0 {
			label, kind = trf(c, "models.card.recommended_engine", "engine", label), stateInfo
		}
		badge := engineBadge(c, label, eng.Family, kind, pick(i == 0, 600, 400))
		studioTooltipVisual(c, badge, computeBackendChoiceLabel(eng.Name, s.engineComputeBackend(eng)))
	}
	for i, eng := range choices.install {
		s.renderModelEngineInstall(c, model, eng, choices.releases[eng.Name], i == 0 && len(choices.ready) == 0)
	}
	if len(choices.ready) == 0 && len(choices.install) == 0 {
		if choices.checking {
			inlineBadge(c, tr(c, "engine.badge.checking"), stateActive, badgeOptions{Size: sizeSM, Live: true})
		} else {
			secondaryCaption(c, tr(c, "models.card.no_compatible_engine"))
		}
	}
}
