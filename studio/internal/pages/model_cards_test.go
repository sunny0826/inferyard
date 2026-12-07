//go:build ui_debug && !release

package pages

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func loadModelCardsPreview(t *testing.T, sceneKey string, w, h int) (*previewSession, *ui.Tester) {
	t.Helper()
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel(sceneKey)))
	tt := previewTester(p, w, h)
	tt.Frame()
	return p, tt
}

func TestModelCardsRenderMetadataAndHomepageActions(t *testing.T) {
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.library_model_cards")))
	tt := previewTester(p, 1280, 2400)
	tt.Frame()
	requireTexts(t, tt, "Qwen3-4B-Q4_K_M.gguf", "40K", "27B", "PTQ1_0")

	topRightOpenDir := l10n.TRf("models.action.open_dir_label", "name", "Qwen3-4B-Q4_K_M.gguf")
	requireNoRole(t, tt, ui.RoleButton, topRightOpenDir)

	dirTrigger := l10n.TRf("models.card.dir_popover_label", "name", "Qwen3-4B-Q4_K_M.gguf")
	requireRole(t, tt, ui.RoleButton, dirTrigger)
	click(t, tt, dirTrigger)
	tt.Frame()
	if !tt.HasText(p.state.registry.Models[0].Path) {
		t.Fatalf("expected popover to display absolute path %q, texts=%v", p.state.registry.Models[0].Path, tt.Texts())
	}

	copyLabel := l10n.TRf("models.card.copy_path_label", "name", "Qwen3-4B-Q4_K_M.gguf")
	requireRole(t, tt, ui.RoleButton, copyLabel)
	requireRole(t, tt, ui.RoleButton, topRightOpenDir)
	click(t, tt, copyLabel)
	tt.Frame()
	requireTexts(t, tt, l10n.TRf("downloads.toast.copied_preview", "label", l10n.TR("models.card.path_title")))
	click(t, tt, dirTrigger)
	tt.Frame()

	hfNode := requireRole(t, tt, ui.RoleButton, l10n.TRf("models.card.homepage_source_label", "source", "Hugging Face", "name", "Qwen3-4B-Q4_K_M.gguf"))
	msNode := requireRole(t, tt, ui.RoleButton, l10n.TRf("models.card.homepage_source_label", "source", "ModelScope", "name", "Qwen3-4B-Q4_K_M.gguf"))
	if hfNode.Bounds.W > 36 || msNode.Bounds.W > 36 {
		t.Fatalf("expected compact icon homepage buttons (<=36px), got HF=%.1f MS=%.1f", hfNode.Bounds.W, msNode.Bounds.W)
	}

	qwenEntry, ok := core.CatalogEntryByID("model-qwen3-4b-q4km")
	if !ok {
		t.Fatal("expected qwen3-4b catalog entry")
	}
	p.state.modelLibrary.catalogQuery = "Qwen3-4B"
	tt.Frame()
	catalogHF := l10n.TRf("models.card.homepage_source_label", "source", "Hugging Face", "name", modelCatalogTitle(qwenEntry))
	catalogMS := l10n.TRf("models.card.homepage_source_label", "source", "ModelScope", "name", modelCatalogTitle(qwenEntry))
	requireRole(t, tt, ui.RoleButton, catalogHF)
	requireRole(t, tt, ui.RoleButton, catalogMS)
	wantToast := l10n.TRf("downloads.toast.opened_url_preview", "label", modelCatalogTitle(qwenEntry))
	for _, btn := range []string{catalogHF, catalogMS} {
		click(t, tt, btn)
		tt.Frame()
		requireTexts(t, tt, wantToast)
	}

	for _, label := range []string{
		l10n.TRf("models.card.homepage_label", "name", "Custom-Local-Llama-8B-Q5_K_M.gguf"),
		l10n.TRf("models.card.homepage_source_label", "source", "Hugging Face", "name", "Custom-Local-Llama-8B-Q5_K_M.gguf"),
		l10n.TRf("models.card.homepage_source_label", "source", "ModelScope", "name", "Custom-Local-Llama-8B-Q5_K_M.gguf"),
	} {
		requireNoRole(t, tt, ui.RoleButton, label)
	}
}

func TestModelCardsSearchAndPagination(t *testing.T) {
	p, tt := loadModelCardsPreview(t, "preview.scene.library_model_cards", 1280, 2400)
	requireTexts(t, tt, "Qwen3-4B-Q4_K_M.gguf")
	requireNoTexts(t, tt, "DeepSeek-R1-Distill-32B-Q4_K_M.gguf")
	click(t, tt, l10n.TR("models.pagination.next")+" · "+l10n.TR("models.section.installed_models"))
	tt.Frame()
	requireTexts(t, tt, "DeepSeek-R1-Distill-32B-Q4_K_M.gguf")
	requireNoTexts(t, tt, "Custom-Local-Llama-8B-Q5_K_M.gguf")

	p.state.modelLibrary.installedQuery = "DeepSeek"
	tt.Frame()
	if p.state.modelLibrary.installedPage != 0 {
		t.Fatalf("installedPage = %d, want 0", p.state.modelLibrary.installedPage)
	}
	requireTexts(t, tt, "DeepSeek-R1-Distill-32B-Q4_K_M.gguf")
	p.state.modelLibrary.installedQuery = "nonexistent-xyz"
	tt.Frame()
	requireTexts(t, tt, l10n.TR("models.search.no_match_title"))
}

func TestModelCatalogHomepageFollowsSource(t *testing.T) {
	entry, ok := core.CatalogEntryByID("model-qwen3-4b-q4km")
	if !ok {
		t.Fatal("missing catalog entry")
	}
	hfLinks := modelCatalogHomepages(entry, "huggingface")
	if len(hfLinks) != 2 || hfLinks[0].URL != "https://huggingface.co/Qwen/Qwen3-4B-GGUF" || hfLinks[0].SourceLabel != "Hugging Face" ||
		hfLinks[1].URL != "https://modelscope.cn/Qwen/Qwen3-4B-GGUF" || hfLinks[1].SourceLabel != "ModelScope" {
		t.Fatalf("unexpected huggingface-preferred homepages: %+v", hfLinks)
	}
	msLinks := modelCatalogHomepages(entry, "modelscope")
	if len(msLinks) != 2 || msLinks[0].URL != "https://modelscope.cn/Qwen/Qwen3-4B-GGUF" || msLinks[0].SourceLabel != "ModelScope" ||
		msLinks[1].URL != "https://huggingface.co/Qwen/Qwen3-4B-GGUF" || msLinks[1].SourceLabel != "Hugging Face" {
		t.Fatalf("unexpected modelscope-preferred homepages: %+v", msLinks)
	}
	if slug := modelCatalogRepoSlug(hfLinks[0].URL); slug != "Qwen/Qwen3-4B-GGUF" {
		t.Fatalf("unexpected repo slug: %q", slug)
	}
	mlxEntry, ok := core.CatalogEntryByID("model-qwen3-0.6b-mlx")
	if !ok {
		t.Fatal("missing mlx catalog entry")
	}
	if mlxLinks := modelCatalogHomepages(mlxEntry, "modelscope"); len(mlxLinks) != 1 || mlxLinks[0].SourceLabel != "Hugging Face" {
		t.Fatalf("expected single Hugging Face homepage, got %+v", mlxLinks)
	}
}

func TestModelCardMetaHelpersAndSidebarHardwarePopover(t *testing.T) {
	if formatModelBrandArch("qwen3") != "Qwen3" || formatModelBrandArch("llama") != "Llama" || inferModelParamBadge("Custom-Local-Llama-8B-Q5_K_M.gguf") != "8B" {
		t.Fatal("brand arch or param badge mismatch")
	}
	s := &viewState{}
	custom := core.ModelAsset{Name: "My-Custom-Model.gguf", Format: "gguf", SourceURL: "https://modelscope.cn/models/acme/My-Custom-GGUF", Path: "/tmp/models/My-Custom-Model.gguf"}
	if links, _ := s.installedModelHomepages(custom, "huggingface"); len(links) != 1 || links[0].URL != custom.SourceURL || links[0].SourceLabel != "ModelScope" {
		t.Fatalf("installedModelHomepages(custom) = %+v", links)
	}
	installedCatalog := core.ModelAsset{Name: "Qwen3-4B-Q4_K_M.gguf", Format: "gguf", SourceURL: "https://modelscope.cn/models/Qwen/Qwen3-4B-GGUF", Path: "/tmp/models/Qwen3-4B-Q4_K_M.gguf"}
	if links, matched := s.installedModelHomepages(installedCatalog, "huggingface"); matched == nil || len(links) != 2 || links[0].SourceLabel != "ModelScope" || links[1].SourceLabel != "Hugging Face" {
		t.Fatalf("installedModelHomepages(catalog) = (%+v, %v)", links, matched)
	}

	p, tt := loadModelCardsPreview(t, "preview.scene.library_model_cards", 1280, 1200)
	if p.state.libraryHwExpanded {
		t.Fatal("expected sidebar hardware popover to start closed")
	}
	p.state.libraryHwExpanded = true
	tt.Frame()
	requireTexts(t, tt, l10n.TR("library.hw.ready"))
}

func TestRemoteInstalledModelHomepageIsolation(t *testing.T) {
	s := &viewState{assetsViewState: assetsViewState{downloads: []core.DownloadTask{{Kind: "model", OutDir: "/shared/models/custom", SourceUrl: "https://huggingface.co/hub/Local-Leak/resolve/main/m.gguf"}}}}
	node := core.NodeSnapshot{}
	if links, _ := s.remoteInstalledModelHomepages(node, core.ModelAsset{Name: "Unrelated-Custom.gguf", Format: "gguf", Path: "/shared/models/custom/Unrelated-Custom.gguf"}, "huggingface"); len(links) != 0 {
		t.Fatalf("remote homepage leaked local Hub downloads: %+v", links)
	}
	node.Downloads = []core.RemoteDownloadTask{
		{Kind: "model", State: "done", OutPath: `C:\models\custom`, SourceURL: "https://huggingface.co/acme/Remote-Custom-GGUF/resolve/main/Remote-Custom.gguf"},
		{Kind: "model", State: "done", OutPath: `C:\models\custom`, SourceURL: "https://modelscope.cn/models/acme/Remote-Custom-GGUF/resolve/master/Remote-Custom.gguf"},
		{Kind: "model", State: "failed", OutPath: `C:\models\custom`, SourceURL: "https://huggingface.co/acme/Failed-Retry/resolve/main/Remote-Custom.gguf"},
	}
	if links, _ := s.remoteInstalledModelHomepages(node, core.ModelAsset{Name: "Remote-Custom.gguf", Format: "gguf", Path: `C:\models\custom\Remote-Custom.gguf`}, "huggingface"); len(links) != 1 || links[0].URL != "https://modelscope.cn/models/acme/Remote-Custom-GGUF" || links[0].SourceLabel != "ModelScope" {
		t.Fatalf("expected latest completed remote download fallback, got %+v", links)
	}
	if links, matched := s.remoteInstalledModelHomepages(node, core.ModelAsset{Name: "Qwen3-4B-Q4_K_M.gguf", Format: "gguf", Path: `C:\models\Qwen3-4B-Q4_K_M.gguf`}, "modelscope"); matched == nil || len(links) != 2 || links[0].SourceLabel != "ModelScope" || links[1].SourceLabel != "Hugging Face" {
		t.Fatalf("unexpected remote catalog homepages: (%+v, %v)", links, matched)
	}
}

func TestLocalExtraModelRootRemovableChipAndPlatformSplit(t *testing.T) {
	p, _ := loadModelCardsPreview(t, "preview.scene.library_model_cards", 1280, 1200)
	primary, extra := "/preview/primary-models", "/preview/extra-models-drive"
	p.state.settings.Effective.ModelsRoot = &primary
	p.state.settings.Settings.ExtraModelsRoots = []string{extra}
	p.state.settings.Effective.ExtraModelsRoots = []string{extra}
	p.state.registry.ModelRoots = []string{primary, extra}

	tt := previewTester(p, 1280, 1200)
	tt.Frame()
	requireNoTexts(t, tt, primary)
	requireTexts(t, tt, extra)
	click(t, tt, l10n.TRf("models.roots.remove_label", "dir", extra))
	tt.Frame()
	if len(p.state.settings.Settings.ExtraModelsRoots) != 0 {
		t.Fatalf("expected extra model root removed, remaining=%v", p.state.settings.Settings.ExtraModelsRoots)
	}

	supported, other := splitDownloadableCatalogModels("windows-amd64")
	if len(supported) == 0 || len(other) == 0 {
		t.Fatalf("expected both supported (%d) and other (%d) models for windows-amd64", len(supported), len(other))
	}
	for _, entry := range other {
		if entry.Platform == "any" || entry.Platform == "windows-amd64" {
			t.Fatalf("unexpected platform %q in otherPlatform list", entry.Platform)
		}
	}
}

func TestDownloadedModelCardTitleAndDropdownLabel(t *testing.T) {
	p, tt := loadModelCardsPreview(t, "preview.scene.task_preparation", 1280, 2400)
	p.state.navigateTo("models", "")
	tt.Frame()
	entry, ok := core.CatalogEntryByID("model-qwen3-0.6b-q8")
	if !ok {
		t.Fatal("missing catalog entry model-qwen3-0.6b-q8")
	}
	p.startDownload(previewDownload{kind: "model", source: entry.URL})
	p.advance(5 * time.Second)
	tt.Frame()
	if len(p.state.downloads) == 0 || p.state.downloads[0].State != "done" {
		t.Fatalf("expected simulated download to finish, got %+v", p.state.downloads)
	}

	assertCard := func(cardTitle, formatBadge string) {
		t.Helper()
		b := requireRole(t, tt, ui.RoleGroup, cardTitle).Bounds
		hasTitle, hasFormat := false, false
		for _, node := range tt.AccessAll() {
			r := node.Bounds
			if node.Role == ui.RoleText && r.X >= b.X && r.Y >= b.Y && r.X+r.W <= b.X+b.W && r.Y+r.H <= b.Y+b.H {
				hasTitle = hasTitle || node.Name == cardTitle
				hasFormat = hasFormat || node.Name == formatBadge
			}
		}
		if !hasTitle || !hasFormat {
			t.Fatalf("card %q missing scoped texts (hasTitle=%v hasFormat=%v wantFormat=%q)", cardTitle, hasTitle, hasFormat, formatBadge)
		}
	}
	wantCardTitle := "Qwen3-0.6B-Q8_0 · Qwen3-0.6B-Q8_0.gguf"
	assertCard(wantCardTitle, "GGUF")
	if got := modelLabel(p.state.registry.Models[len(p.state.registry.Models)-1]); got != wantCardTitle+" · GGUF" {
		t.Fatalf("modelLabel = %q, want %q", got, wantCardTitle+" · GGUF")
	}

	p.state.registry.Models = append(p.state.registry.Models, core.ModelAsset{Name: "Qwen3.6-35B-A3B", Format: "strata_pack", Path: "/preview/models/strata-qwen.json", Available: true})
	tt.Frame()
	if got := l10n.T(l10n.LanguageZhHans, "core.engine_catalog.model_format.polystrata_pack"); !strings.Contains(got, "PolyStrata") || strings.Contains(got, "Strata Pack") {
		t.Fatalf("unexpected zh-Hans strata_pack label %q", got)
	}
	assertCard("Qwen3.6-35B-A3B", core.ModelFormatLabel("strata_pack"))
	if got := modelLabel(p.state.registry.Models[len(p.state.registry.Models)-1]); got != "Qwen3.6-35B-A3B · PolyStrata" {
		t.Fatalf("strata modelLabel = %q", got)
	}
}

func TestDesignSystemDotsEngineShowcaseRendersAndMorphs(t *testing.T) {
	p := newPreviewSession(context.Background())
	p.openDesignSystemScene()
	dark := false
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(studioThemeFor(c, dark))
		ui.Column(c).Fill().Padding(16).Background(tokens(c).Color.Canvas).Children(func() { p.dsDotsEngineCard(c) })
	}, 1160, 440)
	tt.Frame()
	tt.Advance(240 * time.Millisecond)
	dark = true
	tt.Frame()
	for _, step := range []struct {
		key string
		dur time.Duration
	}{
		{"preview.ds.dots.state_done", 950 * time.Millisecond},
		{"common.state.failed", 950 * time.Millisecond},
		{"preview.ds.dots.step_progress", 100 * time.Millisecond},
	} {
		click(t, tt, l10n.TR(step.key))
		tt.Advance(step.dur)
	}
}
