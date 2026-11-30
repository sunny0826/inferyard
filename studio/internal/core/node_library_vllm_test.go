package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRemoteDarwinVLLMPicksRemotePythonMinorWheel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/repos/vllm-project/vllm/releases/latest"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.99.0",
				"assets": []map[string]any{
					{"name": "vllm-0.99.0+cpu-cp312-cp312-macosx_11_0_arm64.whl", "browser_download_url": "https://example.invalid/vllm-cp312.whl"},
					{"name": "vllm-0.99.0+cpu-cp313-cp313-macosx_11_0_arm64.whl", "browser_download_url": "https://example.invalid/vllm-cp313.whl"},
				},
			})
		case strings.Contains(r.URL.Path, "/repos/vllm-project/vllm-metal/releases/latest"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.99.0",
				"assets": []map[string]any{
					{"name": "vllm_metal-0.99.0-cp312-cp312-macosx_15_0_arm64.whl", "browser_download_url": "https://example.invalid/metal-cp312.whl"},
					{"name": "vllm_metal-0.99.0-cp313-cp313-macosx_15_0_arm64.whl", "browser_download_url": "https://example.invalid/metal-cp313.whl"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	peer := newMockNodePeer("node-mac", "darwin/arm64")
	peer.responses[remote.MethodNodeAssetsScan] = map[string]any{
		"definition": "asset-scan.v1",
		"models":     []any{},
		"engines": []map[string]any{
			{
				"path":         "/Users/mac/engines/vllm/installation.json",
				"family":       "vllm",
				"version":      "0.8.0",
				"install_mode": "managed_venv",
				"python":       "3.13",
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
	waitForRemoteNodeState(t, svc, "node-mac", func(snap NodeSnapshot) bool {
		return snap.AssetsSnapshot.Parsed != nil && len(snap.AssetsSnapshot.Parsed.Engines) == 1
	})
	svc.engineUpdater.opts.Platform = "linux/amd64"
	svc.engineUpdater.opts.GitHubAPIBase = srv.URL
	svc.engineUpdater.opts.AllowInsecureHTTP = true

	status, apiErr := svc.CheckNodeEngineUpdates(context.Background(), "node-mac")
	if apiErr != nil {
		t.Fatalf("CheckNodeEngineUpdates darwin vllm failed: %+v", apiErr)
	}
	info := status.Updates["vllm · 0.8.0"]
	if !info.CanOneClickUpdate() || len(info.WheelURLs) != 2 || !strings.Contains(info.WheelURLs[0], "cp313") || !strings.Contains(info.WheelURLs[1], "cp313") {
		t.Fatalf("expected cp313 wheels for remote darwin Python 3.13, got %+v", info)
	}
	if wheelsMatchPythonMinor(info.WheelURLs, "12") {
		t.Fatalf("cp313 wheels must not match Python 3.12")
	}
	if wheelsMatchPythonMinor([]string{"https://example.invalid/vllm-0.99.0-cp313-abi3-macosx_11_0_arm64.whl"}, "12") {
		t.Fatalf("cp313-abi3 wheel must not match Python 3.12")
	}
	if !wheelsMatchPythonMinor([]string{"https://example.invalid/vllm-0.99.0-cp38-abi3-macosx_11_0_arm64.whl"}, "12") {
		t.Fatalf("cp38-abi3 wheel must match Python 3.12")
	}
	if !wheelsMatchPythonMinor(info.WheelURLs, "13") {
		t.Fatalf("cp313 wheels must match Python 3.13")
	}
	if fam, ok := DefaultEngineCatalog().FamilyByID("polystrata"); ok {
		url, _, _, _ := catalogDirectArtifactFor(fam, "", "linux/amd64", false)
		if url == "" {
			t.Fatalf("expected polystrata catalog artifact to remain available when wantCUDA=false")
		}
	}
}
