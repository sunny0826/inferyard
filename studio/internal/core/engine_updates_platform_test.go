package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMatchingCatalogReleaseIDFiltersByPlatform(t *testing.T) {
	fam, ok := DefaultEngineCatalog().FamilyByID("llama-cpp")
	if !ok {
		t.Fatal("expected llama-cpp family in default catalog")
	}
	if got := matchingCatalogReleaseID(fam, "prism-b12232-f702476", "darwin/arm64"); got != "llama-cpp-prism-b12232" {
		t.Fatalf("darwin/arm64 release ID = %q, want llama-cpp-prism-b12232", got)
	}
	if got := matchingCatalogReleaseID(fam, "prism-b12232-f702476", "windows/amd64"); got != "" {
		t.Fatalf("windows/amd64 must not match macOS/Linux-only b12232 catalog release, got %q", got)
	}
	if got := matchingCatalogReleaseID(fam, "prism-b10743-adfffbe", "windows/amd64"); got != "llama-cpp-prism-b10743" {
		t.Fatalf("windows/amd64 release ID = %q, want llama-cpp-prism-b10743", got)
	}
}

func TestWindowsNodePrismUpstreamReleaseLeavesCatalogReleaseIDEmptyWhenUnbundled(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/repos/PrismML-Eng/llama.cpp/releases/latest" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "prism-b12232-f702476",
				"html_url": "https://github.com/PrismML-Eng/llama.cpp/releases/tag/prism-b12232-f702476",
				"assets": []map[string]any{
					{
						"name":                 "llama-prism-b12232-f702476-bin-win-cpu-x64.zip",
						"browser_download_url": srvURL + "/dl/llama-prism-b12232-f702476-bin-win-cpu-x64.zip",
						"size":                 19000000,
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	srvURL = srv.URL

	peer := newMockNodePeer("node-win", "windows/amd64")
	peer.responses[remote.MethodNodeAssetsScan] = map[string]any{
		"definition": "asset-scan.v1",
		"models":     []any{},
		"engines": []map[string]any{
			{
				"path":         `C:\Users\tester\.inferyard\node\workspace\engines\llama-cpp-prism-b10743-cpu\engine\llama-server.exe`,
				"family":       "llama-cpp",
				"version":      "prism-b10743-adfffbe",
				"distribution": "prism-b10743-adfffbe-cpu",
				"install_mode": "binary",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  100,
			},
		},
		"model_requests_sent": 0,
	}
	hub := newMockRemoteHub()
	hub.peers[peer.NodeID()] = peer
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "node-win", func(snap NodeSnapshot) bool {
		return snap.AssetsSnapshot.Parsed != nil && len(snap.AssetsSnapshot.Parsed.Engines) == 1
	})
	svc.engineUpdater.opts.GitHubAPIBase = srv.URL
	svc.engineUpdater.opts.AllowInsecureHTTP = true

	status, apiErr := svc.CheckNodeEngineUpdates(context.Background(), "node-win")
	if apiErr != nil {
		t.Fatalf("CheckNodeEngineUpdates failed: %+v", apiErr)
	}
	if len(status.Updates) == 0 {
		t.Fatalf("expected non-empty Updates map for installed Windows engine, got %+v", status)
	}
	for _, info := range status.Updates {
		if !info.HasUpdate || info.ReleaseID != "" {
			t.Fatalf("expected HasUpdate=true and empty ReleaseID when b12232 has no windows/amd64 catalog build, got %+v", info)
		}
		if info.Action != EngineUpdateActionDrawer || info.ReleaseURL != "https://github.com/PrismML-Eng/llama.cpp/releases/tag/prism-b12232-f702476" {
			t.Fatalf("expected external release link fallback on unprofiled Windows zip, got %+v", info)
		}
	}
}
