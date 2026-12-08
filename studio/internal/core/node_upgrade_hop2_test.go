package core

import (
	"context"
	"inferyard/studio/internal/remote"
	"slices"
	"testing"
)

func TestUpgradeNodeCurrentVersionV1ReachesHop2RuntimeMigration(t *testing.T) {
	withHubVersion(t, "1.2.4")
	var env *migTestEnv
	var v2Ready <-chan *migTestV2Candidate
	env = newRealMigrationEnv(t, migV1Hooks{
		cliVersion: "1.2.4",
		onStage: func(_ map[string]any, migID string) ([]string, *remote.RPCError) {
			v2Ready = env.spawnV2Async(t, migID, "gpu-v2-hop2")
			return nil, nil
		},
	})

	pre, apiErr := env.svc.Node(env.nodeID)
	mustAPI(t, apiErr)
	if pre.ProtocolVersion != remote.ProtocolVersion || !pre.NeedsRuntimeMigration {
		t.Fatalf("expected v1 current node to need runtime migration, got proto=%d needs=%v", pre.ProtocolVersion, pre.NeedsRuntimeMigration)
	}
	if !slices.ContainsFunc(env.svc.Nodes(), func(n NodeSnapshot) bool {
		return n.Record.NodeID == env.nodeID && n.ProtocolVersion == remote.ProtocolVersion && n.NeedsRuntimeMigration
	}) {
		t.Fatalf("Nodes() missing v1 migration flag for %s", env.nodeID)
	}

	rec, apiErr := env.svc.UpgradeNode(context.Background(), env.nodeID)
	mustAPI(t, apiErr)
	<-v2Ready
	if rec.CLIVersion != "1.2.4" {
		t.Fatalf("expected upgraded record CLI version 1.2.4, got %+v", rec)
	}
	post, apiErr := env.svc.Node(env.nodeID)
	mustAPI(t, apiErr)
	if post.ProtocolVersion != remote.ProtocolVersionV2 || post.NeedsRuntimeMigration {
		t.Fatalf("expected v2 migrated snapshot, got proto=%d needs=%v", post.ProtocolVersion, post.NeedsRuntimeMigration)
	}
	if _, secondErr := env.svc.UpgradeNode(context.Background(), env.nodeID); secondErr == nil ||
		secondErr.Code != "conflict" || secondErr.Details["reason"] != "node_upgrade_not_needed" {
		t.Fatalf("second UpgradeNode on v2 peer must return node_upgrade_not_needed, got %+v", secondErr)
	}
}

func TestUpgradeNodeDoesNotDowngradeNewerV1Peer(t *testing.T) {
	withHubVersion(t, "1.2.4")
	env := newRealMigrationEnv(t, migV1Hooks{cliVersion: "1.2.5"})

	snap, apiErr := env.svc.Node(env.nodeID)
	mustAPI(t, apiErr)
	if snap.ProtocolVersion != remote.ProtocolVersion || snap.NeedsRuntimeMigration {
		t.Fatalf("newer v1 node must not advertise NeedsRuntimeMigration, got proto=%d needs=%v", snap.ProtocolVersion, snap.NeedsRuntimeMigration)
	}
	if _, err := env.svc.UpgradeNode(context.Background(), env.nodeID); err == nil ||
		err.Code != "conflict" || err.Details["reason"] != "node_upgrade_not_needed" {
		t.Fatalf("UpgradeNode on newer v1 peer must return node_upgrade_not_needed, got %+v", err)
	}
}
