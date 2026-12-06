package core

import (
	"context"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/remote"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNodeManagementRestoresOfflineSnapshots(t *testing.T) {
	ctx := context.Background()
	svc, _, peer, _ := newTestNodeEnv(t, "gpu", "linux/amd64", func(p *mockNodePeer) {
		p.info.RemoteAddr = "100.117.0.8:48860"
		p.info.AutostartInstalled = true
		p.info.DeviceSnapshot = json.RawMessage(`{"gpu":{"model":"Test GPU"}}`)
		setNodeRPCError(p, remote.MethodNodeDeviceCheck, errors.New("unavailable"))
		setNodeResponse(p, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
		setNodeResponse(p, remote.MethodNodeModelRootsGet, NodeModelRoots{PrimaryRoot: "/models", ExtraRoots: []string{"/extra"}})
		setNodeResponse(p, remote.MethodNodeDownloadList, map[string]any{"downloads": []RemoteDownloadTask{
			{TaskID: "active", State: "downloading"}, {TaskID: "failed", State: "failed"},
		}})
	})
	online := waitForRemoteNodeState(t, svc, peer.NodeID(), func(n NodeSnapshot) bool {
		return n.AssetsSnapshot.Parsed != nil && n.Record.ModelsRoot == "/models" && len(n.Downloads) == 2 && !n.Refreshing
	})
	if !online.Online || online.Record.NetworkHint != "Tailscale" || online.Record.LastRemoteAddr != peer.info.RemoteAddr ||
		online.Record.AutostartInstalled == nil || !*online.Record.AutostartInstalled ||
		!strings.Contains(string(online.Record.CachedDeviceSnapshot), "Test GPU") ||
		online.Record.CachedDeviceCapturedAt == nil || online.DeviceSnapshot.CapturedAt == nil {
		t.Fatalf("connection metadata or hello snapshot missing: %+v %+v", online.Record, online.DeviceSnapshot)
	}
	setNodeRPCError(peer, remote.MethodNodeDeviceCheck, nil)
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, map[string]any{"snapshot": map[string]any{"gpu": "refreshed", "disk_free_bytes": 1024}})
	device, e := svc.RefreshNodeDevice(ctx, peer.NodeID())
	if e != nil || device.CapturedAt == nil || !strings.Contains(string(device.Snapshot), "refreshed") {
		t.Fatalf("device did not refresh: %+v, %v", device, e)
	}
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(`{"models":[]}`))
	if _, e := svc.RefreshNodeAssets(ctx, peer.NodeID()); e == nil {
		t.Fatal("invalid asset scan replaced the valid snapshot")
	}
	_, e = svc.RenameNode(LocalNodeID, "My workstation")
	mustAPI(t, e)
	must(t, svc.Shutdown(ctx))

	reopened := newTestService(t, Options{SettingsPath: svc.settingsPath, RemoteHub: newMockRemoteHub()})
	offline, e := reopened.Node(peer.NodeID())
	if e != nil || offline.Online || offline.Record.DisplayName != peer.info.Hostname ||
		str(offline.DeviceSnapshot.CapturedAt) != str(device.CapturedAt) || !strings.Contains(string(offline.DeviceSnapshot.Snapshot), "refreshed") ||
		str(offline.AssetsSnapshot.CapturedAt) != str(online.AssetsSnapshot.CapturedAt) {
		t.Fatalf("offline snapshot not restored: %+v, %v", offline, e)
	}
	if parsed := offline.AssetsSnapshot.Parsed; parsed == nil || len(parsed.Models) != 1 || len(parsed.Engines) != 1 ||
		parsed.Models[0].Path != "/models/test.gguf" || parsed.Engines[0].Path != "/engines/test" || !slices.Equal(offline.Record.ExtraModelsRoots, []string{"/extra"}) {
		t.Fatalf("offline library not restored: %+v, %+v", parsed, offline.Record)
	}
	if local, _ := reopened.Node(LocalNodeID); local.Record.DisplayName != "My workstation" {
		t.Fatalf("local name after restart = %q", local.Record.DisplayName)
	}
}

func TestNodeStoreReadsLegacyArray(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodes.json")
	mustWriteFile(t, path, []byte(`[{"node_id":"old","transport":"mtls","hostname":"old-host"}]`), 0o600)
	if records, localName, err := loadNodeStore(path); err != nil || localName != "" || records["old"].DisplayName != "old-host" {
		t.Fatalf("legacy records = %+v, %q, %v", records, localName, err)
	}
}

func TestNodeRenameUpdatesReportsAndTunnels(t *testing.T) {
	ctx := context.Background()
	svc, _, _, workspace := newTestNodeEnv(t, "gpu", "linux/amd64", func(p *mockNodePeer) {
		setRemoteReportResponse(p, makeRemoteReportRaw(t, "run-gpu", "model", 42))
	})
	writeStudioReportFixture(t, filepath.Join(workspace, "reports"), "local-report", time.Now(), []map[string]any{
		makeReportRunFixture("run-local", "model", "engine", "llama.cpp", ptr(42.0)),
	})
	_, e := svc.SyncNodeReport(ctx, "gpu", "remote-report")
	mustAPI(t, e)
	tunnel, e := svc.OpenNodeTunnel(ctx, remote.OpenTunnelRequest{NodeID: "gpu", ServiceID: "service", RemotePort: 48857})
	if e != nil || tunnel.NodeName != "gpu-host" {
		t.Fatalf("open tunnel = %+v, %v", tunnel, e)
	}
	for _, bad := range []string{" \t ", strings.Repeat("机", 81)} {
		if _, e := svc.RenameNode("gpu", bad); e == nil || e.Code != "invalid_request" {
			t.Fatalf("invalid name accepted: %v", e)
		}
	}
	if _, e := svc.RenameNode("missing", "name"); e == nil || e.Code != "not_found" {
		t.Fatalf("missing node renamed: %v", e)
	}
	localName := strings.Repeat("机", 80)
	wantNames := map[string]string{LocalNodeID: localName, "gpu": "Fast GPU"}
	for nodeID, name := range wantNames {
		if record, e := svc.RenameNode(nodeID, "  "+name+" "); e != nil || record.DisplayName != name {
			t.Fatalf("rename %s = %+v, %v", nodeID, record, e)
		}
	}
	all, e := svc.AllReports()
	if e != nil || len(all) != 2 {
		t.Fatalf("reports = %+v, %v", all, e)
	}
	for _, r := range all {
		if want := wantNames[r.NodeID]; want == "" || r.NodeName != want {
			t.Fatalf("report name not updated: %+v", r)
		}
	}
	if tunnels := svc.Tunnels(); len(tunnels) != 1 || tunnels[0].TunnelID != tunnel.TunnelID || tunnels[0].NodeName != "Fast GPU" {
		t.Fatalf("tunnel name not updated: %+v", tunnels)
	}
	if records, local, err := loadNodeStore(svc.nodes.storePath); err != nil || local != localName || records["gpu"].DisplayName != "Fast GPU" {
		t.Fatalf("renames not persisted: %q, %+v, %v", local, records, err)
	}
}

func TestNodeProbeKeepsCacheWhenOffline(t *testing.T) {
	ctx := context.Background()
	svc, _, peer, _ := newTestNodeEnv(t, "gpu", "linux/amd64", func(p *mockNodePeer) {
		p.info.RemoteAddr = "[::1]:48860"
		setNodeResponse(p, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
		setNodeResponse(p, remote.MethodNodeDeviceCheck, json.RawMessage(`{"gpu":"before"}`))
	})
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool {
		return s.DeviceSnapshot.CapturedAt != nil && s.AssetsSnapshot.Parsed != nil && !s.Refreshing
	})
	if local, e := svc.ProbeNode(ctx, LocalNodeID); e != nil || !local.Online || local.NodeID != LocalNodeID || local.CheckedAt.IsZero() {
		t.Fatalf("local probe = %+v, %v", local, e)
	}
	if _, e := svc.ProbeNode(ctx, "missing"); e == nil || e.Code != "not_found" {
		t.Fatalf("missing probe error = %v", e)
	}
	setNodeResponse(peer, remote.MethodNodePing, map[string]any{"ok": true, "cli_version": "2.0", "autostart_installed": true})
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"gpu":"after"}`))
	setNodeRPCError(peer, remote.MethodNodeAssetsScan, errors.New("scan failed"))
	online, e := svc.ProbeNode(ctx, "gpu")
	if e != nil || !online.Online || online.LatencyMS == nil || *online.LatencyMS < 1 || online.LastSeenAt == nil {
		t.Fatalf("online probe = %+v, %v", online, e)
	}
	before, _ := svc.Node("gpu")
	if before.Record.CLIVersion != "2.0" || before.Record.AutostartInstalled == nil || !*before.Record.AutostartInstalled ||
		before.Record.NetworkHint != "LAN" || !strings.Contains(string(before.DeviceSnapshot.Snapshot), "after") {
		t.Fatalf("probe did not update node: %+v", before)
	}
	setNodeRPCError(peer, remote.MethodNodePing, &remote.RPCError{Code: "ping_failed"})
	if failure, e := svc.ProbeNode(ctx, "gpu"); e != nil || failure.Online || failure.Error == nil || failure.Error.Code != "ping_failed" {
		t.Fatalf("failed ping = %+v, %v", failure, e)
	}
	peer.setConnected(false)
	offline, e := svc.ProbeNode(ctx, "gpu")
	if e != nil || offline.Online || offline.Error == nil || offline.Error.Code != "node_offline" ||
		offline.LastSeenAt == nil || !offline.LastSeenAt.Equal(*online.LastSeenAt) {
		t.Fatalf("offline probe = %+v, %v", offline, e)
	}
	if after, _ := svc.Node("gpu"); after.Online || after.LastChecked == nil || !after.LastChecked.Equal(offline.CheckedAt) || after.LastProbeErr == nil ||
		!reflect.DeepEqual(after.DeviceSnapshot, before.DeviceSnapshot) || !reflect.DeepEqual(after.AssetsSnapshot, before.AssetsSnapshot) {
		t.Fatalf("offline probe changed cached snapshots: %+v", after)
	}
}

func TestProbeAllNodesIsConcurrentAndSorted(t *testing.T) {
	hub := newMockRemoteHub()
	started := map[string]chan struct{}{"a": make(chan struct{}), "z": make(chan struct{})}
	release := make(chan struct{})
	for id, ch := range started {
		peer := newMockNodePeer(id, "linux/amd64")
		peer.beforeCall = func(ctx context.Context, method string) error {
			if method != remote.MethodNodePing {
				return nil
			}
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > nodeProbeTimeout {
				return errors.New("missing probe timeout")
			}
			return waitOrCtx(ctx, ch, release)
		}
		hub.peers[id] = peer
	}
	hub.peers["revoked"] = newMockNodePeer("revoked", "linux/amd64")
	svc, _ := newNodeTestService(t, hub)
	mustAPI(t, svc.RemoveNodeWithOptions("revoked", NodeRemoveOptions{}))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan []NodeProbeResult, 1)
	go func() {
		all, _ := svc.ProbeAllNodes(ctx)
		done <- all
	}()
	for _, ch := range started {
		waitChan(t, ch, "remote probes did not start together")
	}
	close(release)
	if all := <-done; len(all) != 2 || all[0].NodeID != "a" || all[1].NodeID != "z" || !all[0].Online || !all[1].Online {
		t.Fatalf("unexpected probes: %+v", all)
	}
}

func TestRemoveNodeWithOptionsKeepsOrCleansReports(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	for _, id := range []string{"keep", "clean"} {
		peer := newMockNodePeer(id, "linux/amd64")
		hub.peers[id] = peer
		setRemoteReportResponse(peer, makeRemoteReportRaw(t, "run-"+id, "model", 42))
	}
	svc, workspace := newNodeTestService(t, hub)
	for _, id := range []string{"keep", "clean"} {
		_, e := svc.SyncNodeReport(ctx, id, "report")
		mustAPI(t, e)
		_, e = svc.OpenNodeTunnel(ctx, remote.OpenTunnelRequest{NodeID: id, ServiceID: "service", RemotePort: 48857})
		mustAPI(t, e)
	}
	if e := svc.RemoveNodeWithOptions(LocalNodeID, NodeRemoveOptions{}); e == nil || e.Code != "invalid_request" {
		t.Fatalf("local node removed: %v", e)
	}
	mustAPI(t, svc.SetActiveViewNodeID("clean"))
	_, unsub, cursor := svc.Bus.Subscribe()
	defer unsub()
	mustAPI(t, svc.RemoveNodeWithOptions("clean", NodeRemoveOptions{CleanCachedReports: true}))
	if svc.ActiveViewNodeID() != LocalNodeID || len(svc.Tunnels()) != 1 || svc.Tunnels()[0].NodeID != "keep" {
		t.Fatalf("removal did not reset view or close node tunnels: %s, %+v", svc.ActiveViewNodeID(), svc.Tunnels())
	}
	events, _, _ := svc.Bus.After(cursor)
	for _, topic := range []string{"node.updated", "node.tunnel.updated"} {
		if !slices.ContainsFunc(events, func(ev Event) bool { return ev.Type == topic }) {
			t.Fatalf("missing removal event %s", topic)
		}
	}
	mustAPI(t, svc.RemoveNodeWithOptions("keep", NodeRemoveOptions{}))
	mustExist(t, filepath.Join(workspace, "remote_reports", "keep", "report", "studio.json"))
	mustNotExist(t, filepath.Join(workspace, "remote_reports", "clean"))
	records, _, err := loadNodeStore(svc.nodes.storePath)
	for _, id := range []string{"keep", "clean"} {
		if _, ok := hub.Peer(id); ok || svc.nodes.runtime(id) != nil || err != nil || !records[id].Revoked {
			t.Fatalf("node %s not revoked: %+v, %v", id, records[id], err)
		}
		if _, e := svc.RenameNode(id, "new"); e == nil || e.Code != "not_found" {
			t.Fatalf("revoked node %s can be renamed: %v", id, e)
		}
	}
}

func TestRemoteNodeModelRootsAndAssetDelete(t *testing.T) {
	ctx := context.Background()
	primary, extra := `C:\Models`, `D:\Other models`
	svc, _, peer, _ := newTestNodeEnv(t, "gpu", "windows/amd64", func(p *mockNodePeer) {
		setNodeResponse(p, remote.MethodNodeModelRootsGet, NodeModelRoots{PrimaryRoot: primary})
		setNodeResponse(p, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
	})
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.AssetsSnapshot.Parsed != nil && !s.Refreshing })
	if roots, e := svc.GetNodeModelRoots(ctx, "gpu"); e != nil || roots.PrimaryRoot != primary {
		t.Fatalf("initial roots = %+v, %v", roots, e)
	}
	assetsCalls := len(peer.methodCalls(remote.MethodNodeAssetsScan))
	for _, action := range []struct {
		name   string
		change func(context.Context, string, string) (NodeModelRoots, *ApiError)
		extras []string
	}{
		{"add", svc.AddNodeModelRoot, []string{extra}},
		{"remove", svc.RemoveNodeModelRoot, []string{}},
	} {
		if _, e := action.change(ctx, "gpu", "broken\x00"); e == nil || e.Code != "invalid_request" {
			t.Fatalf("%s accepts NUL path: %v", action.name, e)
		}
		setNodeResponse(peer, remote.MethodNodeModelRootsSet, NodeModelRoots{PrimaryRoot: primary, ExtraRoots: action.extras})
		roots, e := action.change(ctx, "gpu", extra)
		params := nodeRPCParams[map[string]string](t, peer, remote.MethodNodeModelRootsSet)
		records, _, err := loadNodeStore(svc.nodes.storePath)
		if e != nil || !slices.Equal(roots.ExtraRoots, action.extras) || err != nil ||
			!slices.Equal(records["gpu"].ExtraModelsRoots, action.extras) || params["action"] != action.name || params["path"] != extra {
			t.Fatalf("%s roots = %+v, %v, wire = %+v, cache = %+v", action.name, roots, e, params, records["gpu"])
		}
	}
	if e := svc.DeleteNodeAsset(ctx, "gpu", "  ", "model"); e == nil || e.Code != "invalid_request" {
		t.Fatalf("empty delete path accepted: %v", e)
	}
	deviceCalls := len(peer.methodCalls(remote.MethodNodeDeviceCheck))
	target := `C:\Models\model.gguf`
	setNodeRPCError(peer, remote.MethodNodeAssetDelete, &remote.RPCError{Code: "operation_failed"})
	if e := svc.DeleteNodeAsset(ctx, "gpu", target, "model"); e == nil || e.Code != "operation_failed" ||
		len(peer.methodCalls(remote.MethodNodeAssetsScan)) != assetsCalls+2 || len(peer.methodCalls(remote.MethodNodeDeviceCheck)) != deviceCalls {
		t.Fatalf("failed deletion refreshed snapshots: %v", e)
	}
	setNodeRPCError(peer, remote.MethodNodeAssetDelete, nil)
	mustAPI(t, svc.DeleteNodeAsset(ctx, "gpu", target, "model"))
	params := nodeRPCParams[map[string]string](t, peer, remote.MethodNodeAssetDelete)
	if params["target"] != target || params["kind"] != "model" ||
		len(peer.methodCalls(remote.MethodNodeAssetsScan)) != assetsCalls+3 || len(peer.methodCalls(remote.MethodNodeDeviceCheck)) != deviceCalls+1 {
		t.Fatalf("delete target or refreshes incorrect: %+v", params)
	}
}
