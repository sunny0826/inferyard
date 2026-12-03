package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCatalogModelURLsArePinned(t *testing.T) {
	for _, entry := range Catalog() {
		if entry.Kind != CatalogModel {
			continue
		}
		if entry.Format == "strata_pack" {
			if entry.PolystrataFamily == "" || entry.PolystrataModel == "" {
				t.Errorf("strata_pack catalog model %s missing family/model: %q/%q", entry.ID, entry.PolystrataFamily, entry.PolystrataModel)
			}
			if !entry.Downloadable() {
				t.Errorf("strata_pack catalog model %s expected Downloadable()=true", entry.ID)
			}
		} else {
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
		if entry.Publisher == "" || entry.Parameters == "" || entry.Quantization == "" || entry.Summary == "" {
			t.Errorf("catalog model %s missing display metadata: publisher=%q params=%q quant=%q summary=%q",
				entry.ID, entry.Publisher, entry.Parameters, entry.Quantization, entry.Summary)
		}
		if entry.MinRAMBytes <= 0 || entry.RecommendedContext <= 0 {
			t.Errorf("catalog model %s missing resource specs: minRAM=%d ctx=%d",
				entry.ID, entry.MinRAMBytes, entry.RecommendedContext)
		}
	}
}

func TestReadModelSourceReceiptURL(t *testing.T) {
	dir := t.TempDir()
	ggufDir := filepath.Join(dir, "qwen4b")
	if err := os.MkdirAll(ggufDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ggufDir, "source.json"), []byte(`{"platform":"modelscope","repository":"Qwen/Qwen3-4B-GGUF"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := readModelSourceReceiptURL(filepath.Join(ggufDir, "Qwen3-4B-Q4_K_M.gguf"), "gguf")
	if got != "https://modelscope.cn/models/Qwen/Qwen3-4B-GGUF" {
		t.Fatalf("readModelSourceReceiptURL(gguf) = %q", got)
	}

	mlxDir := filepath.Join(dir, "qwen-mlx")
	if err := os.MkdirAll(mlxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mlxDir, "source.json"), []byte(`{"platform":"huggingface","repository":"mlx-community/Qwen3-0.6B-4bit"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	gotDir := readModelSourceReceiptURL(mlxDir, "directory")
	if gotDir != "https://huggingface.co/mlx-community/Qwen3-0.6B-4bit" {
		t.Fatalf("readModelSourceReceiptURL(directory) = %q", gotDir)
	}

	if empty := readModelSourceReceiptURL(filepath.Join(dir, "local-only.gguf"), "gguf"); empty != "" {
		t.Fatalf("expected empty URL for model without source.json, got %q", empty)
	}
}
