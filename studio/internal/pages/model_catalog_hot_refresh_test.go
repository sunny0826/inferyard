package pages

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"inferyard/internal/catalog"
)

func TestStudioBackgroundCatalogHotRefreshWithoutCLI(t *testing.T) {
	repoDir := catalog.FindRepoModelsDir()
	if repoDir == "" {
		t.Skip("repo models/ directory not found")
	}
	catA, evA, err := catalog.LoadFromDir(repoDir)
	if err != nil {
		t.Fatalf("LoadFromDir: %v", err)
	}
	rawA, err := json.Marshal(map[string]any{"catalog": catA, "evidence": evA})
	if err != nil {
		t.Fatalf("marshal A: %v", err)
	}

	var envB struct {
		Catalog  catalog.RawCatalog               `json:"catalog"`
		Evidence map[string][]catalog.RawEvidence `json:"evidence"`
	}
	if err := json.Unmarshal(rawA, &envB); err != nil {
		t.Fatalf("clone B: %v", err)
	}
	newFam := envB.Catalog.Models[0]
	newFam.ID = "phase1-remote-only-model"
	newFam.Title = "Phase 1 Remote Only Model"
	clonedArts := make([]catalog.RawArtifact, len(newFam.Artifacts))
	copy(clonedArts, newFam.Artifacts)
	for i := range clonedArts {
		clonedArts[i].ID = "phase1-remote-only-" + clonedArts[i].ID
	}
	newFam.Artifacts = clonedArts
	envB.Catalog.Models = append(envB.Catalog.Models, newFam)
	rawB, err := json.Marshal(envB)
	if err != nil {
		t.Fatalf("marshal B: %v", err)
	}

	releaseResp := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-releaseResp
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"phase1-b-etag"`)
		_, _ = w.Write(rawB)
	}))
	defer srv.Close()

	tmpRoot := t.TempDir()
	cacheDir := filepath.Join(tmpRoot, "cache")
	bundledPath := filepath.Join(tmpRoot, "packaged", "catalog.bundle.json")
	if err := os.MkdirAll(filepath.Dir(bundledPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundledPath, rawA, 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", cacheDir)
	t.Setenv("INFERYARD_BUNDLED_CATALOG_PATH", bundledPath)
	t.Setenv("INFERYARD_CATALOG_URL", srv.URL+"/catalog/v1/catalog.bundle.json")

	// Queue UI callbacks to run serially on the test goroutine (matching real win.Update).
	uiCallbacks := make(chan func(), 4)
	state := &viewState{
		ctx:     t.Context(),
		service: nil,
		updateWindow: func(fn func()) {
			uiCallbacks <- fn
		},
	}
	state.ready.CLI.Status = "missing"

	hwJSON := json.RawMessage(`{"platform":"Darwin","backend":"metal","ram_total_bytes":68719476736}`)

	// 1. First render immediately serves bundled A without CLI while remote response is held.
	snap1 := state.modelCatalogSnapshotFor("local", hwJSON)
	if snap1.SourceKind != "bundled" || len(snap1.Families) != len(catA.Models) {
		t.Fatalf("expected immediate bundled A (%d families), got source=%q len=%d", len(catA.Models), snap1.SourceKind, len(snap1.Families))
	}

	// 2. Release remote B and apply the queued UI callback on the main test goroutine.
	close(releaseResp)
	select {
	case cb := <-uiCallbacks:
		cb()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for background catalog hot refresh")
	}

	// 3. Subsequent render serves B from cache without CLI and includes the new family.
	snap2 := state.modelCatalogSnapshotFor("local", hwJSON)
	if snap2.SourceKind != "cache" {
		t.Fatalf("expected cache source after background refresh, got %q", snap2.SourceKind)
	}
	found := false
	for _, fam := range snap2.Families {
		if fam.ID == "phase1-remote-only-model" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected remote-only family phase1-remote-only-model in refreshed UI snapshot")
	}
}
