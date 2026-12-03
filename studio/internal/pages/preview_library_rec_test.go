//go:build ui_debug && !release

package pages

import (
	"context"
	"slices"
	"testing"
	"time"

	"inferyard/studio/internal/l10n"
)

func TestPreviewLibraryRecommendationsAcrossHardwareProfiles(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 2200)

	// 1. Apple M4 Pro 48GB first-use recommendation -> select vLLM option -> one-click bundle download.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.rec_mac48_first_use")))
	tt.Frame()
	s := p.state
	for _, want := range []string{
		"Qwen3.8-27B-4bit (MLX)",
		"GPT-OSS-20B-MXFP4-Q8",
		"Qwen3.5-9B-MLX-4bit",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing starter option %q in rec_mac48_first_use: %v", want, tt.Texts())
		}
	}
	click(t, tt, l10n.TRf("downloads.starter.select_option_label", "id", "model-gpt-oss-20b-mxfp4-q8"))
	tt.Frame()
	if s.ensureDownloadsUI().starterChoice != 2 {
		t.Fatalf("expected starterChoice=2 (vLLM GPT-OSS-20B), got %d", s.ensureDownloadsUI().starterChoice)
	}
	click(t, tt, l10n.TR("downloads.starter.cta.download_bundle"))
	p.advance(5 * time.Second)
	tt.Frame()
	if len(s.registry.Engines) == 0 || len(s.registry.Models) == 0 {
		t.Fatalf("expected starter bundle download to install engine and model in memory: engines=%d models=%d", len(s.registry.Engines), len(s.registry.Models))
	}

	// 2. Windows RTX 5090 multi-tier recommendation -> switch starter option tile.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.rec_rtx5090_tiers")))
	tt.Frame()
	s = p.state
	opts5090 := starterOptions(s.starterRecommendation())
	if len(opts5090) < 2 {
		t.Fatalf("expected multiple starter tiers in rec_rtx5090_tiers, got %d", len(opts5090))
	}
	click(t, tt, l10n.TRf("downloads.starter.select_option_label", "id", opts5090[1].ModelID))
	tt.Frame()
	if s.ensureDownloadsUI().starterChoice != 1 {
		t.Fatalf("expected starterChoice=1 in rec_rtx5090_tiers, got %d", s.ensureDownloadsUI().starterChoice)
	}

	// 3. Windows RTX 4070 tight VRAM recommendation on Library Recommended tab -> one-click starter download.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.rec_rtx4070_tight")))
	tt.Frame()
	s = p.state
	if s.selected != "library" || s.libraryTab != libraryTabRecommended || len(starterOptions(s.starterRecommendation())) == 0 {
		t.Fatalf("expected library recommended tab populated in rec_rtx4070_tight: page=%q tab=%d", s.selected, s.libraryTab)
	}
	click(t, tt, l10n.TR("downloads.starter.cta.download_bundle"))
	p.advance(5 * time.Second)
	tt.Frame()
	if len(s.registry.Engines) == 0 || len(s.registry.Models) == 0 {
		t.Fatalf("expected RTX 4070 starter download to install engine and model in memory: engines=%d models=%d", len(s.registry.Engines), len(s.registry.Models))
	}

	// 4. Existing assets scene -> collapsed default state + switch starter option & Library Models tab via UI controls.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.rec_existing_collapsed")))
	tt.Frame()
	s = p.state
	if s.starterPanelExpanded() {
		t.Fatal("expected starterPanelExpanded() == false by default when assets already exist")
	}
	click(t, tt, l10n.TRf("downloads.starter.select_option_label", "id", "model-gpt-oss-20b-mxfp4-q8"))
	tt.Frame()
	if s.ensureDownloadsUI().starterChoice != 2 {
		t.Fatalf("expected starterChoice=2 in rec_existing_collapsed, got %d", s.ensureDownloadsUI().starterChoice)
	}
	click(t, tt, l10n.TR("library.tab.models"))
	tt.Frame()
	if s.libraryTab != libraryTabModels || !tt.HasText("Preview-Model-Q4.gguf") {
		t.Fatalf("expected library.tab.models to display existing models: tab=%d texts=%v", s.libraryTab, tt.Texts())
	}

	// 5. CPU fallback scene (16GB RAM, no GPU) -> fallback reason banner + switch GGUF CPU starter option.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.rec_cpu_fallback")))
	tt.Frame()
	s = p.state
	for _, want := range []string{
		deviceLabel("fallback_llama_cpp_no_compatible_polystrata_gpu"),
		"Qwen3-4B-Q4_K_M (GGUF)",
		"SmolLM2-135M-Instruct-Q4_K_M (GGUF)",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in rec_cpu_fallback: %v", want, tt.Texts())
		}
	}
	optsCPU := starterOptions(s.starterRecommendation())
	click(t, tt, l10n.TRf("downloads.starter.select_option_label", "id", optsCPU[1].ModelID))
	tt.Frame()
	if s.ensureDownloadsUI().starterChoice != 1 {
		t.Fatalf("expected starterChoice=1 in rec_cpu_fallback, got %d", s.ensureDownloadsUI().starterChoice)
	}

	// 6. Disk space blocked scene -> blocked state + redetect refreshes to unblocked Mac48 snapshot.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.rec_blocked_disk")))
	tt.Frame()
	s = p.state
	if s.starterRecommendation().Status != "blocked" || !tt.HasText(deviceLabel("insufficient_disk_space")) {
		t.Fatalf("expected blocked disk recommendation in rec_blocked_disk: %+v", s.starterRecommendation())
	}
	click(t, tt, l10n.TR("downloads.starter.redetect"))
	p.advance(time.Second)
	tt.Frame()
	if s.starterRecommendation().Status != "recommended" {
		t.Fatalf("expected redetect to refresh preview snapshot to recommended, got %q", s.starterRecommendation().Status)
	}

	assertPreviewHomeClean(t, home)
}

func TestPreviewDownloadsPolystrataAndLibraryEdgeStates(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 2200)

	// 1. Active & failed downloads -> cancel active engine download & recreate failed model download.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.downloads_active_failed")))
	tt.Frame()
	s := p.state
	if len(s.downloads) != 2 {
		t.Fatalf("expected 2 downloads in downloads_active_failed, got %d", len(s.downloads))
	}
	click(t, tt, l10n.TR("downloads.action.cancel"))
	tt.Frame()
	click(t, tt, l10n.TR("downloads.action.cancel_confirm"))
	tt.Frame()
	if s.downloads[0].State != "cancelled" || !tt.HasText(l10n.TR("downloads.action.resume")) {
		t.Fatalf("expected preview-engine cancelled with Resume button: %+v", s.downloads[0])
	}

	click(t, tt, l10n.TR("downloads.action.recreate"))
	p.advance(5 * time.Second)
	tt.Frame()
	if len(s.registry.Models) < 3 {
		t.Fatalf("expected recreated model download to install a 3rd model in memory, got %d", len(s.registry.Models))
	}

	// 2. PolyStrata guided setup & preflight/network errors -> copy fix command, finish active setup, retry failed task -> go benchmark.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.downloads_polystrata_setup")))
	tt.Frame()
	s = p.state
	if !tt.HasText("brew install cmake ninja") {
		t.Fatalf("missing preflight fix command in downloads_polystrata_setup: %v", tt.Texts())
	}
	click(t, tt, l10n.TRf("downloads.error.copy_fix_cmd_label", "index", "0"))
	p.advance(3 * time.Second)
	tt.Frame()
	// Click real Retry Install button on failed PolyStrata card -> completes and enables "Go Benchmark".
	click(t, tt, l10n.TR("downloads.polystrata.retry_install"))
	p.advance(4 * time.Second)
	tt.Frame()
	settleMotion(tt)
	if len(s.registry.Engines) == 0 || len(s.registry.Models) == 0 {
		t.Fatalf("expected retried PolyStrata setup to register engine and model: engines=%d models=%d", len(s.registry.Engines), len(s.registry.Models))
	}
	click(t, tt, l10n.TR("downloads.polystrata.go_benchmark"))
	tt.Frame()
	if s.selected != "benchmarks" || !s.benchFlowOpen || s.engine == "" || s.model == "" {
		t.Fatalf("expected go_benchmark to navigate to benchmarks with PolyStrata selected: page=%q engine=%q model=%q", s.selected, s.engine, s.model)
	}

	// 3. PolyStrata live 61.84 GiB strata_pack download -> byte progress advances on tick, then cancel via UI confirmation.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.downloads_polystrata_model")))
	tt.Frame()
	s = p.state
	initialBytes := s.downloads[0].DownloadedBytes
	if !tt.HasText("Qwen3.8-Flash-Next-Q2_0-00001-of-00002.strata") {
		t.Fatalf("missing strata shard detail in downloads_polystrata_model: %v", tt.Texts())
	}
	p.advance(2 * time.Second)
	tt.Frame()
	if s.downloads[0].DownloadedBytes <= initialBytes {
		t.Fatalf("expected live PolyStrata model bytes to advance: before=%d after=%d", initialBytes, s.downloads[0].DownloadedBytes)
	}
	click(t, tt, l10n.TR("downloads.polystrata.cancel_install"))
	tt.Frame()
	click(t, tt, l10n.TR("downloads.polystrata.cancel_install_confirm"))
	tt.Frame()
	if s.downloads[0].State != "cancelled" {
		t.Fatalf("expected live PolyStrata download cancelled via UI button, got %+v", s.downloads[0])
	}

	// 4. Library Edge States -> extra model roots, unavailable external SSD model, ineligible vLLM, one-click engine update.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.library_edge_states")))
	tt.Frame()
	s = p.state
	if !tt.HasText("DeepSeek-R1-Distill-32B-Q4_K_M.gguf") || !tt.HasText("/preview/extra-models") {
		t.Fatalf("missing external model or extra root chip in library_edge_states: %v", tt.Texts())
	}
	// Add suggested LM Studio directory and remove /preview/extra-models.
	click(t, tt, l10n.TRf("models.roots.add_suggested_label", "label", "LM Studio"))
	tt.Frame()
	if !slices.Contains(s.registry.ModelRoots, "/preview/.lmstudio/models") {
		t.Fatalf("expected suggested LM Studio root added: %v", s.registry.ModelRoots)
	}
	click(t, tt, l10n.TRf("models.roots.remove_label", "dir", "/preview/extra-models"))
	tt.Frame()
	if slices.Contains(s.registry.ModelRoots, "/preview/extra-models") {
		t.Fatalf("expected /preview/extra-models removed: %v", s.registry.ModelRoots)
	}

	// Switch to Engines tab -> check ineligible vLLM reason & execute one-click update on llama.cpp.
	click(t, tt, l10n.TR("library.tab.engines"))
	tt.Frame()
	if !tt.HasText(l10n.TR("engine.badge.ineligible")) || !tt.HasText(human("local_engine_python_venv_required")) {
		t.Fatalf("missing ineligible vLLM badge or reason on Engines tab: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("models.engine.action.check_updates"))
	tt.Frame()
	click(t, tt, l10n.TRf("models.engine.action.update_label", "name", "preview-engine · llama-server"))
	tt.Frame()
	if upd := s.engineUpdates["preview-engine · llama-server"]; upd.HasUpdate || upd.InstalledVersion != "b11146" {
		t.Fatalf("expected one-click engine update to mark b11146 installed, got %+v", upd)
	}

	assertPreviewHomeClean(t, home)
}
