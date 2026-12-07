//go:build ui_debug && !release

package pages

import (
	"slices"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestPreviewLibraryEdgeStatesAndPolystrataDecoupled(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1280, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.library_edge_states")))
	tt.Frame()
	s := p.state
	assertHasTexts(t, tt, "library_edge_states", "DeepSeek-R1-Distill-32B-Q4_K_M.gguf", "/preview/extra-models")
	click(t, tt, l10n.TRf("models.roots.add_suggested_label", "label", "LM Studio"))
	tt.Frame()
	if !slices.Contains(s.registry.ModelRoots, "/preview/.lmstudio/models") {
		t.Fatalf("expected LM Studio root added: %v", s.registry.ModelRoots)
	}
	click(t, tt, l10n.TRf("models.roots.remove_label", "dir", "/preview/extra-models"))
	tt.Frame()
	if slices.Contains(s.registry.ModelRoots, "/preview/extra-models") {
		t.Fatalf("expected /preview/extra-models removed: %v", s.registry.ModelRoots)
	}
	click(t, tt, l10n.TR("nav.engines"))
	tt.Frame()
	assertHasTexts(t, tt, "engines", l10n.TR("common.unavailable"), human("local_engine_python_venv_required"))
	click(t, tt, l10n.TR("models.engine.action.check_updates"))
	tt.Frame()
	click(t, tt, l10n.TRf("models.engine.action.update_label", "name", "preview-engine · llama-server"))
	tt.Frame()
	if upd := s.engineUpdates["preview-engine · llama-server"]; upd.HasUpdate || upd.InstalledVersion != "b11146" {
		t.Fatalf("expected b11146 installed, got %+v", upd)
	}

	// Decoupled PolyStrata engine install + separate Strata Pack model download.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.first_use_empty")))
	s = p.state
	s.ensureDownloadsUI().hostPlatform = "darwin/arm64"
	s.selected = "engines"
	tt.Frame()
	click(t, tt, l10n.TRf("downloads.engines.versions_urls_label", "id", "polystrata"))
	tt.Frame()
	settleMotion(tt)
	if !s.ensureDownloadsUI().engineDrawerOpen || !tt.HasText(l10n.TR("downloads.engine_drawer.install_version")) {
		t.Fatalf("expected PolyStrata engine drawer with install CTA: %v", tt.Texts())
	}
	click(t, tt, l10n.TRf("downloads.engine_drawer.install_version_label", "id", "polystrata"))
	p.advance(4 * time.Second)
	tt.Frame()
	settleMotion(tt)
	if len(s.registry.Engines) != 1 || s.registry.Engines[0].Family != "polystrata" || len(s.registry.Models) != 0 {
		t.Fatalf("expected pure-engine PolyStrata install only: engines=%+v models=%+v", s.registry.Engines, s.registry.Models)
	}

	s.selected, s.modelLibrary.catalogQuery = "models", "Qwen3.8-Flash-Next"
	tt.Frame()
	entry, ok := core.CatalogEntryByID("polystrata-qwen38-q2-0")
	if !ok {
		t.Fatal("missing catalog entry polystrata-qwen38-q2-0")
	}
	click(t, tt, l10n.TRf("models.catalog.variants_aria", "model", "Qwen3.8-Flash-Next", "count", 3))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, "Q2_0 strata")
	tt.Frame()
	click(t, tt, l10n.TRf("downloads.model_drawer.download_this_label", "id", entry.ID))
	p.advance(4 * time.Second)
	tt.Frame()
	if len(s.registry.Models) != 1 || s.registry.Models[0].Format != "strata_pack" || !s.isModelEntryDownloaded(entry) {
		t.Fatalf("expected strata_pack model registered: %+v", s.registry.Models)
	}

	s.modelLibrary.catalogQuery = "Qwen3-0.6B"
	tt.Frame()
	qwen06, ok := core.CatalogEntryByID("model-qwen3-0.6b-q8")
	if !ok {
		t.Fatal("missing catalog entry model-qwen3-0.6b-q8")
	}
	click(t, tt, l10n.TRf("models.catalog.variants_aria", "model", "Qwen3-0.6B", "count", 2))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, "Q8_0 llama-cpp")
	tt.Frame()
	click(t, tt, l10n.TRf("downloads.model_drawer.download_this_label", "id", qwen06.ID))
	p.advance(4 * time.Second)
	tt.Frame()
	assertHasTexts(t, tt, "models", "Qwen3-0.6B-Q8_0 · Qwen3-0.6B-Q8_0.gguf")

	s.downloads, s.registry.Engines, s.registry.Models, s.selected = nil, nil, nil, "engines"
	tt.Frame()
	click(t, tt, l10n.TRf("downloads.engines.install_label", "id", "polystrata"))
	tt.Frame()
	if s.ensureDownloadsUI().engineDrawerOpen || len(s.downloads) != 1 || !p.polystrataReqs[s.downloads[0].TaskId].EngineOnly {
		t.Fatalf("expected direct pure-engine polystrata task: %+v", s.downloads)
	}

	assertPreviewHomeClean(t, home)
}
