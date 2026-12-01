package core

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"inferyard/studio/internal/inferyard"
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

func TestRemoteModelDeletablePrefersNodeVerdict(t *testing.T) {
	yes, no := true, false
	primary := `D:\AI\models`
	cases := []struct {
		model inferyard.ScannedModel
		want  bool
	}{
		{inferyard.ScannedModel{Path: `C:\old\models\a.gguf`, Deletable: &yes}, true},
		{inferyard.ScannedModel{Path: `D:\AI\models\b.gguf`, Deletable: &no}, false},
		{inferyard.ScannedModel{Path: `D:\AI\models\c.gguf`}, true},
		{inferyard.ScannedModel{Path: `E:\linked\d.gguf`}, false},
	}
	for _, tc := range cases {
		if got := remoteModelDeletable(tc.model, primary); got != tc.want {
			t.Fatalf("%s deletable = %v, want %v", tc.model.Path, got, tc.want)
		}
	}
}
