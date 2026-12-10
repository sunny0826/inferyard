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
	rawA, err := json.Marshal(map[string]any{"catalog": *catA, "evidence": evA})
	if err != nil {
		t.Fatalf("marshal bundle A: %v", err)
	}

	var envB struct {
		Catalog  RawCatalog               `json:"catalog"`
		Evidence map[string][]RawEvidence `json:"evidence"`
	}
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

func TestParseBundleRejectsStaleEvidenceVersions(t *testing.T) {
	repoDir := FindRepoModelsDir()
	if repoDir == "" {
		t.Skip("repo models/ directory not found")
	}
	catDoc, _, err := LoadFromDir(repoDir)
	if err != nil {
		t.Fatalf("LoadFromDir: %v", err)
	}
	artID := catDoc.Models[0].Artifacts[0].ID
	baseEntry := map[string]any{
		"engine": "llama-cpp", "backends": []string{"cuda"}, "suite": "zh-core",
		"bundle_version": "3.1.0", "scorer_version": "phase2.v3",
		"passed": 95, "total": 120, "pass_rate": 0.792,
		"speed_tps": 28.75, "speed_metric": "decode_tps",
		"peak_mem_bytes": 5808943923, "hardware_label": "MX550 2GB",
	}
	cases := map[string]map[string]any{
		"v2-suite":           {"suite": "zh-core-v2"},
		"missing-bver":       {"bundle_version": ""},
		"v2-bundle-major":    {"bundle_version": "2.0.0"},
		"unsupported-scorer": {"scorer_version": "phase2.v9"},
		"legacy-tool-ver":    {"inferyard_version": "0.0.44"},
	}
	for name, patch := range cases {
		t.Run(name, func(t *testing.T) {
			entry := map[string]any{}
			for k, v := range baseEntry {
				entry[k] = v
			}
			for k, v := range patch {
				entry[k] = v
			}
			raw, _ := json.Marshal(map[string]any{
				"catalog":  catDoc,
				"evidence": map[string]any{artID: []any{entry}},
			})
			if _, _, err := ParseBundle(raw); err == nil {
				t.Fatalf("expected ParseBundle to reject stale evidence case %s", name)
			}
		})
	}
}

func TestParseBundleAcceptsAllBenchmarkCatalogSuites(t *testing.T) {
	repoDir := FindRepoModelsDir()
	if repoDir == "" {
		t.Skip("repo models/ directory not found")
	}
	repoRoot := filepath.Dir(repoDir)
	benchCatalogBytes, err := os.ReadFile(filepath.Join(repoRoot, "benchmarks", "catalog.json"))
	if err != nil {
		t.Fatalf("read benchmarks/catalog.json: %v", err)
	}
	var benchCatalog struct {
		Bundles []struct {
			Name string `json:"name"`
			File string `json:"file"`
		} `json:"bundles"`
	}
	if err := json.Unmarshal(benchCatalogBytes, &benchCatalog); err != nil {
		t.Fatalf("parse benchmarks/catalog.json: %v", err)
	}
	catDoc, _, err := LoadFromDir(repoDir)
	if err != nil {
		t.Fatalf("LoadFromDir: %v", err)
	}
	artID := catDoc.Models[0].Artifacts[0].ID

	if len(supportedSuiteMajors) != len(benchCatalog.Bundles) {
		t.Fatalf("supportedSuiteMajors drift: got %d entries, benchmarks/catalog.json has %d", len(supportedSuiteMajors), len(benchCatalog.Bundles))
	}
	for _, b := range benchCatalog.Bundles {
		bundleBytes, err := os.ReadFile(filepath.Join(repoRoot, "benchmarks", b.File))
		if err != nil {
			t.Fatalf("read bundle %s: %v", b.File, err)
		}
		var bDoc struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(bundleBytes, &bDoc); err != nil || bDoc.Version == "" {
			t.Fatalf("parse version for %s: %v", b.Name, err)
		}
		entry := map[string]any{
			"engine": "llama-cpp", "backends": []string{"metal"},
			"suite": b.Name, "bundle_version": bDoc.Version, "scorer_version": "phase2.v3",
			"passed": 10, "total": 10, "pass_rate": 1.0,
			"speed_tps": 42.0, "speed_metric": "decode_tps",
			"peak_mem_bytes": 1024, "hardware_label": "Apple M4",
		}
		raw, _ := json.Marshal(map[string]any{
			"catalog":  catDoc,
			"evidence": map[string]any{artID: []any{entry}},
		})
		if _, evMap, err := ParseBundle(raw); err != nil || len(evMap[artID]) != 1 {
			t.Fatalf("expected ParseBundle to accept suite %s@%s, err=%v", b.Name, bDoc.Version, err)
		}
	}
}
