package core

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"inferyard/studio/internal/remote"
)

func TestRemoteNodeWorkspaceSetCachesDownloadDirectory(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peer := newMockNodePeer("gpu", "windows/amd64")
	hub.peers["gpu"] = peer
	setNodeResponse(peer, remote.MethodNodeModelRootsGet, NodeModelRoots{PrimaryRoot: `C:\ws\models`, WorkspaceRoot: `C:\ws`})
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.AssetsSnapshot.Parsed != nil && !s.Refreshing })
	if _, e := svc.SetNodeWorkspace(ctx, "gpu", " "); e == nil || e.Code != "invalid_request" {
		t.Fatalf("blank workspace accepted: %v", e)
	}
	want := NodeModelRoots{PrimaryRoot: `D:\AI\models`, ExtraRoots: []string{`C:\ws\models`}, WorkspaceRoot: `D:\AI`}
	setNodeResponse(peer, remote.MethodNodeWorkspaceSet, want)
	scans := len(peer.methodCalls(remote.MethodNodeAssetsScan))
	roots, e := svc.SetNodeWorkspace(ctx, "gpu", `D:\AI`)
	params := nodeRPCParams[map[string]string](t, peer, remote.MethodNodeWorkspaceSet)
	records, _, err := loadNodeStore(svc.nodes.storePath)
	if e != nil || err != nil || params["path"] != `D:\AI` || roots.WorkspaceRoot != want.WorkspaceRoot {
		t.Fatalf("workspace set = %+v, %v, wire = %+v", roots, e, params)
	}
	got := records["gpu"]
	if got.WorkspaceRoot != `D:\AI` || got.ModelsRoot != want.PrimaryRoot || !slices.Equal(got.ExtraModelsRoots, want.ExtraRoots) {
		t.Fatalf("cached record = %+v", got)
	}
	if len(peer.methodCalls(remote.MethodNodeAssetsScan)) <= scans {
		t.Fatal("workspace change did not refresh remote assets")
	}
}

func TestRemoteLibraryUsesNodeDeletableVerdictFromRawScan(t *testing.T) {
	raw := json.RawMessage(`{"definition":"asset-scan.v1","engines":[],"model_requests_sent":0,"models":[
		{"path":"C:\\old\\models\\a.gguf","format":"gguf","available":true,"deletable":true},
		{"path":"D:\\AI\\models\\b.gguf","format":"gguf","available":true,"deletable":false},
		{"path":"D:\\AI\\models\\c.gguf","format":"gguf","available":true}]}`)
	snap := NodeSnapshot{Record: NodeRecord{ModelsRoot: `D:\AI\models`}}
	snap.AssetsSnapshot.Snapshot = raw
	reg, _, _ := projectNodeRegistry(snap)
	if reg.ScanIncomplete || len(reg.Models) != 3 {
		t.Fatalf("scan rejected or incomplete: %+v", reg)
	}
	got := []bool{reg.Models[0].Deletable, reg.Models[1].Deletable, reg.Models[2].Deletable}
	if !slices.Equal(got, []bool{true, false, true}) {
		t.Fatalf("deletable = %v", got)
	}
}
