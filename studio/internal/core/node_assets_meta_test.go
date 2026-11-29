package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"testing"
)

func TestRefreshNodeAssetsRequestsEngineMetadata(t *testing.T) {
	peer := newMockNodePeer("node-meta", "linux/amd64")
	peer.responses[remote.MethodNodeAssetsScan] = map[string]any{
		"definition": "asset-scan.v1",
		"models":     []any{},
		"engines": []map[string]any{
			{
				"path":         "/opt/engines/llama-cpp-b8508/llama-server",
				"receipt":      "/opt/engines/llama-cpp-b8508/engine-prepare.json",
				"family":       "llama-cpp",
				"version":      "b8508",
				"distribution": "b8508-cuda",
				"install_mode": "binary",
				"managed":      true,
				"deletable":    true,
				"modified_ns":  1764400000000000000,
			},
		},
		"model_requests_sent": 0,
	}
	hub := newMockRemoteHub()
	hub.peers[peer.NodeID()] = peer
	svc, _ := newNodeTestService(t, hub)

	state, apiErr := svc.RefreshNodeAssets(context.Background(), "node-meta")
	if apiErr != nil {
		t.Fatalf("RefreshNodeAssets failed: %+v", apiErr)
	}
	if state.Parsed == nil || len(state.Parsed.Engines) != 1 {
		t.Fatalf("expected 1 parsed engine, got %+v", state.Parsed)
	}
	if state.Parsed.Engines[0].Version != "b8508" || state.Parsed.Engines[0].Distribution != "b8508-cuda" {
		t.Fatalf("unexpected engine metadata: %+v", state.Parsed.Engines[0])
	}
	calls := peer.methodCalls(remote.MethodNodeAssetsScan)
	if len(calls) == 0 {
		t.Fatal("expected node.assets_scan RPC call")
	}
	var params map[string]any
	if err := json.Unmarshal(calls[len(calls)-1].Params, &params); err != nil {
		t.Fatalf("failed to decode params: %v", err)
	}
	if params["include_engine_meta"] != true {
		t.Fatalf("expected include_engine_meta=true, got %+v", params)
	}
}
