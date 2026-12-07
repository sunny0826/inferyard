package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestWindowsNVIDIANodePrefersCUDABuildAndKeepsItInstallableAlongsideCPU(t *testing.T) {
	fam, ok := core.DefaultEngineCatalog().FamilyByID("llama-cpp")
	if !ok {
		t.Fatal("expected llama-cpp family in catalog")
	}
	winReleases := fam.ReleasesForPlatform("windows/amd64", false)
	if len(winReleases) == 0 {
		t.Fatal("expected windows/amd64 releases for llama-cpp")
	}
	rel := resolveEngineReleaseForInstall("", winReleases, "windows/amd64")
	st := &downloadsUIState{selectedBuild: map[string]string{}}

	nvidiaNode := core.NodeSnapshot{
		Record:         core.NodeRecord{NodeID: "node-win", OS: "windows", Arch: "amd64", HardwareSummary: "NVIDIA GeForce RTX 4060 Laptop GPU · 16 GB"},
		DeviceSnapshot: core.DeviceResponse{Snapshot: json.RawMessage(`{"hardware":{"gpu":{"devices":[{"vendor":"nvidia","name":"NVIDIA GeForce RTX 4060 Laptop GPU","memory_total_bytes":8589934592}]}}}`)},
		AssetsSnapshot: core.AssetsState{Parsed: &inferyard.AssetScan{Engines: []inferyard.ScannedEngine{{
			Path:   `C:\Users\tester\.inferyard\node\workspace\engines\llama-cpp-prism-b10743-cpu\engine\llama-server.exe`,
			Family: "llama-cpp", Version: rel.Version, Distribution: rel.Version + "-cpu", Managed: ptr(true), Deletable: ptr(true),
		}}}},
	}
	if !nodePrefersCUDA(nvidiaNode) {
		t.Fatal("expected RTX 4060 node to prefer CUDA builds")
	}
	gotBuild := pickEngineBuildForPlatformPref(st, fam.ID, rel, "windows/amd64", nodePrefersCUDA(nvidiaNode))
	if gotBuild.ID != "engine-windows-cuda-x64" || remoteEngineExactBuildInstalled(nvidiaNode, fam, rel, gotBuild) {
		t.Fatalf("unexpected CUDA build state: id=%q", gotBuild.ID)
	}

	st.selectedBuild[fam.ID] = "engine-windows-x64"
	cpuBuild := pickEngineBuildForPlatformPref(st, fam.ID, rel, "windows/amd64", true)
	if cpuBuild.ID != "engine-windows-x64" || !remoteEngineExactBuildInstalled(nvidiaNode, fam, rel, cpuBuild) {
		t.Fatalf("unexpected CPU build state: id=%q", cpuBuild.ID)
	}

	cpuOnlyNode := core.NodeSnapshot{Record: core.NodeRecord{NodeID: "node-cpu", OS: "windows", Arch: "amd64", HardwareSummary: "Intel Core i7 · 16 GB"}}
	delete(st.selectedBuild, fam.ID)
	if nodePrefersCUDA(cpuOnlyNode) || pickEngineBuildForPlatformPref(st, fam.ID, rel, "windows/amd64", false).ID != "engine-windows-x64" {
		t.Fatal("CPU-only node must default to CPU build")
	}
}

func TestLocalCatalogBuildInstalledDistinguishesWindowsCPUAndCUDA(t *testing.T) {
	fam, _ := core.DefaultEngineCatalog().FamilyByID("llama-cpp")
	winReleases := fam.ReleasesForPlatform("windows/amd64", false)
	rel := resolveEngineReleaseForInstall("", winReleases, "windows/amd64")
	var cpuBuild, cudaBuild core.EnginePlatformBuild
	for _, b := range rel.BuildsForPlatform("windows/amd64") {
		if isCUDAEngineBuild(b) {
			cudaBuild = b
		} else {
			cpuBuild = b
		}
	}
	st := &downloadsUIState{selectedBuild: map[string]string{}}
	s := &viewState{
		refreshRuntimeState: refreshRuntimeState{device: core.DeviceResponse{Snapshot: json.RawMessage(`{"hardware":{"gpu":{"devices":[{"vendor":"nvidia","name":"RTX 4060"}]}}}`)}},
		assetsViewState: assetsViewState{registry: core.Registry{Engines: []core.EngineAsset{{
			Name: "llama-cpp · " + rel.Version, Family: "llama-cpp", Version: rel.Version,
			Distribution: rel.Version + "-cpu", Path: `C:\engines\llama-cpu\llama-server.exe`,
		}}}},
	}
	if !s.isCatalogEngineBuildInstalled(fam.ID, rel, cpuBuild, "windows/amd64") || s.isCatalogEngineBuildInstalled(fam.ID, rel, cudaBuild, "windows/amd64") {
		t.Fatal("CPU/CUDA build installation detection mismatch")
	}
	if !s.shouldShowLocalCatalogFamily(st, fam, winReleases, "windows/amd64") {
		t.Fatal("NVIDIA Windows host with only CPU installed must keep llama.cpp catalog row visible")
	}
	st.selectedBuild[fam.ID] = cpuBuild.ID
	if !s.shouldShowLocalCatalogFamily(st, fam, winReleases, "windows/amd64") {
		t.Fatal("llama.cpp row must stay visible while CUDA is uninstalled")
	}
	s.registry.Engines = append(s.registry.Engines, core.EngineAsset{
		Name: "llama-cpp · " + rel.Version + " (CUDA)", Family: "llama-cpp", Version: rel.Version,
		Distribution: rel.Version + "-cuda", Path: `C:\engines\llama-cuda\llama-server.exe`,
	})
	if s.shouldShowLocalCatalogFamily(st, fam, winReleases, "windows/amd64") {
		t.Fatal("Windows host with both CPU and CUDA installed should hide llama.cpp from uninstalled catalog")
	}
}

func TestNodeSwitchResetsRemoteEngineSelectionAndPolystrataCommandTargetsEnginesDir(t *testing.T) {
	s := &viewState{nodes: nodeViewState{remoteEngineSelection: downloadsUIState{
		selectedRelease: map[string]string{"llama-cpp": "llama-cpp-prism-b10743"},
		selectedBuild:   map[string]string{"llama-cpp": "engine-windows-x64"},
	}}}
	s.resetTargetTransientSelections()
	if len(s.nodes.remoteEngineSelection.selectedBuild) != 0 || len(s.nodes.remoteEngineSelection.selectedRelease) != 0 {
		t.Fatalf("expected remoteEngineSelection cleared on node switch, got %+v", s.nodes.remoteEngineSelection)
	}

	psFam, ok := core.DefaultEngineCatalog().FamilyByID("polystrata")
	if !ok {
		t.Fatal("expected polystrata in catalog")
	}
	psBuild := psFam.ReleasesForPlatform("windows/amd64", false)[0].BuildsForPlatform("windows/amd64")[0]
	winNode := core.NodeSnapshot{
		Record:         core.NodeRecord{NodeID: "node-win", OS: "windows", Arch: "amd64"},
		AssetsSnapshot: core.AssetsState{Parsed: &inferyard.AssetScan{Roots: []inferyard.ScannedRoot{{Kind: "engines", Path: `C:\Users\tester\.inferyard\node\workspace\engines`}}}},
	}
	wantSub := `--out C:\Users\tester\.inferyard\node\workspace\engines\polystrata`
	if gotCmd := remoteEngineInstallCommand(winNode, psBuild, "windows/amd64"); !strings.Contains(gotCmd, wantSub) {
		t.Fatalf("remoteEngineInstallCommand = %q, want substring %q", gotCmd, wantSub)
	}
}

func TestErrorBannerTranslatesSafetyBudgetAndSuppressesUnknownLedgerLimitations(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			t.Cleanup(l10n.SetTestLocale(locale))
			apiErr := &core.ApiError{
				Code: "memory_safety_budget_reached", Message: "memory_safety_budget_reached",
				Limitations: []string{
					"memory_safety_budget_reached", "run_not_finalized", "native_observation_degraded",
					"engine_internal_drain_unavailable", "effective_parameters_not_verified", "exact_template_budget_unavailable",
				},
			}
			if headline, lines := resolveErrorBannerCopy(apiErr); headline == "" || strings.Contains(headline, "memory_safety_budget_reached") || len(lines) != 0 {
				t.Fatalf("unexpected safety budget banner: headline=%q lines=%v", headline, lines)
			}
			if _, lines := resolveErrorBannerCopy(&core.ApiError{Code: "cli_blocked", Limitations: []string{"ac_power_required"}}); len(lines) != 1 || strings.Contains(lines[0], "ac_power_required") {
				t.Fatalf("expected known blocker limitation translated inline, got %v", lines)
			}
		})
	}
}
