package core

import (
	"context"
	"inferyard/studio/internal/remote"
	"testing"
	"time"
)

func newTwoHopTestEnv(t *testing.T, nodeVer, hubVer string) (*Service, *mockRemoteHub, *mockNodePeer) {
	t.Helper()
	withHubVersion(t, hubVer)
	fastNodeUpgradeTimers(t)
	svc, hub, peer, _ := newTestNodeEnv(t, "gpu", "linux/amd64", func(p *mockNodePeer) {
		p.info.CLIVersion = nodeVer
		p.responses[remote.MethodNodePing] = map[string]any{"ok": true, "cli_version": nodeVer}
	})
	waitForRemoteNodeState(t, svc, "gpu", func(s NodeSnapshot) bool {
		return s.Online && s.Record.CLIVersion == nodeVer
	})
	return svc, hub, peer
}

func swapNodePeer(hub *mockRemoteHub, old *mockNodePeer, nextVer string, mutate func(*mockNodePeer)) *mockNodePeer {
	old.setConnected(false)
	return replacePeer(hub, old, func(p *mockNodePeer) {
		p.info.CLIVersion = nextVer
		p.responses[remote.MethodNodePing] = map[string]any{"ok": true, "cli_version": nextVer}
		if mutate != nil {
			mutate(p)
		}
	})
}

func TestUpgradeNodeOldStudioAndBridgeStudioUseSingleHop(t *testing.T) {
	cases := []struct {
		name    string
		nodeVer string
		hubVer  string
	}{
		{name: "old_studio_0_0_49", nodeVer: "0.0.48", hubVer: "0.0.49"},
		{name: "bridge_studio_0_0_50", nodeVer: "0.0.48", hubVer: "0.0.50"},
		{name: "post_bridge_node_0_0_50", nodeVer: "0.0.50", hubVer: "0.0.52"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, hub, peer := newTwoHopTestEnv(t, tc.nodeVer, tc.hubVer)
			var nextPeer *mockNodePeer
			peer.beforeCall = func(_ context.Context, method string) error {
				if method == remote.MethodNodeCLIUpgrade {
					nextPeer = swapNodePeer(hub, peer, tc.hubVer, nil)
				}
				return nil
			}
			record, apiErr := svc.UpgradeNode(t.Context(), "gpu")
			if apiErr != nil || record.CLIVersion != tc.hubVer {
				t.Fatalf("UpgradeNode(%s -> %s) = (%+v, %+v)", tc.nodeVer, tc.hubVer, record, apiErr)
			}
			if got := len(peer.methodCalls(remote.MethodNodeCLIUpgrade)); got != 1 {
				t.Fatalf("old peer upgrade calls = %d, want 1", got)
			}
			if params := nodeRPCParams[map[string]string](t, peer, remote.MethodNodeCLIUpgrade); params["version"] != tc.hubVer {
				t.Fatalf("upgrade params = %+v, want version=%s", params, tc.hubVer)
			}
			if nextPeer == nil || len(nextPeer.methodCalls(remote.MethodNodeCLIUpgrade)) != 0 {
				t.Fatalf("expected 0 upgrade calls on upgraded peer")
			}
		})
	}
}

func TestUpgradeNodeTwoHopSkippedBridgeSuccess(t *testing.T) {
	svc, hub, peerOld := newTwoHopTestEnv(t, "0.0.48", "0.0.52")
	svc.mu.Lock()
	svc.settings.DownloadProxy = ptr("http://proxy.test:7890")
	svc.mu.Unlock()

	var peerBridge, peerTarget *mockNodePeer
	peerOld.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodNodeCLIUpgrade {
			peerBridge = swapNodePeer(hub, peerOld, "0.0.50", func(b *mockNodePeer) {
				b.beforeCall = func(_ context.Context, m string) error {
					if m == remote.MethodNodeCLIUpgrade {
						peerTarget = swapNodePeer(hub, b, "0.0.52", nil)
					}
					return nil
				}
			})
		}
		return nil
	}

	record, apiErr := svc.UpgradeNode(t.Context(), "gpu")
	if apiErr != nil || record.CLIVersion != "0.0.52" {
		t.Fatalf("UpgradeNode 2-hop = (%+v, %+v), want 0.0.52", record, apiErr)
	}
	if snap, _ := svc.Node("gpu"); snap.Record.CLIVersion != "0.0.52" {
		t.Fatalf("persisted CLIVersion = %q, want 0.0.52", snap.Record.CLIVersion)
	}
	hop1 := nodeRPCParams[map[string]string](t, peerOld, remote.MethodNodeCLIUpgrade)
	if hop1["version"] != "0.0.50" || hop1["proxy_origin"] != "http://proxy.test:7890" {
		t.Fatalf("hop1 params = %+v", hop1)
	}
	if peerBridge == nil {
		t.Fatal("bridge peer was never connected")
	}
	hop2 := nodeRPCParams[map[string]string](t, peerBridge, remote.MethodNodeCLIUpgrade)
	if hop2["version"] != "0.0.52" || hop2["proxy_origin"] != "http://proxy.test:7890" {
		t.Fatalf("hop2 params = %+v", hop2)
	}
	if peerTarget == nil || len(peerTarget.methodCalls(remote.MethodNodeCLIUpgrade)) != 0 {
		t.Fatal("target peer must receive 0 upgrade calls")
	}
}

func TestUpgradeNodeTwoHopPeerSupersessionRedispatchesOnce(t *testing.T) {
	cases := []struct {
		name    string
		hop2Err error
	}{
		{name: "node_offline", hop2Err: remote.ErrPeerOffline},
		{name: "cancelled", hop2Err: &remote.RPCError{Code: "cancelled", Message: "peer superseded"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, hub, peerOld := newTwoHopTestEnv(t, "0.0.48", "0.0.52")
			svc.mu.Lock()
			svc.settings.DownloadProxy = ptr("http://proxy.test:7890")
			svc.mu.Unlock()

			var peerBridge1, peerBridge2, peerTarget *mockNodePeer
			peerOld.beforeCall = func(_ context.Context, method string) error {
				if method == remote.MethodNodeCLIUpgrade {
					peerBridge1 = swapNodePeer(hub, peerOld, "0.0.50", func(b1 *mockNodePeer) {
						b1.errors[remote.MethodNodeCLIUpgrade] = tc.hop2Err
						b1.beforeCall = func(_ context.Context, m string) error {
							if m == remote.MethodNodeCLIUpgrade {
								peerBridge2 = swapNodePeer(hub, b1, "0.0.50", func(b2 *mockNodePeer) {
									b2.beforeCall = func(_ context.Context, m2 string) error {
										if m2 == remote.MethodNodeCLIUpgrade {
											peerTarget = swapNodePeer(hub, b2, "0.0.52", nil)
										}
										return nil
									}
								})
							}
							return nil
						}
					})
				}
				return nil
			}

			record, apiErr := svc.UpgradeNode(t.Context(), "gpu")
			if apiErr != nil || record.CLIVersion != "0.0.52" {
				t.Fatalf("UpgradeNode supersession (%s) = (%+v, %+v)", tc.name, record, apiErr)
			}
			if got := len(peerBridge1.methodCalls(remote.MethodNodeCLIUpgrade)); got != 1 {
				t.Fatalf("peerBridge1 calls = %d, want 1", got)
			}
			if peerBridge2 == nil || len(peerBridge2.methodCalls(remote.MethodNodeCLIUpgrade)) != 1 {
				t.Fatalf("peerBridge2 must receive exactly 1 re-dispatch")
			}
			reParams := nodeRPCParams[map[string]string](t, peerBridge2, remote.MethodNodeCLIUpgrade)
			if reParams["version"] != "0.0.52" || reParams["proxy_origin"] != "http://proxy.test:7890" {
				t.Fatalf("re-dispatch params = %+v", reParams)
			}
			if peerTarget == nil || len(peerTarget.methodCalls(remote.MethodNodeCLIUpgrade)) != 0 {
				t.Fatal("target peer must receive 0 upgrade calls")
			}
		})
	}
}

func TestUpgradeNodeTwoHopPeerSupersessionAlreadyAtTargetNoRedispatch(t *testing.T) {
	svc, hub, peerOld := newTwoHopTestEnv(t, "0.0.48", "0.0.52")
	var peerBridge1, peerTarget *mockNodePeer
	peerOld.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodNodeCLIUpgrade {
			peerBridge1 = swapNodePeer(hub, peerOld, "0.0.50", func(b1 *mockNodePeer) {
				b1.errors[remote.MethodNodeCLIUpgrade] = remote.ErrPeerOffline
				b1.beforeCall = func(_ context.Context, m string) error {
					if m == remote.MethodNodeCLIUpgrade {
						peerTarget = swapNodePeer(hub, b1, "0.0.52", nil)
					}
					return nil
				}
			})
		}
		return nil
	}

	record, apiErr := svc.UpgradeNode(t.Context(), "gpu")
	if apiErr != nil || record.CLIVersion != "0.0.52" {
		t.Fatalf("UpgradeNode already-at-target = (%+v, %+v)", record, apiErr)
	}
	if len(peerBridge1.methodCalls(remote.MethodNodeCLIUpgrade)) != 1 {
		t.Fatalf("peerBridge1 calls = %d, want 1", len(peerBridge1.methodCalls(remote.MethodNodeCLIUpgrade)))
	}
	if peerTarget == nil || len(peerTarget.methodCalls(remote.MethodNodeCLIUpgrade)) != 0 {
		t.Fatal("already-upgraded peer must receive 0 re-dispatches")
	}
}

func TestUpgradeNodeTwoHopPeerSupersessionUserCancelStopsImmediately(t *testing.T) {
	svc, hub, peerOld := newTwoHopTestEnv(t, "0.0.48", "0.0.52")
	prevReconnect := nodeUpgradeReconnectTimeout
	nodeUpgradeReconnectTimeout = 2 * time.Second
	t.Cleanup(func() { nodeUpgradeReconnectTimeout = prevReconnect })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	cancelledAt := make(chan time.Time, 1)
	var peerBridge1 *mockNodePeer
	peerOld.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodNodeCLIUpgrade {
			peerBridge1 = swapNodePeer(hub, peerOld, "0.0.50", func(b1 *mockNodePeer) {
				b1.errors[remote.MethodNodeCLIUpgrade] = remote.ErrPeerOffline
				b1.beforeCall = func(_ context.Context, m string) error {
					if m == remote.MethodNodeCLIUpgrade {
						b1.setConnected(false)
						hub.events <- remote.HubEvent{Type: remote.HubEventPeerDisconnected, NodeID: "gpu"}
						go func() {
							time.Sleep(25 * time.Millisecond)
							cancelledAt <- time.Now()
							cancel()
						}()
					}
					return nil
				}
			})
		}
		return nil
	}

	_, apiErr := svc.UpgradeNode(ctx, "gpu")
	elapsed := time.Since(<-cancelledAt)
	if apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("UpgradeNode user cancel = %+v, want cancelled", apiErr)
	}
	if elapsed >= time.Second {
		t.Fatalf("cancel took %v after ctx cancellation, expected prompt exit before reconnect timeout %v", elapsed, nodeUpgradeReconnectTimeout)
	}
	if len(peerBridge1.methodCalls(remote.MethodNodeCLIUpgrade)) != 1 {
		t.Fatalf("peerBridge1 calls = %d, want 1 (0 re-dispatches)", len(peerBridge1.methodCalls(remote.MethodNodeCLIUpgrade)))
	}
}

func TestUpgradeNodeTwoHopSameBridgePeerNoRedispatchTimesOut(t *testing.T) {
	cases := []struct {
		name    string
		hop2Err error
	}{
		{name: "node_offline", hop2Err: remote.ErrPeerOffline},
		{name: "cancelled", hop2Err: &remote.RPCError{Code: "cancelled", Message: "cancelled on same peer"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, hub, peerOld := newTwoHopTestEnv(t, "0.0.48", "0.0.52")
			var peerBridge1 *mockNodePeer
			peerOld.beforeCall = func(_ context.Context, method string) error {
				if method == remote.MethodNodeCLIUpgrade {
					peerBridge1 = swapNodePeer(hub, peerOld, "0.0.50", func(b1 *mockNodePeer) {
						b1.errors[remote.MethodNodeCLIUpgrade] = tc.hop2Err
					})
				}
				return nil
			}

			_, apiErr := svc.UpgradeNode(t.Context(), "gpu")
			if apiErr == nil || apiErr.Code != "node_upgrade_version_mismatch" {
				t.Fatalf("same-peer (%s) error = %+v, want node_upgrade_version_mismatch", tc.name, apiErr)
			}
			if got := len(peerBridge1.methodCalls(remote.MethodNodeCLIUpgrade)); got != 1 {
				t.Fatalf("same peerBridge1 calls = %d, want 1 (0 re-dispatches)", got)
			}
			if snap, _ := svc.Node("gpu"); snap.Record.CLIVersion != "0.0.50" {
				t.Fatalf("persisted version = %q, want 0.0.50", snap.Record.CLIVersion)
			}
		})
	}
}

func TestUpgradeNodeTwoHopRedispatchBoundedToOne(t *testing.T) {
	cases := []struct {
		name      string
		secondErr error
		wantCode  string
	}{
		{name: "second_offline", secondErr: remote.ErrPeerOffline, wantCode: "node_upgrade_version_mismatch"},
		{name: "second_cancelled", secondErr: &remote.RPCError{Code: "cancelled", Message: "superseded again"}, wantCode: "node_upgrade_timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, hub, peerOld := newTwoHopTestEnv(t, "0.0.48", "0.0.52")
			var peerBridge1, peerBridge2, peerBridge3 *mockNodePeer
			peerOld.beforeCall = func(_ context.Context, method string) error {
				if method == remote.MethodNodeCLIUpgrade {
					peerBridge1 = swapNodePeer(hub, peerOld, "0.0.50", func(b1 *mockNodePeer) {
						b1.errors[remote.MethodNodeCLIUpgrade] = remote.ErrPeerOffline
						b1.beforeCall = func(_ context.Context, m string) error {
							if m == remote.MethodNodeCLIUpgrade {
								peerBridge2 = swapNodePeer(hub, b1, "0.0.50", func(b2 *mockNodePeer) {
									b2.errors[remote.MethodNodeCLIUpgrade] = tc.secondErr
									b2.beforeCall = func(_ context.Context, m2 string) error {
										if m2 == remote.MethodNodeCLIUpgrade {
											peerBridge3 = swapNodePeer(hub, b2, "0.0.50", nil)
										}
										return nil
									}
								})
							}
							return nil
						}
					})
				}
				return nil
			}

			_, apiErr := svc.UpgradeNode(t.Context(), "gpu")
			if apiErr == nil || apiErr.Code != tc.wantCode {
				t.Fatalf("bounded re-dispatch (%s) = %+v, want %s", tc.name, apiErr, tc.wantCode)
			}
			if len(peerBridge1.methodCalls(remote.MethodNodeCLIUpgrade)) != 1 {
				t.Fatalf("peerBridge1 calls = %d, want 1", len(peerBridge1.methodCalls(remote.MethodNodeCLIUpgrade)))
			}
			if peerBridge2 == nil || len(peerBridge2.methodCalls(remote.MethodNodeCLIUpgrade)) != 1 {
				t.Fatalf("peerBridge2 must receive exactly 1 re-dispatch")
			}
			if peerBridge3 == nil || len(peerBridge3.methodCalls(remote.MethodNodeCLIUpgrade)) != 0 {
				t.Fatalf("peerBridge3 must receive 0 calls (re-dispatch bounded to 1)")
			}
		})
	}
}

func TestUpgradeNodeTwoHopPreservesManualTakeoverAndBusyErrors(t *testing.T) {
	t.Run("non_uv_custom_state_dir_targets_final", func(t *testing.T) {
		svc, _, peerOld := newTwoHopTestEnv(t, "0.0.48", "0.0.52")
		setNodeRPCError(peerOld, remote.MethodNodeCLIUpgrade, &remote.RPCError{
			Code:    "cli_upgrade_unsupported",
			Message: "agent is not running from a uv tool install",
			Details: map[string]any{"state_dir": "/srv/custom-node", "default_state_dir": false},
		})
		_, apiErr := svc.UpgradeNode(t.Context(), "gpu")
		wantCmd := NodeManualUpgradeCommandForOS("0.0.52", "/srv/custom-node", "linux")
		if apiErr == nil || apiErr.Code != "cli_upgrade_unsupported" || apiErr.Details["manual_command"] != wantCmd {
			t.Fatalf("non-uv hop1 error = %+v, want manual_command=%q", apiErr, wantCmd)
		}
		if params := nodeRPCParams[map[string]string](t, peerOld, remote.MethodNodeCLIUpgrade); params["version"] != "0.0.50" {
			t.Fatalf("hop1 dispatched version = %q, want 0.0.50", params["version"])
		}
	})

	t.Run("legacy_method_not_found_targets_final", func(t *testing.T) {
		svc, _, peerOld := newTwoHopTestEnv(t, "0.0.46", "0.0.52")
		setNodeRPCError(peerOld, remote.MethodNodeCLIUpgrade, &remote.RPCError{
			Code: "method_not_found", Message: "unsupported RPC method: node.cli_upgrade",
		})
		_, apiErr := svc.UpgradeNode(t.Context(), "gpu")
		wantCmd := NodeManualInstallOnlyCommandForOS("0.0.52", "linux")
		if apiErr == nil || apiErr.Code != "cli_upgrade_unsupported" || apiErr.Details["manual_command"] != wantCmd ||
			apiErr.Details["state_dir_unknown"] != true || apiErr.Details["reason"] != "legacy_agent" {
			t.Fatalf("legacy hop1 error = %+v, want install-only %q + state_dir_unknown", apiErr, wantCmd)
		}
	})

	t.Run("busy_hop1", func(t *testing.T) {
		svc, _, peerOld := newTwoHopTestEnv(t, "0.0.48", "0.0.52")
		setNodeRPCError(peerOld, remote.MethodNodeCLIUpgrade, &remote.RPCError{Code: "run_active", Message: "busy"})
		_, apiErr := svc.UpgradeNode(t.Context(), "gpu")
		if apiErr == nil || apiErr.Code != "run_active" || len(peerOld.methodCalls(remote.MethodNodeCLIUpgrade)) != 1 {
			t.Fatalf("busy hop1 = %+v (calls=%d)", apiErr, len(peerOld.methodCalls(remote.MethodNodeCLIUpgrade)))
		}
	})

	t.Run("busy_hop2", func(t *testing.T) {
		svc, hub, peerOld := newTwoHopTestEnv(t, "0.0.48", "0.0.52")
		var peerBridge *mockNodePeer
		peerOld.beforeCall = func(_ context.Context, method string) error {
			if method == remote.MethodNodeCLIUpgrade {
				peerBridge = swapNodePeer(hub, peerOld, "0.0.50", func(b *mockNodePeer) {
					b.errors[remote.MethodNodeCLIUpgrade] = &remote.RPCError{Code: "run_active", Message: "busy on hop2"}
				})
			}
			return nil
		}
		_, apiErr := svc.UpgradeNode(t.Context(), "gpu")
		if apiErr == nil || apiErr.Code != "run_active" {
			t.Fatalf("busy hop2 = %+v, want run_active", apiErr)
		}
		if peerBridge == nil || len(peerBridge.methodCalls(remote.MethodNodeCLIUpgrade)) != 1 {
			t.Fatalf("busy hop2 must perform 0 re-dispatches")
		}
		if snap, _ := svc.Node("gpu"); snap.Record.CLIVersion != "0.0.50" {
			t.Fatalf("persisted CLIVersion after hop1 = %q, want 0.0.50", snap.Record.CLIVersion)
		}
	})
}
