package pages

import (
	"path/filepath"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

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

	s, tt := newModelCardsTestState(t, nil)
	if s.libraryHwExpanded {
		t.Fatal("expected sidebar hardware popover to start closed")
	}
	s.libraryHwExpanded = true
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
	extra := filepath.Join(t.TempDir(), "extra-models-drive")
	s, tt := newModelCardsTestState(t, []string{extra})
	s.modelsTab = modelsTabInstalled
	tt.Frame()
	primary := emptyText(s.settings.Effective.ModelsRoot)
	requireNoTexts(t, tt, primary)
	requireTexts(t, tt, extra)

	click(t, tt, l10n.TRf("models.roots.remove_label", "dir", extra))
	tt.Frame()
	if len(s.settings.Settings.ExtraModelsRoots) != 0 {
		t.Fatalf("expected extra model root removed, remaining=%v", s.settings.Settings.ExtraModelsRoots)
	}
	persisted := s.service.Settings()
	if len(persisted.Settings.ExtraModelsRoots) != 0 {
		t.Fatalf("expected core.Service settings to persist removal, got roots=%v", persisted.Settings.ExtraModelsRoots)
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
