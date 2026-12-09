package core

import (
	"sync"
	"testing"

	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestCatalogCacheInvalidatesOnLiveSnapshotAndLocale(t *testing.T) {
	t.Cleanup(func() { SetLiveModelCatalogSnapshot(nil) })

	restoreEn := l10n.SetTestLocale(l10n.LanguageEn)
	enFam, ok := DefaultEngineCatalog().FamilyByID("llama-cpp")
	if !ok || enFam.Description == "" {
		t.Fatalf("missing en llama-cpp family: ok=%v", ok)
	}
	restoreEn()

	restoreZh := l10n.SetTestLocale(l10n.LanguageZhHans)
	zhFam, ok := DefaultEngineCatalog().FamilyByID("llama-cpp")
	if !ok || zhFam.Description == "" || zhFam.Description == enFam.Description {
		t.Fatalf("expected localized zh-Hans description distinct from en: %q vs %q", zhFam.Description, enFam.Description)
	}
	restoreZh()

	customID := "model-cache-test-custom"
	customURL := "https://example.com/models/cache-test.gguf"
	SetLiveModelCatalogSnapshot(&inferyard.ModelCatalogSnapshot{
		Families: []inferyard.ModelCatalogFamily{{
			ID: "fam-cache",
			Variants: []inferyard.ModelCatalogVariant{{
				ID: customID, Engine: "llama-cpp", Format: "gguf", URL: customURL,
				Title: inferyard.LocalizedText{En: "Cache Test Model", ZhHans: "缓存测试模型"},
			}},
		}},
	})
	got, ok := CatalogEntryByID(customID)
	if !ok || got.URL != customURL {
		t.Fatalf("CatalogEntryByID(%q) = (%+v, %v), want live snapshot entry", customID, got, ok)
	}
	if byURL, ok := CatalogEntryByURL(customURL); !ok || byURL.ID != customID {
		t.Fatalf("CatalogEntryByURL(%q) = (%+v, %v), want %q", customURL, byURL, ok, customID)
	}

	SetLiveModelCatalogSnapshot(nil)
	if _, ok := CatalogEntryByID(customID); ok {
		t.Fatalf("CatalogEntryByID(%q) still returned stale entry after snapshot clear", customID)
	}
}

func TestCatalogCacheMutationSafetyAndConcurrency(t *testing.T) {
	t.Cleanup(func() { SetLiveModelCatalogSnapshot(nil) })
	before := Catalog()
	if len(before) == 0 {
		t.Fatal("expected non-empty catalog")
	}
	firstID := before[0].ID
	before[0].ID = "mutated"
	if after := Catalog(); after[0].ID != firstID {
		t.Fatalf("mutating Catalog() slice corrupted cache: got %q, want %q", after[0].ID, firstID)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				_, _ = CatalogEntryByID("engine-macos-arm64")
				_ = DefaultEngineCatalog().Families()
				_ = CatalogEngineForPlatform("darwin", "arm64")
			}
		}()
	}
	wg.Wait()
}
