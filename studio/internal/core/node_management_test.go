package core

import (
	"context"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/remote"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const nodeAssetFixture = `{"definition":"asset-scan.v1","models":[{"path":"/models/test.gguf","format":"gguf","available":true}],"engines":[{"path":"/engines/test","modified_ns":1}],"model_requests_sent":0}`

func setNodeResponse(peer *mockNodePeer, method string, response any) {
	peer.mu.Lock()
	defer peer.mu.Unlock()
	peer.responses[method] = response
}

func setNodeRPCError(peer *mockNodePeer, method string, err error) {
	peer.mu.Lock()
	defer peer.mu.Unlock()
	peer.errors[method] = err
}

func nodeRPCParams[T any](t *testing.T, peer *mockNodePeer, method string) T {
	t.Helper()
	calls := peer.methodCalls(method)
	if len(calls) == 0 {
		t.Fatalf("missing %s RPC", method)
	}
	var params T
	if err := json.Unmarshal(calls[len(calls)-1].Params, &params); err != nil {
		t.Fatal(err)
	}
	return params
}

func TestNodeManagementRestoresOfflineSnapshots(t *testing.T) {
	hub := newMockRemoteHub()
	peer := newMockNodePeer("gpu", "linux/amd64")
	peer.info.RemoteAddr = "100.117.0.8:48860"
	peer.info.AutostartInstalled = true
	peer.info.DeviceSnapshot = json.RawMessage(`{"gpu":{"model":"Test GPU"}}`)
	hub.peers[peer.NodeID()] = peer
	setNodeRPCError(peer, remote.MethodNodeDeviceCheck, errors.New("unavailable"))
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
	setNodeResponse(peer, remote.MethodNodeModelRootsGet, NodeModelRoots{PrimaryRoot: "/models", ExtraRoots: []string{"/extra"}})
	setNodeResponse(peer, remote.MethodNodeDownloadList, map[string]any{"downloads": []RemoteDownloadTask{
		{TaskID: "active", State: "downloading"}, {TaskID: "failed", State: "failed"},
	}})

	svc, _ := newNodeTestService(t, hub)
	online := waitForRemoteNodeState(t, svc, peer.NodeID(), func(node NodeSnapshot) bool {
		return node.AssetsSnapshot.Parsed != nil && node.Record.ModelsRoot == "/models" && len(node.Downloads) == 2 && !node.Refreshing
	})
	if !online.Online || online.Record.NetworkHint != "Tailscale" || online.Record.LastRemoteAddr != peer.info.RemoteAddr ||
		online.Record.AutostartInstalled == nil || !*online.Record.AutostartInstalled {
		t.Fatalf("connection metadata missing: %+v", online.Record)
	}
	if !strings.Contains(string(online.Record.CachedDeviceSnapshot), "Test GPU") ||
		online.Record.CachedDeviceCapturedAt == nil || online.DeviceSnapshot.CapturedAt == nil {
		t.Fatalf("hello device snapshot not cached: %+v", online.DeviceSnapshot)
	}
	setNodeRPCError(peer, remote.MethodNodeDeviceCheck, nil)
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, map[string]any{
		"snapshot": map[string]any{"gpu": "refreshed", "disk_free_bytes": 1024},
	})
	ctx := context.Background()
	device, e := svc.RefreshNodeDevice(ctx, peer.NodeID())
	if e != nil || device.CapturedAt == nil || !strings.Contains(string(device.Snapshot), "refreshed") {
		t.Fatalf("device did not refresh: %+v, %v", device, e)
	}
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(`{"models":[]}`))
	if _, e := svc.RefreshNodeAssets(ctx, peer.NodeID()); e == nil {
		t.Fatal("invalid asset scan replaced the valid snapshot")
	}
	if _, e := svc.RenameNode(LocalNodeID, "My workstation"); e != nil {
		t.Fatal(e)
	}
	if err := svc.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(ctx, Options{SettingsPath: svc.settingsPath, RemoteHub: newMockRemoteHub()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Shutdown(ctx) })
	offline, e := reopened.Node(peer.NodeID())
	if e != nil || offline.Online || offline.Record.DisplayName != peer.info.Hostname ||
		str(offline.DeviceSnapshot.CapturedAt) != str(device.CapturedAt) || !strings.Contains(string(offline.DeviceSnapshot.Snapshot), "refreshed") ||
		str(offline.AssetsSnapshot.CapturedAt) != str(online.AssetsSnapshot.CapturedAt) {
		t.Fatalf("offline snapshot not restored: %+v, %v", offline, e)
	}
	parsed := offline.AssetsSnapshot.Parsed
	if parsed == nil || len(parsed.Models) != 1 || len(parsed.Engines) != 1 ||
		parsed.Models[0].Path != "/models/test.gguf" || parsed.Engines[0].Path != "/engines/test" ||
		!slices.Equal(offline.Record.ExtraModelsRoots, []string{"/extra"}) {
		t.Fatalf("offline library not restored: %+v, %+v", parsed, offline.Record)
	}
	local, _ := reopened.Node(LocalNodeID)
	if local.Record.DisplayName != "My workstation" {
		t.Fatalf("local name after restart = %q", local.Record.DisplayName)
	}
}

func TestNodeStoreReadsLegacyArray(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nodes.json")
	if err := os.WriteFile(path, []byte(`[{"node_id":"old","transport":"mtls","hostname":"old-host"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	records, localName, err := loadNodeStore(path)
	if err != nil || localName != "" || records["old"].DisplayName != "old-host" {
		t.Fatalf("legacy records = %+v, %q, %v", records, localName, err)
	}
}

func TestNodeRenameUpdatesReportsAndTunnels(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peer := newMockNodePeer("gpu", "linux/amd64")
	hub.peers["gpu"] = peer
	setRemoteReportResponse(peer, makeRemoteReportRaw(t, "run-gpu", "model", 42))
	svc, workspace := newNodeTestService(t, hub)
	writeStudioReportFixture(t, filepath.Join(workspace, "reports"), "local-report", time.Now(), []map[string]any{
		makeReportRunFixture("run-local", "model", "engine", "llama.cpp", ptr(42.0)),
	})
	if _, e := svc.SyncNodeReport(ctx, "gpu", "remote-report"); e != nil {
		t.Fatal(e)
	}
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
	for nodeID, name := range map[string]string{LocalNodeID: localName, "gpu": "Fast GPU"} {
		record, e := svc.RenameNode(nodeID, "  "+name+" ")
		if e != nil || record.DisplayName != name {
			t.Fatalf("rename %s = %+v, %v", nodeID, record, e)
		}
	}
	all, e := svc.AllReports()
	if e != nil || len(all) != 2 {
		t.Fatalf("reports = %+v, %v", all, e)
	}
	for _, report := range all {
		want := map[string]string{LocalNodeID: localName, "gpu": "Fast GPU"}[report.NodeID]
		if want == "" || report.NodeName != want {
			t.Fatalf("report name not updated: %+v", report)
		}
	}
	tunnels := svc.Tunnels()
	if len(tunnels) != 1 || tunnels[0].TunnelID != tunnel.TunnelID || tunnels[0].NodeName != "Fast GPU" {
		t.Fatalf("tunnel name not updated: %+v", tunnels)
	}
	records, local, err := loadNodeStore(svc.nodes.storePath)
	if err != nil || local != localName || records["gpu"].DisplayName != "Fast GPU" {
		t.Fatalf("renames not persisted: %q, %+v, %v", local, records, err)
	}
}

func TestNodeProbeKeepsCacheWhenOffline(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peer := newMockNodePeer("gpu", "linux/amd64")
	peer.info.RemoteAddr = "[::1]:48860"
	hub.peers["gpu"] = peer
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"gpu":"before"}`))
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool {
		return s.DeviceSnapshot.CapturedAt != nil && s.AssetsSnapshot.Parsed != nil && !s.Refreshing
	})
	local, e := svc.ProbeNode(ctx, LocalNodeID)
	if e != nil || !local.Online || local.NodeID != LocalNodeID || local.CheckedAt.IsZero() {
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
	failure, e := svc.ProbeNode(ctx, "gpu")
	if e != nil || failure.Online || failure.Error == nil || failure.Error.Code != "ping_failed" {
		t.Fatalf("failed ping = %+v, %v", failure, e)
	}
	peer.setConnected(false)
	offline, e := svc.ProbeNode(ctx, "gpu")
	if e != nil || offline.Online || offline.Error == nil || offline.Error.Code != "node_offline" ||
		offline.LastSeenAt == nil || !offline.LastSeenAt.Equal(*online.LastSeenAt) {
		t.Fatalf("offline probe = %+v, %v", offline, e)
	}
	after, _ := svc.Node("gpu")
	if after.Online || after.LastChecked == nil || !after.LastChecked.Equal(offline.CheckedAt) || after.LastProbeErr == nil ||
		!reflect.DeepEqual(after.DeviceSnapshot, before.DeviceSnapshot) || !reflect.DeepEqual(after.AssetsSnapshot, before.AssetsSnapshot) {
		t.Fatalf("offline probe changed cached snapshots: %+v", after)
	}
}

func TestProbeAllNodesIsConcurrentAndSorted(t *testing.T) {
	hub := newMockRemoteHub()
	started := map[string]chan struct{}{"a": make(chan struct{}), "z": make(chan struct{})}
	release := make(chan struct{})
	for id := range started {
		peer := newMockNodePeer(id, "linux/amd64")
		peer.beforeCall = func(ctx context.Context, method string) error {
			if method != remote.MethodNodePing {
				return nil
			}
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > nodeProbeTimeout {
				return errors.New("missing probe timeout")
			}
			close(started[id])
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		hub.peers[id] = peer
	}
	hub.peers["revoked"] = newMockNodePeer("revoked", "linux/amd64")
	svc, _ := newNodeTestService(t, hub)
	if e := svc.RemoveNode("revoked"); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan []NodeProbeResult, 1)
	go func() {
		all, _ := svc.ProbeAllNodes(ctx)
		done <- all
	}()
	for _, ch := range started {
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatal("remote probes did not start together")
		}
	}
	close(release)
	all := <-done
	if len(all) != 2 || all[0].NodeID != "a" || all[1].NodeID != "z" || !all[0].Online || !all[1].Online {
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
		if _, e := svc.SyncNodeReport(ctx, id, "report"); e != nil {
			t.Fatal(e)
		}
		if _, e := svc.OpenNodeTunnel(ctx, remote.OpenTunnelRequest{NodeID: id, ServiceID: "service", RemotePort: 48857}); e != nil {
			t.Fatal(e)
		}
	}
	if e := svc.RemoveNode(LocalNodeID); e == nil || e.Code != "invalid_request" {
		t.Fatalf("local node removed: %v", e)
	}
	if e := svc.SetActiveViewNodeID("clean"); e != nil {
		t.Fatal(e)
	}
	_, unsub, cursor := svc.Bus.Subscribe()
	defer unsub()
	if e := svc.RemoveNodeWithOptions("clean", NodeRemoveOptions{CleanCachedReports: true}); e != nil {
		t.Fatal(e)
	}
	if svc.ActiveViewNodeID() != LocalNodeID || len(svc.Tunnels()) != 1 || svc.Tunnels()[0].NodeID != "keep" {
		t.Fatalf("removal did not reset view or close node tunnels: %s, %+v", svc.ActiveViewNodeID(), svc.Tunnels())
	}
	events, _, _ := svc.Bus.After(cursor)
	for _, topic := range []string{"node.updated", "node.tunnel.updated"} {
		if !slices.ContainsFunc(events, func(event Event) bool { return event.Type == topic }) {
			t.Fatalf("missing removal event %s", topic)
		}
	}
	if e := svc.RemoveNode("keep"); e != nil {
		t.Fatal(e)
	}
	if _, err := os.Stat(filepath.Join(workspace, "remote_reports", "keep", "report", "studio.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "remote_reports", "clean")); !os.IsNotExist(err) {
		t.Fatalf("cleaned cache still exists: %v", err)
	}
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
	hub := newMockRemoteHub()
	peer := newMockNodePeer("gpu", "windows/amd64")
	hub.peers["gpu"] = peer
	primary, extra := `C:\Models`, `D:\Other models`
	setNodeResponse(peer, remote.MethodNodeModelRootsGet, NodeModelRoots{PrimaryRoot: primary})
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.AssetsSnapshot.Parsed != nil && !s.Refreshing })
	roots, e := svc.GetNodeModelRoots(ctx, "gpu")
	if e != nil || roots.PrimaryRoot != primary {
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
		len(peer.methodCalls(remote.MethodNodeAssetsScan)) != assetsCalls+2 ||
		len(peer.methodCalls(remote.MethodNodeDeviceCheck)) != deviceCalls {
		t.Fatalf("failed deletion refreshed snapshots: %v", e)
	}
	setNodeRPCError(peer, remote.MethodNodeAssetDelete, nil)
	if e := svc.DeleteNodeAsset(ctx, "gpu", target, "model"); e != nil {
		t.Fatal(e)
	}
	params := nodeRPCParams[map[string]string](t, peer, remote.MethodNodeAssetDelete)
	if params["target"] != target || params["kind"] != "model" ||
		len(peer.methodCalls(remote.MethodNodeAssetsScan)) != assetsCalls+3 || len(peer.methodCalls(remote.MethodNodeDeviceCheck)) != deviceCalls+1 {
		t.Fatalf("delete target or refreshes incorrect: %+v", params)
	}
}

func TestRemoteNodeDownloadProgressCancellationAndCompletion(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peer := newMockNodePeer("gpu", "linux/amd64")
	hub.peers["gpu"] = peer
	task := RemoteDownloadTask{TaskID: "model-1", Kind: "model", State: "queued"}
	setNodeResponse(peer, remote.MethodNodeDownloadStart, task)
	setNodeResponse(peer, remote.MethodNodeDownloadCancel, RemoteDownloadTask{TaskID: "model-1", Kind: "model", State: "cancelled"})
	setNodeResponse(peer, remote.MethodNodeAssetsScan, json.RawMessage(nodeAssetFixture))
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.AssetsSnapshot.Parsed != nil && !s.Refreshing })
	svc.mu.Lock()
	svc.settings.DownloadSource, svc.settings.DownloadProxy = DownloadSourceHuggingFace, ptr("https://proxy.example.test")
	svc.mu.Unlock()
	started, e := svc.StartNodeDownload(ctx, "gpu", NodeDownloadStartRequest{Kind: "model", SourceURL: "https://huggingface.co/org/model"})
	params := nodeRPCParams[map[string]any](t, peer, remote.MethodNodeDownloadStart)
	if e != nil || started.TaskID != "model-1" || params["source"] != DownloadSourceHuggingFace || params["proxy_origin"] != "https://proxy.example.test" {
		t.Fatalf("download start = %+v, %v, wire = %+v", started, e, params)
	}
	hub.events <- remote.HubEvent{
		Type: remote.HubEventPeerEvent, NodeID: "gpu", EventName: remote.EventDownloadUpdated,
		Payload: json.RawMessage(`{"download":{"task_id":"model-1","state":"downloading","downloaded_bytes":42}}`),
	}
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool {
		return len(s.Downloads) == 1 && s.Downloads[0].DownloadedBytes == 42 && s.Downloads[0].State == "downloading"
	})
	cancelled, e := svc.CancelNodeDownload(ctx, "gpu", started.TaskID)
	if e != nil || cancelled.State != "cancelled" ||
		nodeRPCParams[map[string]string](t, peer, remote.MethodNodeDownloadCancel)["task_id"] != started.TaskID {
		t.Fatalf("cancel download = %+v, %v", cancelled, e)
	}
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"disk_free_bytes":42}`))
	_, unsub, cursor := svc.Bus.Subscribe()
	defer unsub()
	hub.events <- remote.HubEvent{
		Type: remote.HubEventPeerEvent, NodeID: "gpu", EventName: remote.EventDownloadUpdated,
		Payload: json.RawMessage(`{"task_id":"model-2","state":"done"}`),
	}
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool {
		return len(s.Downloads) == 2 && s.Downloads[0].State == "cancelled" && s.Downloads[1].State == "done" &&
			strings.Contains(string(s.DeviceSnapshot.Snapshot), "disk_free_bytes") && !s.AssetsSnapshot.AssetsRefreshing
	})
	events, _, _ := svc.Bus.After(cursor)
	if !slices.ContainsFunc(events, func(event Event) bool { return event.Type == "node.download.updated" }) {
		t.Fatal("missing download update event")
	}
}

func TestRemoteEngineDownloadUsesTheNodeBuild(t *testing.T) {
	for _, fixture := range []struct {
		platform, family, release, build string
	}{
		{"windows/amd64", "llama-cpp", "llama-cpp-prism-b10743", "engine-windows-cuda-x64"},
		{"darwin/arm64", "mlx-lm", "mlx-lm-0.32.2", "engine-mlx-lm-macos-arm64"},
	} {
		t.Run(fixture.family, func(t *testing.T) {
			hub := newMockRemoteHub()
			peer := newMockNodePeer("gpu", fixture.platform)
			hub.peers["gpu"] = peer
			setNodeResponse(peer, remote.MethodNodeDownloadStart, RemoteDownloadTask{TaskID: "engine-1", Kind: "engine", State: "queued"})
			svc, _ := newNodeTestService(t, hub)
			req := NodeDownloadStartRequest{Kind: "engine", Family: fixture.family, ReleaseID: fixture.release, BuildID: fixture.build}
			req.TargetPlatform = "linux/amd64"
			if _, e := svc.StartNodeDownload(t.Context(), "gpu", req); e == nil || e.Code != "invalid_request" ||
				len(peer.methodCalls(remote.MethodNodeDownloadStart)) != 0 {
				t.Fatalf("wrong platform accepted: %v", e)
			}
			req.TargetPlatform = ""
			if _, e := svc.StartNodeDownload(t.Context(), "gpu", req); e != nil {
				t.Fatal(e)
			}
			wire := nodeRPCParams[NodeDownloadStartRequest](t, peer, remote.MethodNodeDownloadStart)
			_, release, build, e := remoteEngineBuild(ManagedEngineInstallRequest{
				Family: fixture.family, ReleaseID: fixture.release, BuildID: fixture.build, TargetPlatform: fixture.platform,
			})
			if e != nil || wire.TargetPlatform != fixture.platform || wire.SourceURL != managedEngineSourceURL(release, build) ||
				wire.InstallMode != string(build.AcquireMode) || wire.RuntimeProfile != build.Profile {
				t.Fatalf("wrong engine build forwarded: %+v, %v", wire, e)
			}
			if build.ManagedSpec != nil && (wire.Python != build.ManagedSpec.Python || !slices.Equal(wire.Packages, build.ManagedSpec.Packages) ||
				!slices.Equal(wire.WheelURLs, build.ManagedSpec.WheelURLs)) {
				t.Fatalf("managed build spec not forwarded: %+v", wire)
			}
			for _, artifact := range build.Artifacts {
				if artifact.Role == "runtime" && (wire.RuntimeSourceURL != artifact.URL || wire.RuntimeExpectedSHA256 != artifact.SHA256) {
					t.Fatalf("wrong runtime artifact: %+v", wire)
				}
				if artifact.Role == "engine" && wire.ExpectedSHA256 != artifact.SHA256 {
					t.Fatalf("wrong engine checksum: %+v", wire)
				}
			}
		})
	}
}
