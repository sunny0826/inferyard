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

	boolTrue := true
	nvidiaNode := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID:          "node-win",
			OS:              "windows",
			Arch:            "amd64",
			HardwareSummary: "NVIDIA GeForce RTX 4060 Laptop GPU · 16 GB",
		},
		DeviceSnapshot: core.DeviceResponse{
			Snapshot: json.RawMessage(`{"hardware":{"gpu":{"devices":[{"vendor":"nvidia","name":"NVIDIA GeForce RTX 4060 Laptop GPU","memory_total_bytes":8589934592}]}}}`),
		},
		AssetsSnapshot: core.AssetsState{
			Parsed: &inferyard.AssetScan{
				Engines: []inferyard.ScannedEngine{
					{
						Path:         `C:\Users\AI\.inferyard\node\workspace\engines\llama-cpp-prism-b10743-cpu\engine\llama-server.exe`,
						Family:       "llama-cpp",
						Version:      rel.Version,
						Distribution: rel.Version + "-cpu",
						Managed:      &boolTrue,
						Deletable:    &boolTrue,
					},
				},
			},
		},
	}

	if !nodePrefersCUDA(nvidiaNode) {
		t.Fatal("expected RTX 4060 node to prefer CUDA builds")
	}
	gotBuild := pickEngineBuildForPlatformPref(st, fam.ID, rel, "windows/amd64", nodePrefersCUDA(nvidiaNode))
	if gotBuild.ID != "engine-windows-cuda-x64" {
		t.Fatalf("default build for NVIDIA Windows node = %q, want engine-windows-cuda-x64", gotBuild.ID)
	}
	if remoteEngineExactBuildInstalled(nvidiaNode, fam, rel, gotBuild) {
		t.Fatal("expected CUDA build NOT to be marked installed when only CPU build is present")
	}

	// Explicit user selection in drawer still overrides automatic CUDA preference.
	st.selectedBuild[fam.ID] = "engine-windows-x64"
	cpuBuild := pickEngineBuildForPlatformPref(st, fam.ID, rel, "windows/amd64", true)
	if cpuBuild.ID != "engine-windows-x64" {
		t.Fatalf("explicit CPU selection = %q, want engine-windows-x64", cpuBuild.ID)
	}
	if !remoteEngineExactBuildInstalled(nvidiaNode, fam, rel, cpuBuild) {
		t.Fatal("expected CPU build to match installed CPU engine")
	}

	// CPU-only Windows machine still defaults to CPU build.
	cpuOnlyNode := core.NodeSnapshot{
		Record: core.NodeRecord{NodeID: "node-cpu", OS: "windows", Arch: "amd64", HardwareSummary: "Intel Core i7 · 16 GB"},
	}
	if nodePrefersCUDA(cpuOnlyNode) {
		t.Fatal("expected CPU-only node not to prefer CUDA")
	}
	delete(st.selectedBuild, fam.ID)
	if defCPU := pickEngineBuildForPlatformPref(st, fam.ID, rel, "windows/amd64", nodePrefersCUDA(cpuOnlyNode)); defCPU.ID != "engine-windows-x64" {
		t.Fatalf("default build for CPU-only Windows node = %q, want engine-windows-x64", defCPU.ID)
	}
}

func TestLocalCatalogBuildInstalledDistinguishesWindowsCPUAndCUDA(t *testing.T) {
	fam, _ := core.DefaultEngineCatalog().FamilyByID("llama-cpp")
	rel := resolveEngineReleaseForInstall("", fam.ReleasesForPlatform("windows/amd64", false), "windows/amd64")
	var cpuBuild, cudaBuild core.EnginePlatformBuild
	for _, b := range rel.BuildsForPlatform("windows/amd64") {
		if isCUDAEngineBuild(b) {
			cudaBuild = b
		} else {
			cpuBuild = b
		}
	}
	s := &viewState{
		registry: core.Registry{
			Engines: []core.EngineAsset{
				{
					Name:         "llama-cpp · " + rel.Version,
					Family:       "llama-cpp",
					Version:      rel.Version,
					Distribution: rel.Version + "-cpu",
					Path:         `C:\engines\llama-cpu\llama-server.exe`,
				},
			},
		},
	}
	if !s.isCatalogEngineBuildInstalled(fam.ID, rel, cpuBuild, "windows/amd64") {
		t.Fatal("expected CPU build to be recognized as installed")
	}
	if s.isCatalogEngineBuildInstalled(fam.ID, rel, cudaBuild, "windows/amd64") {
		t.Fatal("expected CUDA build NOT to be recognized as installed when only CPU is present")
	}
}

func TestErrorBannerTranslatesSafetyBudgetAndSuppressesUnknownLedgerLimitations(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		restore := l10n.SetTestLocale(locale)
		apiErr := &core.ApiError{
			Code:    "memory_safety_budget_reached",
			Message: "memory_safety_budget_reached",
			Limitations: []string{
				"memory_safety_budget_reached",
				"run_not_finalized",
				"native_observation_degraded",
				"engine_internal_drain_unavailable",
				"effective_parameters_not_verified",
				"exact_template_budget_unavailable",
			},
		}
		headline, lines := resolveErrorBannerCopy(apiErr)
		if headline == "" || headline == "memory_safety_budget_reached" || strings.Contains(headline, "memory_safety_budget_reached") {
			restore()
			t.Fatalf("[%s] expected localized memory safety headline, got %q", locale, headline)
		}
		if len(lines) != 0 {
			restore()
			t.Fatalf("[%s] expected raw ledger limitations suppressed from inline lines, got %v", locale, lines)
		}

		// Known blocker codes inside cli_blocked still surface inline.
		blockedErr := &core.ApiError{
			Code:        "cli_blocked",
			Limitations: []string{"ac_power_required"},
		}
		_, blockedLines := resolveErrorBannerCopy(blockedErr)
		restore()
		if len(blockedLines) != 1 || strings.Contains(blockedLines[0], "ac_power_required") {
			t.Fatalf("[%s] expected known blocker limitation translated inline, got %v", locale, blockedLines)
		}
	}
}
