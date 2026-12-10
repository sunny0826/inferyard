package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestBundleRefreshAndFallback(t *testing.T) {
	repoDir := FindRepoModelsDir()
	if repoDir == "" {
		t.Skip("repo models/ directory not found")
	}
	catA, evA, err := LoadFromDir(repoDir)
	if err != nil {
		t.Fatalf("LoadFromDir failed: %v", err)
	}
	rawA, err := json.Marshal(bundleEnvelope{Catalog: *catA, Evidence: evA})
	if err != nil {
		t.Fatalf("marshal bundle A: %v", err)
	}

	var envB bundleEnvelope
	if err := json.Unmarshal(rawA, &envB); err != nil {
		t.Fatalf("unmarshal clone B: %v", err)
	}
	newFam := envB.Catalog.Models[0]
	newFam.ID = "hot-updated-family-b"
	newFam.Title = "Hot Updated Family B"
	envB.Catalog.Models = append(envB.Catalog.Models, newFam)
	rawB, err := json.Marshal(envB)
	if err != nil {
		t.Fatalf("marshal bundle B: %v", err)
	}
	etagB := `"` + sha256Hex(rawB)[:16] + `"`

	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("If-None-Match") == etagB {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", etagB)
		_, _ = w.Write(rawB)
	}))
	defer srv.Close()

	tmpRoot := t.TempDir()
	cacheDir := filepath.Join(tmpRoot, "cache")
	bundledPath := filepath.Join(tmpRoot, "packaged", "catalog.bundle.json")
	if err := os.MkdirAll(filepath.Dir(bundledPath), 0o755); err != nil {
		t.Fatalf("mkdir bundled: %v", err)
	}
	if err := os.WriteFile(bundledPath, rawA, 0o644); err != nil {
		t.Fatalf("write bundled A: %v", err)
	}

	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", cacheDir)
	t.Setenv("INFERYARD_BUNDLED_CATALOG_PATH", bundledPath)

	// 1. Cold start loads packaged bundle A when cache is empty.
	doc1, _, src1, err := LoadBestCatalog()
	if err != nil {
		t.Fatalf("cold start LoadBestCatalog: %v", err)
	}
	if src1 != "bundled" || len(doc1.Models) != len(catA.Models) {
		t.Fatalf("expected bundled A (%d models), got %s (%d models)", len(catA.Models), src1, len(doc1.Models))
	}

	// 2. RefreshRemote pulls B and atomically replaces cache.
	targetURL := srv.URL + "/catalog/v1/catalog.bundle.json"
	res2 := RefreshRemote(context.Background(), targetURL, srv.Client())
	if res2.Status != "updated" || res2.FamilyCount != len(envB.Catalog.Models) {
		t.Fatalf("expected updated B, got %+v", res2)
	}
	doc2, _, src2, err := LoadBestCatalog()
	if err != nil || src2 != "cache" || len(doc2.Models) != len(envB.Catalog.Models) {
		t.Fatalf("expected cache B, got src=%s len=%d err=%v", src2, len(doc2.Models), err)
	}

	// 3. Second refresh gets 304 Not Modified with valid cache.
	res3 := RefreshRemote(context.Background(), targetURL, srv.Client())
	if res3.Status != "not_modified" || hits != 2 {
		t.Fatalf("expected not_modified on hit 2, got %+v hits=%d", res3, hits)
	}

	// 4. Corrupted cache falls back to bundled A and refuses stale ETag reuse.
	if err := os.WriteFile(filepath.Join(cacheDir, cacheBundleName), []byte("{bad-json"), 0o644); err != nil {
		t.Fatalf("corrupt cache: %v", err)
	}
	doc4, _, src4, err := LoadBestCatalog()
	if err != nil || src4 != "bundled" || len(doc4.Models) != len(catA.Models) {
		t.Fatalf("expected fallback to bundled A, got src=%s len=%d err=%v", src4, len(doc4.Models), err)
	}
	if _, valid := readValidCachedETag(cacheDir, targetURL); valid {
		t.Fatalf("corrupted cache must not be treated as valid ETag cache")
	}

	// 5. Refresh after corruption re-downloads B cleanly instead of trusting 304.
	res5 := RefreshRemote(context.Background(), targetURL, srv.Client())
	if res5.Status != "updated" {
		t.Fatalf("expected re-download after corruption, got %+v", res5)
	}
}
