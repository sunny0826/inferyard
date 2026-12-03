//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestPreviewPolystrataDecoupledEngineAndStrataPackModels(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 2200)

	// Start from an empty library on apple silicon preview host.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.downloads_polystrata_setup")))
	s := p.state
	s.downloads = nil
	s.registry.Engines = nil
	s.registry.Models = nil
	s.ensureDownloadsUI().hostPlatform = "darwin/arm64"

	// 1. Engines tab: clicking Info opens standard Engine details drawer (no model picker);
	// clicking Install directly runs pure-engine install without creating any model.
	s.selected = "library"
	s.libraryTab = libraryTabEngines
	tt.Frame()

	click(t, tt, l10n.TRf("downloads.engines.versions_urls_label", "id", "polystrata"))
	tt.Frame()
	settleMotion(tt)
	if !s.ensureDownloadsUI().engineDrawerOpen || s.ensureDownloadsUI().engineDrawerFamilyID != "polystrata" {
		t.Fatalf("expected standard engine drawer open for polystrata")
	}
	if !tt.HasText(l10n.TR("downloads.engine_drawer.install_version")) {
		t.Fatalf("expected standard Install This Version CTA in PolyStrata engine drawer: %v", tt.Texts())
	}
	click(t, tt, l10n.TRf("downloads.engine_drawer.install_version_label", "id", "polystrata"))
	p.advance(4 * time.Second)
	tt.Frame()
	settleMotion(tt)

	if len(s.registry.Engines) != 1 || s.registry.Engines[0].Family != "polystrata" {
		t.Fatalf("expected pure-engine PolyStrata install to register only the engine, got %+v", s.registry.Engines)
	}
	if len(s.registry.Models) != 0 {
		t.Fatalf("expected pure-engine PolyStrata install not to register any model, got %+v", s.registry.Models)
	}

	// 2. Models tab: Strata Pack entries appear independently alongside GGUF models;
	// details drawer exposes `inferyard model acquire-polystrata` and Download queues polystrata_model.
	s.libraryTab = libraryTabModels
	s.modelLibrary.catalogQuery = "Qwen3.8-Flash-Next"
	tt.Frame()
	entry, ok := core.CatalogEntryByID("polystrata-qwen38-q2-0")
	if !ok {
		t.Fatal("missing catalog entry polystrata-qwen38-q2-0")
	}
	click(t, tt, l10n.TRf("downloads.models.details_label", "id", entry.ID))
	tt.Frame()
	settleMotion(tt)
	if !s.ensureDownloadsUI().modelDrawerOpen || s.ensureDownloadsUI().modelDrawerID != entry.ID {
		t.Fatalf("expected model details drawer open for %s", entry.ID)
	}
	if !tt.HasText(l10n.TR("downloads.model_drawer.cli_acquire")) {
		t.Fatalf("expected CLI acquire heading in Strata Pack model drawer: %v", tt.Texts())
	}
	click(t, tt, l10n.TRf("downloads.model_drawer.download_this_label", "id", entry.ID))
	tt.Frame()
	settleMotion(tt)
	if len(s.downloads) == 0 || s.downloads[0].Kind != "polystrata_model" {
		t.Fatalf("expected polystrata_model task queued from Strata Pack model drawer, got %+v", s.downloads)
	}
	p.advance(4 * time.Second)
	tt.Frame()
	if len(s.registry.Models) != 1 || s.registry.Models[0].Format != "strata_pack" {
		t.Fatalf("expected strata_pack model registered after polystrata_model download, got %+v", s.registry.Models)
	}
	if !s.isModelEntryDownloaded(entry) {
		t.Fatalf("expected isModelEntryDownloaded(%s) == true after completion", entry.ID)
	}

	// 3. Engines tab direct Download icon button starts pure-engine install without opening drawer.
	s.downloads = nil
	s.registry.Engines = nil
	s.registry.Models = nil
	s.libraryTab = libraryTabEngines
	tt.Frame()
	click(t, tt, l10n.TRf("downloads.engines.install_label", "id", "polystrata"))
	tt.Frame()
	if s.ensureDownloadsUI().engineDrawerOpen {
		t.Fatalf("expected direct PolyStrata engine download not to open any drawer")
	}
	if len(s.downloads) != 1 || s.downloads[0].Kind != "polystrata" {
		t.Fatalf("expected direct polystrata pure-engine task queued, got %+v", s.downloads)
	}
	if req := p.polystrataReqs[s.downloads[0].TaskId]; !req.EngineOnly || req.PrebuiltSource == "" {
		t.Fatalf("expected EngineOnly=true with PrebuiltSource on direct install, got %+v", req)
	}

	assertPreviewHomeClean(t, home)
}
