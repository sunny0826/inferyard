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

	var cudaEntry CatalogEntry
	for _, entry := range Catalog() {
		if len(entry.RuntimeArchives) > 0 {
			cudaEntry = entry
			break
		}
	}
	if cudaEntry.ID == "" {
		t.Fatal("expected at least one catalog entry with RuntimeArchives")
	}
	origBytes := cudaEntry.RuntimeArchives[0].Bytes
	cudaEntry.RuntimeArchives[0].Bytes = 17
	if got, ok := CatalogEntryByID(cudaEntry.ID); !ok || got.RuntimeArchives[0].Bytes != origBytes {
		t.Fatalf("mutating RuntimeArchives corrupted CatalogEntryByID cache: got %d, want %d", got.RuntimeArchives[0].Bytes, origBytes)
	}
	if got, ok := CatalogEntryByURL(cudaEntry.URL); !ok || got.RuntimeArchives[0].Bytes != origBytes {
		t.Fatalf("mutating RuntimeArchives corrupted CatalogEntryByURL cache: got %d, want %d", got.RuntimeArchives[0].Bytes, origBytes)
	}

	reg := DefaultEngineCatalog()
	reg.Register(StaticEngineProvider{Family: EngineFamilyCatalog{ID: "temp-custom-family", Name: "Temp"}})
	reg.Register(StaticEngineProvider{Family: EngineFamilyCatalog{
		ID:       "llama-cpp",
		Releases: []EngineRelease{{ID: "temp-injected-release", Version: "99.0"}},
	}})
	fresh := DefaultEngineCatalog()
	if _, ok := fresh.FamilyByID("temp-custom-family"); ok {
		t.Fatal("Register on DefaultEngineCatalog() leaked new family into shared cache")
	}
	llamaFam, ok := fresh.FamilyByID("llama-cpp")
	if !ok {
		t.Fatal("missing llama-cpp family in fresh DefaultEngineCatalog()")
	}
	for _, rel := range llamaFam.Releases {
		if rel.ID == "temp-injected-release" {
			t.Fatal("Register on DefaultEngineCatalog() mutated cached llama-cpp releases")
		}
	}

	if vllm, ok := CatalogEntryByID("engine-vllm"); !ok || vllm.Revision != "v0.31.0" {
		t.Fatalf("engine-vllm Revision = %q (ok=%v), want v0.31.0", vllm.Revision, ok)
	}
	if vllmMetal, ok := CatalogEntryByID("engine-vllm-metal"); !ok || vllmMetal.Revision != "v0.31.0" {
		t.Fatalf("engine-vllm-metal Revision = %q (ok=%v), want v0.31.0", vllmMetal.Revision, ok)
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
