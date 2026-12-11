package core

import (
	"context"
	"inferyard/studio/internal/remote"
	"testing"
	"time"
)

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

func TestUpgradeNodeTwoHopRecoveryBoundsSlowPingToWaitBudget(t *testing.T) {
	svc, hub, peerOld := newTwoHopTestEnv(t, "0.0.48", "0.0.52")
	var peerBridge *mockNodePeer
	peerOld.beforeCall = func(_ context.Context, method string) error {
		if method == remote.MethodNodeCLIUpgrade {
			peerBridge = swapNodePeer(hub, peerOld, "0.0.50", func(b *mockNodePeer) {
				b.errors[remote.MethodNodeCLIUpgrade] = remote.ErrPeerOffline
				b.beforeCall = func(callCtx context.Context, m string) error {
					if m != remote.MethodNodePing || len(b.methodCalls(remote.MethodNodeCLIUpgrade)) == 0 {
						return nil
					}
					select {
					case <-callCtx.Done():
						return callCtx.Err()
					case <-time.After(900 * time.Millisecond):
						return nil
					}
				}
			})
		}
		return nil
	}
	start := time.Now()
	_, apiErr := svc.UpgradeNode(t.Context(), "gpu")
	elapsed := time.Since(start)
	if apiErr == nil || apiErr.Code != "node_upgrade_timeout" || elapsed >= 650*time.Millisecond {
		t.Fatalf("slow ping must abort at waitDeadline: err=%+v elapsed=%v", apiErr, elapsed)
	}
	if peerBridge == nil || len(peerBridge.methodCalls(remote.MethodNodeCLIUpgrade)) != 1 {
		t.Fatalf("expected 0 re-dispatches on same peer")
	}
}
