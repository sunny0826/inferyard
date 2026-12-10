package pages

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestEnginesPageMultiVersionGroupingExpandSetDefaultInstallAndCleanup(t *testing.T) {
	ws := t.TempDir()
	wsEngines := filepath.Join(ws, "engines")
	mkManagedMlx := func(dirName, ver string) string {
		dir := filepath.Join(wsEngines, dirName)
		venvDir := filepath.Join(dir, "venv")
		pyDir := filepath.Join(venvDir, "bin")
		if err := os.MkdirAll(pyDir, 0o755); err != nil {
			t.Fatal(err)
		}
		py := filepath.Join(pyDir, "python3")
		if err := os.WriteFile(py, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		instPath := filepath.Join(dir, "installation.json")
		instDoc, _ := json.Marshal(map[string]any{
			"schema_version": 3, "definition": "local-engine-installation.v1", "family": "mlx-lm",
			"version": ver, "executable": py, "working_directory": dir,
			"runtime_roots": []string{venvDir}, "environment": map[string]string{},
		})
		if err := os.WriteFile(instPath, instDoc, 0o600); err != nil {
			t.Fatal(err)
		}
		receipt, _ := json.Marshal(map[string]any{
			"definition": "inferyard-managed-engine.v1", "family": "mlx-lm",
			"version": ver, "install_mode": "managed_venv", "installed_at": "2026-12-03T04:00:00Z",
		})
		if err := os.WriteFile(filepath.Join(dir, ".inferyard-managed-engine.json"), receipt, 0o600); err != nil {
			t.Fatal(err)
		}
		return instPath
	}
	oldInst := mkManagedMlx("mlx-lm-0.31.1", "0.31.1")
	newInst := mkManagedMlx("mlx-lm-0.32.2", "0.32.2")

	noCLI := filepath.Join(t.TempDir(), "no-cli")
	svc, _ := newTestService(t, core.UserSettings{
		WorkspaceRoot: &ws,
		InferyardPath: &noCLI,
	}, func(_ context.Context, _ string, _ ...string) (inferyard.Execution, error) {
		return inferyard.Execution{ExitCode: 1}, nil
	})

	s := readyState("engines")
	s.ctx, s.service = t.Context(), svc
	s.settings = svc.Settings()
	s.registry = svc.Registry()
	s.checks = core.EngineCheckOverview{Supported: true, Engines: map[string]core.EngineEligibility{}}
	for _, eng := range s.registry.Engines {
		s.checks.Engines[eng.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: eng.Family, Version: eng.Version}
	}
	// Add a single-version vLLM (macOS Metal +cpu wheel) and multi-variant llama.cpp to verify grouped presentation.
	s.registry.Engines = append(s.registry.Engines,
		core.EngineAsset{Name: "vLLM · 0.34.0+cpu", Family: "vllm", Kind: "local_installation", Source: l10n.TR("core.registry.source.workspace_engines_dir"), Version: "0.34.0+cpu", Backend: "metal", Managed: true, IsDefault: true, Path: filepath.Join(wsEngines, "vllm-0.34.0", "installation.json")},
		core.EngineAsset{Name: "llama.cpp · b13056", Family: "llama-cpp", Version: "b13056", Distribution: "ggml-org", Backend: "metal", Source: l10n.TR("core.registry.source.workspace_engines_dir"), Managed: true, IsDefault: true, TrackKey: "llama-cpp", Path: filepath.Join(wsEngines, "llama-b13056", "llama-server")},
		core.EngineAsset{Name: "llama.cpp · PrismML · b12303", Family: "llama-cpp", Version: "prism-b12303-ba8becb", Distribution: "PrismML", Backend: "metal", Source: l10n.TR("core.registry.source.workspace_engines_dir"), Managed: true, IsDefault: true, TrackKey: "llama-cpp:prism", Path: filepath.Join(wsEngines, "llama-prism-b12303", "llama-server")},
	)
	s.checks.Engines["vLLM · 0.34.0+cpu"] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "vllm", Version: "0.34.0+cpu"}
	s.checks.Engines["llama.cpp · b13056"] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "llama-cpp", Version: "b13056"}
	s.checks.Engines["llama.cpp · PrismML · b12303"] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "llama-cpp", Version: "prism-b12303-ba8becb"}
	s.engineUpdates = map[string]core.EngineUpdateInfo{
		"llama.cpp · b13056": {
			Engine: "llama.cpp · b13056", Family: "llama-cpp", InstalledVersion: "b13056", LatestVersion: "b13145",
			DownloadURL: "https://example.invalid/llama.tar.gz", Action: core.EngineUpdateActionDownload, HasUpdate: true,
		},
		"llama.cpp · PrismML · b12303": {
			Engine: "llama.cpp · PrismML · b12303", Family: "llama-cpp", Distribution: "PrismML", InstalledVersion: "prism-b12303-ba8becb", LatestVersion: "prism-b12335-2a9effa",
			DownloadURL: "https://example.invalid/prism.tar.gz", Action: core.EngineUpdateActionDownload, HasUpdate: true,
		},
	}

	updates := make(chan func(), 32)
	s.updateWindow = func(fn func()) { updates <- fn }
	drainUntil := func(desc string, pred func() bool) {
		t.Helper()
		deadline := time.After(4 * time.Second)
		for !pred() {
			select {
			case upd := <-updates:
				upd()
			case <-deadline:
				t.Fatalf("timed out waiting for %s", desc)
			}
		}
	}

	tt := renderThemed(s.view, 1280, 2200)
	// Collapsed by default: clean vLLM 0.34.0 (no raw +cpu), grouped mlx-lm and llama.cpp with PrismML summary, no duplicated subtitle.
	requireTexts(t, tt,
		"vLLM", "0.34.0",
		"mlx-lm", "0.32.2",
		"llama.cpp", "b13056",
		l10n.TRf("models.engine.summary.with_variant", "variants", "PrismML"),
		l10n.TRf("models.engine.update_available_more", "version", "b13145", "more", "1"),
		l10n.TRf("models.engine.versions_count", "count", "2"),
	)
	if countText(tt, l10n.TRf("models.engine.summary.updates_available", "count", 2)) > 0 {
		t.Fatalf("expected merged single update badge instead of duplicate update count badge")
	}
	if countText(tt, "0.34.0+cpu") > 0 {
		t.Fatalf("expected vLLM Metal display version to hide +cpu suffix")
	}
	dupSubtitle := l10n.TR("engine.detail.installation_decl") + " · " + l10n.TR("core.registry.source.local_installation")
	if countText(tt, dupSubtitle) > 0 {
		t.Fatalf("unexpected duplicated subtitle %q", dupSubtitle)
	}

	// Clicking '+' on already-installed llama.cpp opens catalog drawer to install another version.
	click(t, tt, l10n.TRf("models.engine.action.install_other_version_label", "name", "llama.cpp"))
	tt.Frame()
	if s.downloadsUI == nil || !s.downloadsUI.engineDrawerOpen || s.downloadsUI.engineDrawerFamilyID != "llama-cpp" {
		t.Fatalf("expected catalog drawer opened for llama-cpp, got %+v", s.downloadsUI)
	}
	s.downloadsUI.engineDrawerOpen = false
	tt.Frame()

	// Expand mlx-lm group -> exposes 0.31.1, Default badge, Set as Default button, and Clean Up Old Versions button.
	click(t, tt, l10n.TRf("models.engine.expand_versions_label", "name", "mlx-lm", "count", "2"))
	tt.Frame()
	requireTexts(t, tt, "0.31.1", l10n.TR("models.engine.badge.default"), l10n.TRf("models.engine.action.cleanup_old", "count", "1"))

	// Pin 0.31.1 as default via UI button -> persists in core.Service.
	click(t, tt, l10n.TRf("models.engine.action.set_default_label", "name", "mlx-lm · 0.31.1"))
	drainUntil("mlx-lm 0.31.1 pinned default", func() bool {
		if s.busy {
			return false
		}
		for _, eng := range svc.Registry().Engines {
			if eng.Name == "mlx-lm · 0.31.1" && eng.IsDefault {
				return true
			}
		}
		return false
	})
	s.registry = svc.Registry()
	for _, eng := range s.registry.Engines {
		s.checks.Engines[eng.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: eng.Family, Version: eng.Version}
	}
	tt.Frame()

	// Switch default back to 0.32.2, then clean up old version (0.31.1) via confirmation dialog.
	click(t, tt, l10n.TRf("models.engine.action.set_default_label", "name", "mlx-lm · 0.32.2"))
	drainUntil("mlx-lm 0.32.2 pinned default", func() bool {
		if s.busy {
			return false
		}
		for _, eng := range svc.Registry().Engines {
			if eng.Name == "mlx-lm · 0.32.2" && eng.IsDefault {
				return true
			}
		}
		return false
	})
	s.registry = svc.Registry()
	for _, eng := range s.registry.Engines {
		s.checks.Engines[eng.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: eng.Family, Version: eng.Version}
	}
	tt.Frame()

	// Use synchronous inspect for deterministic headless dialog click.
	s.updateWindow = nil
	click(t, tt, l10n.TRf("models.engine.action.cleanup_old_label", "name", "mlx-lm", "count", "1"))
	tt.Frame()
	requireTexts(t, tt, l10n.TR("models.engine.cleanup.dialog_title"), "mlx-lm · 0.31.1")
	s.updateWindow = func(fn func()) { updates <- fn }
	click(t, tt, l10n.TR("models.engine.cleanup.confirm_button"))
	drainUntil("old mlx-lm cleaned up", func() bool {
		if s.busy {
			return false
		}
		_, err := os.Stat(filepath.Dir(oldInst))
		return os.IsNotExist(err)
	})
	if _, err := os.Stat(newInst); err != nil {
		t.Fatalf("expected newest mlx-lm kept after cleanup, err=%v", err)
	}
}

func TestDefaultEnginePropagatesToServicesModelsBenchmarksAndHistoryRerun(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "Strata · v0.2.26", Family: "strata", Kind: "local_installation", Version: "v0.2.26", TrackKey: "strata", Managed: true, Path: "/ws/engines/strata-v0.2.26/installation.json"},
		{Name: "Strata · v0.2.29", Family: "strata", Kind: "local_installation", Version: "v0.2.29", TrackKey: "strata", Managed: true, Path: "/ws/engines/strata-v0.2.29/installation.json"},
		{Name: "Strata · v0.2.28", Family: "strata", Kind: "local_installation", Version: "v0.2.28", TrackKey: "strata", Managed: true, IsDefault: true, Path: "/ws/engines/strata-v0.2.28/installation.json"},
	}
	model := core.ModelAsset{Name: "qwen-strata", Format: "strata_pack", PackFamily: "strata", Available: true, Path: "/models/qwen-strata"}
	s := newRegistryState("dashboard", engines, []core.ModelAsset{model})

	// Standalone service options put pinned default v0.2.28 first, then v0.2.29, then v0.2.26.
	opts := s.standaloneEngineOptions(model)
	if len(opts) != 3 || opts[0].Value != "Strata · v0.2.28" || opts[1].Value != "Strata · v0.2.29" || opts[2].Value != "Strata · v0.2.26" {
		t.Fatalf("unexpected standaloneEngineOptions order: %+v", opts)
	}
	if got := s.defaultStandaloneEngine(model, opts); got != "Strata · v0.2.28" {
		t.Fatalf("defaultStandaloneEngine = %q, want Strata · v0.2.28", got)
	}
	if got := s.resolveCompatibleEngineForModel(model.Name); got != "Strata · v0.2.28" {
		t.Fatalf("resolveCompatibleEngineForModel = %q, want Strata · v0.2.28", got)
	}

	// History rerun resolves pinned default when multiple versions of the family exist.
	fam := "strata"
	modName := model.Name
	gotEng, gotMod := s.resolveHistoryRerunSelection(core.RunSummary{EngineFamily: &fam, ModelName: &modName})
	if gotEng != "Strata · v0.2.28" || gotMod != model.Name {
		t.Fatalf("resolveHistoryRerunSelection = (%q, %q), want (Strata · v0.2.28, %q)", gotEng, gotMod, model.Name)
	}
}

func TestRemoteEnginesPageGroupsMultipleVersions(t *testing.T) {
	s := remoteFormTestState("engines", true)
	managed, deletable := true, true
	node := &s.nodes.snapshots[0]
	node.AssetsSnapshot.Parsed = &inferyard.AssetScan{
		Engines: []inferyard.ScannedEngine{
			{Path: "/srv/engines/strata-v0.2.26/installation.json", Family: "strata", Version: "v0.2.26", Backend: "cuda", Managed: &managed, Deletable: &deletable},
			{Path: "/srv/engines/strata-v0.2.29/installation.json", Family: "strata", Version: "v0.2.29", Backend: "cuda", Managed: &managed, Deletable: &deletable},
		},
	}

	tt := renderThemed(s.view, 1280, 1600)
	requireTexts(t, tt, "Strata", "v0.2.29", l10n.TRf("models.engine.versions_count", "count", "2"))
	click(t, tt, l10n.TRf("models.engine.expand_versions_label", "name", "Strata", "count", "2"))
	tt.Frame()
	requireTexts(t, tt, "v0.2.29", "v0.2.26", l10n.TR("models.engine.badge.default"))
}

func TestRemoteEnginesInstallOtherVersionUsesSideBySideMode(t *testing.T) {
	s := remoteFormTestState("engines", true)
	managed, deletable := true, true
	node := &s.nodes.snapshots[0]
	node.Record.Platform = "linux/amd64"
	node.AssetsSnapshot.Parsed = &inferyard.AssetScan{
		Engines: []inferyard.ScannedEngine{
			{
				Path: "/srv/engines/llama-b12900/llama-server", Family: "llama-cpp", Version: "b12900",
				Backend: "cuda", Managed: &managed, Deletable: &deletable,
			},
		},
	}

	tt := renderThemed(s.view, 1280, 1600)
	click(t, tt, l10n.TRf("models.engine.action.install_other_version_label", "name", "llama.cpp"))
	tt.Frame()
	if s.nodes.remoteEngineDetails != "llama-cpp" || !s.nodes.remoteEngineUpgradeExplicit || s.nodes.remoteEngineUpgradePath != "" {
		t.Fatalf("expected explicit side-by-side install drawer state, got details=%q explicit=%v path=%q",
			s.nodes.remoteEngineDetails, s.nodes.remoteEngineUpgradeExplicit, s.nodes.remoteEngineUpgradePath)
	}

	fam := core.EngineFamilyCatalog{ID: "llama-cpp", Name: "llama.cpp"}
	rel := core.EngineRelease{Version: "b13056"}
	build := core.EnginePlatformBuild{
		Platform: "linux/amd64", Variant: "cuda", AcquireMode: core.EngineAcquireDirect,
		Artifacts: []core.EngineArtifact{{URL: "https://example.invalid/llama-b13056-cuda.tar.gz"}},
	}
	req, targetName, isUpgrade := remoteEngineRequestForTarget(*node, fam, rel, build, s.nodes.remoteEngineUpgradeExplicit, s.nodes.remoteEngineUpgradePath)
	if isUpgrade || req.Upgrade || req.ReplacePath != "" || targetName != "" {
		t.Fatalf("expected side-by-side install request, got req=%+v target=%q isUpgrade=%v", req, targetName, isUpgrade)
	}
}

func TestHistoryRerunPrefersCompatibleVersionOverIncompatibleDefault(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "llama.cpp · b12900", Family: "llama-cpp", Kind: "binary", Version: "b12900", TrackKey: "llama-cpp", IsDefault: true, Managed: true, Path: "/ws/engines/llama-b12900/llama-server"},
		{Name: "llama.cpp · b13056", Family: "llama-cpp", Kind: "binary", Version: "b13056", TrackKey: "llama-cpp", Managed: true, Path: "/ws/engines/llama-b13056/llama-server"},
	}
	model := core.ModelAsset{Name: "Qwen4-7B-Q4_K_M.gguf", Format: "gguf", Architecture: "qwen4", Available: true, Path: "/models/Qwen4-7B-Q4_K_M.gguf"}
	s := newRegistryState("dashboard", engines, []core.ModelAsset{model})

	fam := "llama-cpp"
	modName := model.Name
	gotEng, gotMod := s.resolveHistoryRerunSelection(core.RunSummary{EngineFamily: &fam, ModelName: &modName})
	if gotEng != "llama.cpp · b13056" || gotMod != model.Name {
		t.Fatalf("resolveHistoryRerunSelection = (%q, %q), want (llama.cpp · b13056, %q)", gotEng, gotMod, model.Name)
	}
}
