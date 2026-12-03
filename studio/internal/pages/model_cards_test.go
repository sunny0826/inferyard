//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestModelCardsRenderMetadataAndHomepageActions(t *testing.T) {
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.library_model_cards")))
	tt := previewTester(p, 1280, 2400)
	tt.Frame()

	// Installed model card shows rich metadata without inline full path text or top-right open-dir button
	if !tt.HasText("Qwen3-4B-Q4_K_M.gguf") {
		t.Fatalf("expected installed model title on card, texts=%v", tt.Texts())
	}
	if !tt.HasText("40K") || !tt.HasText("27B") || !tt.HasText("PTQ1_0") {
		t.Fatalf("expected context, parameter, and quantization specs on cards, texts=%v", tt.Texts())
	}
	topRightOpenDir := l10n.TRf("models.action.open_dir_label", "name", "Qwen3-4B-Q4_K_M.gguf")
	if _, found := tt.AccessByRole(ui.RoleButton, topRightOpenDir); found {
		t.Fatalf("expected top-right open directory button to be removed before popover opens: %q", topRightOpenDir)
	}

	// Bottom-right folder icon opens popover with absolute path, copy action, and local open-dir action
	dirTrigger := l10n.TRf("models.card.dir_popover_label", "name", "Qwen3-4B-Q4_K_M.gguf")
	if _, found := tt.AccessByRole(ui.RoleButton, dirTrigger); !found {
		t.Fatalf("expected bottom-right folder icon trigger %q", dirTrigger)
	}
	click(t, tt, dirTrigger)
	tt.Frame()
	if !tt.HasText(p.state.registry.Models[0].Path) {
		t.Fatalf("expected popover to display absolute path %q, texts=%v", p.state.registry.Models[0].Path, tt.Texts())
	}
	copyLabel := l10n.TRf("models.card.copy_path_label", "name", "Qwen3-4B-Q4_K_M.gguf")
	if _, found := tt.AccessByRole(ui.RoleButton, copyLabel); !found {
		t.Fatalf("expected copy path button %q inside dir popover", copyLabel)
	}
	if _, found := tt.AccessByRole(ui.RoleButton, topRightOpenDir); !found {
		t.Fatalf("expected local open directory action %q inside dir popover", topRightOpenDir)
	}
	click(t, tt, copyLabel)
	tt.Frame()
	wantCopyToast := l10n.TRf("downloads.toast.copied_preview", "label", l10n.TR("models.card.path_title"))
	if !tt.HasText(wantCopyToast) {
		t.Fatalf("expected copy path toast %q, texts=%v", wantCopyToast, tt.Texts())
	}
	// Close popover by toggling trigger
	click(t, tt, dirTrigger)
	tt.Frame()

	// Installed catalog model card renders compact Hugging Face and ModelScope icon links
	installedHF := l10n.TRf("models.card.homepage_source_label", "source", "Hugging Face", "name", "Qwen3-4B-Q4_K_M.gguf")
	installedMS := l10n.TRf("models.card.homepage_source_label", "source", "ModelScope", "name", "Qwen3-4B-Q4_K_M.gguf")
	hfNode, found := tt.AccessByRole(ui.RoleButton, installedHF)
	if !found {
		t.Fatalf("expected installed model Hugging Face button %q", installedHF)
	}
	msNode, found := tt.AccessByRole(ui.RoleButton, installedMS)
	if !found {
		t.Fatalf("expected installed model ModelScope button %q", installedMS)
	}
	if hfNode.Bounds.W > 36 || msNode.Bounds.W > 36 {
		t.Fatalf("expected compact icon homepage buttons (<=36px each), got HF=%.1f MS=%.1f", hfNode.Bounds.W, msNode.Bounds.W)
	}

	// Catalog model homepage clicks (use search to bring Qwen3-4B onto page 1 deterministically)
	qwenEntry, ok := core.CatalogEntryByID("model-qwen3-4b-q4km")
	if !ok {
		t.Fatal("expected qwen3-4b catalog entry")
	}
	p.state.modelLibrary.catalogQuery = "Qwen3-4B"
	tt.Frame()
	catalogHF := l10n.TRf("models.card.homepage_source_label", "source", "Hugging Face", "name", modelCatalogTitle(qwenEntry))
	catalogMS := l10n.TRf("models.card.homepage_source_label", "source", "ModelScope", "name", modelCatalogTitle(qwenEntry))
	if _, found := tt.AccessByRole(ui.RoleButton, catalogHF); !found {
		t.Fatalf("expected catalog Hugging Face button %q after search", catalogHF)
	}
	if _, found := tt.AccessByRole(ui.RoleButton, catalogMS); !found {
		t.Fatalf("expected catalog ModelScope button %q after search", catalogMS)
	}
	click(t, tt, catalogHF)
	tt.Frame()
	wantToast := l10n.TRf("downloads.toast.opened_url_preview", "label", modelCatalogTitle(qwenEntry))
	if !tt.HasText(wantToast) {
		t.Fatalf("expected Hugging Face click to render preview open toast %q, texts=%v", wantToast, tt.Texts())
	}
	click(t, tt, catalogMS)
	tt.Frame()
	if !tt.HasText(wantToast) {
		t.Fatalf("expected ModelScope click to render preview open toast %q, texts=%v", wantToast, tt.Texts())
	}

	// Local-only unknown model does not fabricate a homepage link
	for _, label := range []string{
		l10n.TRf("models.card.homepage_label", "name", "Custom-Local-Llama-8B-Q5_K_M.gguf"),
		l10n.TRf("models.card.homepage_source_label", "source", "Hugging Face", "name", "Custom-Local-Llama-8B-Q5_K_M.gguf"),
		l10n.TRf("models.card.homepage_source_label", "source", "ModelScope", "name", "Custom-Local-Llama-8B-Q5_K_M.gguf"),
	} {
		if _, found := tt.AccessByRole(ui.RoleButton, label); found {
			t.Fatalf("unexpected fabricated homepage button for local-only model: %q", label)
		}
	}
}

func TestModelCardsSearchAndPagination(t *testing.T) {
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.library_model_cards")))
	tt := previewTester(p, 1280, 2400)
	tt.Frame()

	// Page 1 shows first 4 installed models, page 2 shows remaining 2
	if !tt.HasText("Qwen3-4B-Q4_K_M.gguf") || tt.HasText("DeepSeek-R1-Distill-32B-Q4_K_M.gguf") {
		t.Fatalf("expected page 1 to show first 4 models and hide 6th model")
	}
	nextInstalled := l10n.TR("models.pagination.next") + " · installed-models-pager"
	click(t, tt, nextInstalled)
	tt.Frame()
	if !tt.HasText("DeepSeek-R1-Distill-32B-Q4_K_M.gguf") || tt.HasText("Custom-Local-Llama-8B-Q5_K_M.gguf") {
		t.Fatalf("expected page 2 to show 5th-6th installed models")
	}

	// Search filters installed models and resets to page 1
	p.state.modelLibrary.installedQuery = "DeepSeek"
	tt.Frame()
	if p.state.modelLibrary.installedPage != 0 || !tt.HasText("DeepSeek-R1-Distill-32B-Q4_K_M.gguf") {
		t.Fatalf("expected search to reset page to 0 and match DeepSeek")
	}
	p.state.modelLibrary.installedQuery = "nonexistent-xyz"
	tt.Frame()
	if !tt.HasText(l10n.TR("models.search.no_match_title")) {
		t.Fatalf("expected no-match empty state when query matches nothing")
	}
}

func TestModelCatalogHomepageFollowsSource(t *testing.T) {
	entry, ok := core.CatalogEntryByID("model-qwen3-4b-q4km")
	if !ok {
		t.Fatal("missing catalog entry")
	}
	hfLinks := modelCatalogHomepages(entry, "huggingface")
	if len(hfLinks) != 2 ||
		hfLinks[0].URL != "https://huggingface.co/Qwen/Qwen3-4B-GGUF" || hfLinks[0].SourceLabel != "Hugging Face" ||
		hfLinks[1].URL != "https://modelscope.cn/Qwen/Qwen3-4B-GGUF" || hfLinks[1].SourceLabel != "ModelScope" {
		t.Fatalf("unexpected huggingface-preferred homepages: %+v", hfLinks)
	}
	msLinks := modelCatalogHomepages(entry, "modelscope")
	if len(msLinks) != 2 ||
		msLinks[0].URL != "https://modelscope.cn/Qwen/Qwen3-4B-GGUF" || msLinks[0].SourceLabel != "ModelScope" ||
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
	mlxLinks := modelCatalogHomepages(mlxEntry, "modelscope")
	if len(mlxLinks) != 1 || mlxLinks[0].SourceLabel != "Hugging Face" {
		t.Fatalf("expected single Hugging Face homepage for entry without mirror, got %+v", mlxLinks)
	}
}

func TestModelCardMetaHelpersAndSidebarHardwarePopover(t *testing.T) {
	if got := formatModelBrandArch("qwen3"); got != "Qwen3" {
		t.Fatalf("formatModelBrandArch(qwen3) = %q, want Qwen3", got)
	}
	if got := formatModelBrandArch("llama"); got != "Llama" {
		t.Fatalf("formatModelBrandArch(llama) = %q, want Llama", got)
	}
	if got := inferModelParamBadge("Custom-Local-Llama-8B-Q5_K_M.gguf"); got != "8B" {
		t.Fatalf("inferModelParamBadge = %q, want 8B", got)
	}

	s := &viewState{}
	custom := core.ModelAsset{
		Name:      "My-Custom-Model.gguf",
		Format:    "gguf",
		SourceURL: "https://modelscope.cn/models/acme/My-Custom-GGUF",
		Path:      "/tmp/models/My-Custom-Model.gguf",
	}
	links, _ := s.installedModelHomepages(custom, "huggingface")
	if len(links) != 1 || links[0].URL != "https://modelscope.cn/models/acme/My-Custom-GGUF" || links[0].SourceLabel != "ModelScope" {
		t.Fatalf("installedModelHomepages(custom SourceURL) = %+v", links)
	}

	// Installed catalog model with /models/ ModelScope receipt deduplicates ModelScope and appends Hugging Face
	installedCatalog := core.ModelAsset{
		Name:      "Qwen3-4B-Q4_K_M.gguf",
		Format:    "gguf",
		SourceURL: "https://modelscope.cn/models/Qwen/Qwen3-4B-GGUF",
		Path:      "/tmp/models/Qwen3-4B-Q4_K_M.gguf",
	}
	catalogLinks, matched := s.installedModelHomepages(installedCatalog, "huggingface")
	if matched == nil || len(catalogLinks) != 2 ||
		catalogLinks[0].URL != "https://modelscope.cn/models/Qwen/Qwen3-4B-GGUF" || catalogLinks[0].SourceLabel != "ModelScope" ||
		catalogLinks[1].URL != "https://huggingface.co/Qwen/Qwen3-4B-GGUF" || catalogLinks[1].SourceLabel != "Hugging Face" {
		t.Fatalf("installedModelHomepages(catalog + SourceURL) = (%+v, %v)", catalogLinks, matched)
	}

	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.library_model_cards")))
	tt := previewTester(p, 1280, 1200)
	tt.Frame()
	if p.state.libraryHwExpanded {
		t.Fatal("expected sidebar hardware popover to start closed")
	}
	p.state.libraryHwExpanded = true
	tt.Frame()
	if !tt.HasText(l10n.TR("library.hw.ready")) {
		t.Fatalf("expected hardware readiness badge inside sidebar hardware popover, texts=%v", tt.Texts())
	}
}

func TestRemoteInstalledModelHomepageIsolation(t *testing.T) {
	s := &viewState{
		downloads: []core.DownloadTask{
			{
				Kind:      "model",
				OutDir:    "/shared/models/custom",
				SourceUrl: "https://huggingface.co/hub/Local-Leak/resolve/main/m.gguf",
			},
		},
	}
	remoteModel := core.ModelAsset{
		Name:   "Unrelated-Custom.gguf",
		Format: "gguf",
		Path:   "/shared/models/custom/Unrelated-Custom.gguf",
	}
	node := core.NodeSnapshot{}
	if links, _ := s.remoteInstalledModelHomepages(node, remoteModel, "huggingface"); len(links) != 0 {
		t.Fatalf("expected remote homepage not to fall back to local Hub downloads, got %+v", links)
	}

	winModel := core.ModelAsset{
		Name:   "Remote-Custom.gguf",
		Format: "gguf",
		Path:   `C:\models\custom\Remote-Custom.gguf`,
	}
	node.Downloads = []core.RemoteDownloadTask{
		{
			Kind:      "model",
			State:     "done",
			OutPath:   `C:\models\custom`,
			SourceURL: "https://huggingface.co/acme/Remote-Custom-GGUF/resolve/main/Remote-Custom.gguf",
		},
		{
			Kind:      "model",
			State:     "done",
			OutPath:   `C:\models\custom`,
			SourceURL: "https://modelscope.cn/models/acme/Remote-Custom-GGUF/resolve/master/Remote-Custom.gguf",
		},
		{
			Kind:      "model",
			State:     "failed",
			OutPath:   `C:\models\custom`,
			SourceURL: "https://huggingface.co/acme/Failed-Retry/resolve/main/Remote-Custom.gguf",
		},
	}
	links, _ := s.remoteInstalledModelHomepages(node, winModel, "huggingface")
	if len(links) != 1 || links[0].URL != "https://modelscope.cn/models/acme/Remote-Custom-GGUF" || links[0].SourceLabel != "ModelScope" {
		t.Fatalf("expected latest completed remote node download fallback, got %+v", links)
	}

	remoteCatalogModel := core.ModelAsset{
		Name:   "Qwen3-4B-Q4_K_M.gguf",
		Format: "gguf",
		Path:   `C:\models\Qwen3-4B-Q4_K_M.gguf`,
	}
	remoteCatalogLinks, matched := s.remoteInstalledModelHomepages(node, remoteCatalogModel, "modelscope")
	if matched == nil || len(remoteCatalogLinks) != 2 ||
		remoteCatalogLinks[0].SourceLabel != "ModelScope" || remoteCatalogLinks[1].SourceLabel != "Hugging Face" {
		t.Fatalf("expected remote installed catalog model to include both ModelScope and Hugging Face, got (%+v, %v)", remoteCatalogLinks, matched)
	}
}

func TestLocalExtraModelRootRemovableChip(t *testing.T) {
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.library_model_cards")))
	primary := "/preview/primary-models"
	extra := "/preview/extra-models-drive"
	p.state.settings.Effective.ModelsRoot = &primary
	p.state.settings.Settings.ExtraModelsRoots = []string{extra}
	p.state.settings.Effective.ExtraModelsRoots = []string{extra}
	p.state.registry.ModelRoots = []string{primary, extra}

	tt := previewTester(p, 1280, 1200)
	tt.Frame()
	if tt.HasText(primary) {
		t.Fatalf("primary model root should not render as a directory row")
	}
	if !tt.HasText(extra) {
		t.Fatalf("expected added extra model root chip to render, texts=%v", tt.Texts())
	}
	rmLabel := l10n.TRf("models.roots.remove_label", "dir", extra)
	click(t, tt, rmLabel)
	tt.Frame()
	if len(p.state.settings.Settings.ExtraModelsRoots) != 0 {
		t.Fatalf("expected extra model root to be removed, remaining=%v", p.state.settings.Settings.ExtraModelsRoots)
	}
}

func TestSplitDownloadableCatalogModelsByPlatform(t *testing.T) {
	supported, other := splitDownloadableCatalogModels("windows-amd64")
	if len(supported) == 0 {
		t.Fatal("expected supported catalog models for windows-amd64")
	}
	if len(other) == 0 {
		t.Fatal("expected other-platform catalog models (e.g. macOS MLX) for windows-amd64")
	}
	for _, entry := range other {
		if entry.Platform == "any" || entry.Platform == "windows-amd64" {
			t.Fatalf("unexpected platform %q in otherPlatform list", entry.Platform)
		}
	}
}

func TestDownloadedModelCardTitleAndDropdownLabel(t *testing.T) {
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_preparation")))
	tt := previewTester(p, 1280, 2400)
	tt.Frame()

	p.state.navigateTo("library", "")
	p.state.libraryTab = libraryTabModels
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

	wantCardTitle := "Qwen3-0.6B-Q8_0 · Qwen3-0.6B-Q8_0.gguf"
	assertInstalledModelCardTexts := func(cardTitle, formatBadge string) {
		t.Helper()
		cardGroup, found := tt.AccessByRole(ui.RoleGroup, cardTitle)
		if !found {
			t.Fatalf("expected RoleGroup card %q in accessibility tree", cardTitle)
		}
		b := cardGroup.Bounds
		inCard := func(r ui.Rect) bool {
			return r.X >= b.X && r.Y >= b.Y && r.X+r.W <= b.X+b.W && r.Y+r.H <= b.Y+b.H
		}
		hasTitle, hasFormat := false, false
		for _, node := range tt.AccessAll() {
			if node.Role == ui.RoleText && inCard(node.Bounds) {
				if node.Name == cardTitle {
					hasTitle = true
				}
				if node.Name == formatBadge {
					hasFormat = true
				}
			}
		}
		if !hasTitle || !hasFormat {
			t.Fatalf("card %q missing scoped texts (hasTitle=%v hasFormat=%v wantFormat=%q)", cardTitle, hasTitle, hasFormat, formatBadge)
		}
	}
	assertInstalledModelCardTexts(wantCardTitle, "GGUF")
	lastModel := p.state.registry.Models[len(p.state.registry.Models)-1]
	if got := modelLabel(lastModel); got != wantCardTitle+" · GGUF" {
		t.Fatalf("modelLabel = %q, want %q", got, wantCardTitle+" · GGUF")
	}

	p.state.registry.Models = append(p.state.registry.Models, core.ModelAsset{
		Name:      "Qwen3.6-35B-A3B",
		Format:    "strata_pack",
		Path:      "/preview/models/strata-qwen.json",
		Available: true,
	})
	tt.Frame()
	wantStrataBadge := l10n.T(l10n.LanguageZhHans, "core.engine_catalog.model_format.polystrata_pack")
	if wantStrataBadge != "PolyStrata 模型包" {
		t.Fatalf("unexpected zh-Hans strata_pack label %q", wantStrataBadge)
	}
	assertInstalledModelCardTexts("Qwen3.6-35B-A3B", core.ModelFormatLabel("strata_pack"))
	strataModel := p.state.registry.Models[len(p.state.registry.Models)-1]
	if got := modelLabel(strataModel); got != "Qwen3.6-35B-A3B · PolyStrata" {
		t.Fatalf("strata modelLabel = %q, want Qwen3.6-35B-A3B · PolyStrata", got)
	}
}
