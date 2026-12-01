package core

import "testing"

func TestCatalogModelURLsArePinned(t *testing.T) {
	for _, entry := range Catalog() {
		if entry.Kind != CatalogModel {
			continue
		}
		urls := []string{entry.URL}
		if entry.MirrorURL != "" {
			urls = append(urls, entry.MirrorURL)
		}
		for _, raw := range urls {
			if entry.Format == "directory" {
				if !validDirectorySource(raw) {
					t.Errorf("catalog model %s URL is not a pinned directory source: %s", entry.ID, raw)
				}
			} else if !validSource(raw) {
				t.Errorf("catalog model %s URL is not a pinned GGUF source: %s", entry.ID, raw)
			}
			if PinnedSourceRevision(raw) == "" {
				t.Errorf("PinnedSourceRevision(%s) = empty, want 40-hex revision", raw)
			}
			got, ok := CatalogEntryByURL(raw)
			if !ok || got.ID != entry.ID {
				t.Errorf("CatalogEntryByURL(%s) = (%q, %v), want %q", raw, got.ID, ok, entry.ID)
			}
			if entry.Bytes > 0 {
				total := catalogTotalBytes(raw)
				if total == nil || *total != entry.Bytes {
					t.Errorf("catalogTotalBytes(%s) = %v, want %d", raw, total, entry.Bytes)
				}
			}
		}
	}
}
