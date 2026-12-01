package core

import "testing"

func TestCatalogModelURLsArePinned(t *testing.T) {
	for _, entry := range Catalog() {
		if entry.Kind != CatalogModel {
			continue
		}
		if entry.Format == "directory" {
			if !validDirectorySource(entry.URL) {
				t.Errorf("catalog model %s URL is not a pinned directory source: %s", entry.ID, entry.URL)
			}
		} else if !validSource(entry.URL) {
			t.Errorf("catalog model %s URL is not a pinned GGUF source: %s", entry.ID, entry.URL)
		}
		if entry.MirrorURL == "" {
			continue
		}
		if entry.Format == "directory" {
			if !validDirectorySource(entry.MirrorURL) {
				t.Errorf("catalog model %s MirrorURL is not a pinned directory source: %s", entry.ID, entry.MirrorURL)
			}
		} else if !validSource(entry.MirrorURL) {
			t.Errorf("catalog model %s MirrorURL is not a pinned GGUF source: %s", entry.ID, entry.MirrorURL)
		}
		got, ok := CatalogEntryByURL(entry.MirrorURL)
		if !ok || got.ID != entry.ID {
			t.Errorf("CatalogEntryByURL(%s) = (%q, %v), want %q", entry.MirrorURL, got.ID, ok, entry.ID)
		}
		if entry.Bytes > 0 {
			total := catalogTotalBytes(entry.MirrorURL)
			if total == nil || *total != entry.Bytes {
				t.Errorf("catalogTotalBytes(%s) = %v, want %d", entry.MirrorURL, total, entry.Bytes)
			}
		}
	}
}
