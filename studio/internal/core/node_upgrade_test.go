package core

import (
	"context"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

func TestNodeCLIOutdatedComparesSemver(t *testing.T) {
	for _, tc := range []struct {
		node, hub string
		want      bool
	}{
		{"0.0.26", "0.0.27", true}, {"0.0.27", "0.0.27", false}, {"0.0.28", "0.0.27", false},
		{"0.0.9", "0.0.10", true}, {"0.0.26", "dev", false}, {"", "0.0.27", false},
	} {
		if got := NodeCLIOutdated(tc.node, tc.hub); got != tc.want {
			t.Errorf("NodeCLIOutdated(%q, %q) = %v, want %v", tc.node, tc.hub, got, tc.want)
		}
	}
}

func withHubVersion(t *testing.T, version string) {
	t.Helper()
	previous := Version
	Version = version
	t.Cleanup(func() { Version = previous })
}

func fastNodeUpgradeTimers(t *testing.T) {
	t.Helper()
	reconnect, poll := nodeUpgradeReconnectTimeout, nodeUpgradePollInterval
	nodeUpgradeReconnectTimeout, nodeUpgradePollInterval = 300*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { nodeUpgradeReconnectTimeout, nodeUpgradePollInterval = reconnect, poll })
}

func TestUpgradeNodeSendsHubVersionAndWaitsForReconnect(t *testing.T) {
	withHubVersion(t, "1.2.4")
	fastNodeUpgradeTimers(t)
	hub := newMockRemoteHub()
	peer := newMockNodePeer("gpu", "linux/amd64")
	hub.peers["gpu"] = peer
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Online && s.Record.CLIVersion == "1.2.3" })
	svc.mu.Lock()
	svc.settings.DownloadProxy = ptr("http://proxy.test:7890")
	svc.mu.Unlock()
	peer.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodNodeCLIUpgrade {
			go func() {
				time.Sleep(30 * time.Millisecond)
				upgraded := peer.info
				setNodeResponse(peer, remote.MethodNodePing, map[string]any{"ok": true, "cli_version": "v1.2.4"})
				hub.events <- remote.HubEvent{Type: remote.HubEventPeerDisconnected, NodeID: "gpu"}
				hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: "gpu", Peer: &upgraded}
			}()
		}
		return nil
	}
	record, e := svc.UpgradeNode(t.Context(), "gpu")
	if e != nil || record.CLIVersion != "1.2.4" {
		t.Fatalf("UpgradeNode must return the ping-confirmed version: %+v, %v", record, e)
	}
	if snap, _ := svc.Node("gpu"); snap.Record.CLIVersion != "1.2.4" {
		t.Fatalf("node record must hold the ping-confirmed version, got %q", snap.Record.CLIVersion)
	}
	params := nodeRPCParams[map[string]string](t, peer, remote.MethodNodeCLIUpgrade)
	if params["version"] != "1.2.4" || params["proxy_origin"] != "http://proxy.test:7890" {
		t.Fatalf("upgrade params = %+v", params)
	}
}

func reconnectOnUpgrade(hub *mockRemoteHub, peer *mockNodePeer, helloVersion string) {
	peer.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodNodeCLIUpgrade {
			go func() {
				time.Sleep(20 * time.Millisecond)
				upgraded := peer.info
				upgraded.CLIVersion = helloVersion
				hub.events <- remote.HubEvent{Type: remote.HubEventPeerDisconnected, NodeID: peer.info.NodeID}
				hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: peer.info.NodeID, Peer: &upgraded}
			}()
		}
		return nil
	}
}

func TestUpgradeNodeReportsRejectionsAndUnconfirmedVersions(t *testing.T) {
	withHubVersion(t, "1.2.4")
	fastNodeUpgradeTimers(t)
	hub := newMockRemoteHub()
	peer := newMockNodePeer("gpu", "linux/amd64")
	hub.peers["gpu"] = peer
	svc, _ := newNodeTestService(t, hub)
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Online })

	setNodeRPCError(peer, remote.MethodNodeCLIUpgrade, &remote.RPCError{Code: "run_active", Message: "busy"})
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "run_active" {
		t.Fatalf("busy node error = %v", e)
	}
	setNodeRPCError(peer, remote.MethodNodeCLIUpgrade, nil)
	setNodeResponse(peer, remote.MethodNodeCLIUpgrade, map[string]string{"state": "restarting"})

	setNodeResponse(peer, remote.MethodNodePing, map[string]any{"ok": true, "cli_version": "1.2.3"})
	reconnectOnUpgrade(hub, peer, "1.2.4")
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "node_upgrade_version_mismatch" {
		t.Fatalf("hello-only version must not count as upgraded: %v", e)
	}
	if snap, _ := svc.Node("gpu"); snap.Record.CLIVersion != "1.2.3" {
		t.Fatalf("ping-confirmed old version must stay on the record for retries, got %q", snap.Record.CLIVersion)
	}

	setNodeRPCError(peer, remote.MethodNodePing, context.DeadlineExceeded)
	reconnectOnUpgrade(hub, peer, "1.2.3")
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "node_upgrade_timeout" {
		t.Fatalf("silent ping must be a timeout, not a mismatch: %v", e)
	}
	setNodeRPCError(peer, remote.MethodNodePing, nil)

	pings := 0
	peer.beforeCall = func(_ context.Context, method string) error {
		switch method {
		case remote.MethodNodeCLIUpgrade:
			hello := peer.info
			hello.CLIVersion = "1.2.4"
			hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: "gpu", Peer: &hello}
		case remote.MethodNodePing:
			if pings++; pings > 1 {
				return context.DeadlineExceeded
			}
		}
		return nil
	}
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "node_upgrade_timeout" {
		t.Fatalf("last silent ping must report a timeout: %v", e)
	}
	if snap, _ := svc.Node("gpu"); snap.Record.CLIVersion != "1.2.3" {
		t.Fatalf("timeout must keep the last ping-confirmed version for retries, got %q", snap.Record.CLIVersion)
	}

	peer.beforeCall = nil
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerDisconnected, NodeID: "gpu"}
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return !s.Online })
	calls := len(peer.methodCalls(remote.MethodNodeCLIUpgrade))
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "node_offline" || len(peer.methodCalls(remote.MethodNodeCLIUpgrade)) != calls {
		t.Fatalf("offline node must fail before sending: %v", e)
	}
	upgraded := peer.info
	upgraded.CLIVersion = "1.2.4"
	hub.events <- remote.HubEvent{Type: remote.HubEventPeerConnected, NodeID: "gpu", Peer: &upgraded}
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool { return s.Online && s.Record.CLIVersion == "1.2.4" })
	if _, e := svc.UpgradeNode(t.Context(), "gpu"); e == nil || e.Code != "conflict" || e.Details["reason"] != "node_upgrade_not_needed" {
		t.Fatalf("up-to-date node error = %v", e)
	}
}
