package core

import (
	"context"
	"errors"
	"inferyard/studio/internal/remote"
	"time"
)

var (
	nodeUpgradeCallTimeout      = 20 * time.Minute
	nodeUpgradeReconnectTimeout = 3 * time.Minute
	nodeUpgradePollInterval     = 500 * time.Millisecond
	nodeUpgradeBridgeVersion    = "0.0.50"
)

type hop2RecoverySpec struct {
	bridge      string
	target      string
	nodeOS      string
	issuingPeer remote.NodePeer
	deadline    time.Time
}

func needsBridgeUpgradeHop(nodeVer, target, bridge string) bool {
	return NodeCLIOutdated(nodeVer, bridge) && NodeCLIOutdated(bridge, target)
}

func isSupersededBridgePeer(answered, bridge string, peer, issuingPeer remote.NodePeer) bool {
	return answered == bridge && peer != nil && peer != issuingPeer
}

func (s *Service) dispatchNodeUpgrade(ctx context.Context, nodeID, dispatchVersion, manualTarget, nodeOS string) *ApiError {
	callCtx, cancel := context.WithTimeout(ctx, nodeUpgradeCallTimeout)
	defer cancel()
	failure := s.nodes.call(callCtx, nodeID, remote.MethodNodeCLIUpgrade, s.nodeUpgradeParams(dispatchVersion), nil)
	if failure == nil || failure.Code == "node_offline" {
		return nil
	}
	return formatNodeUpgradeCallError(ctx, failure, manualTarget, nodeOS)
}

func (s *Service) upgradeNodeTwoHop(ctx context.Context, nodeID, bridge, target, nodeOS string) (NodeRecord, *ApiError) {
	if failure := s.dispatchNodeUpgrade(ctx, nodeID, bridge, target, nodeOS); failure != nil {
		return NodeRecord{}, failure
	}
	if _, failure := s.waitForNodeUpgrade(ctx, nodeID, bridge); failure != nil {
		return NodeRecord{}, failure
	}
	return s.upgradeNodeHop2(ctx, nodeID, bridge, target, nodeOS)
}

func (s *Service) upgradeNodeHop2(ctx context.Context, nodeID, bridge, target, nodeOS string) (NodeRecord, *ApiError) {
	hop2Deadline := time.Now().Add(nodeUpgradeCallTimeout)
	issuingPeer, rawErr := s.dispatchNodeUpgradeRaw(ctx, nodeID, target, hop2Deadline)
	if rawErr == nil {
		return s.waitForNodeUpgrade(ctx, nodeID, target)
	}
	if rawErr.Code != "node_offline" && rawErr.Code != "cancelled" {
		return NodeRecord{}, formatNodeUpgradeCallError(ctx, rawErr, target, nodeOS)
	}
	if ctx.Err() != nil {
		return NodeRecord{}, Err("cancelled")
	}
	return s.recoverHop2AfterDisconnect(ctx, nodeID, hop2RecoverySpec{
		bridge: bridge, target: target, nodeOS: nodeOS, issuingPeer: issuingPeer, deadline: hop2Deadline,
	})
}

func (s *Service) dispatchNodeUpgradeRaw(ctx context.Context, nodeID, dispatchVersion string, deadline time.Time) (remote.NodePeer, *ApiError) {
	if ctx.Err() != nil {
		return nil, Err("cancelled")
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return nil, Err("node_upgrade_timeout")
	}
	peer, apiErr := s.nodes.peer(nodeID)
	if apiErr != nil {
		return nil, apiErr
	}
	callCtx, cancel := context.WithTimeout(ctx, remaining)
	defer cancel()
	if err := peer.Call(callCtx, remote.MethodNodeCLIUpgrade, s.nodeUpgradeParams(dispatchVersion), nil); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || callCtx.Err() != nil {
			return peer, Err("cancelled")
		}
		return peer, nodeEventError(err)
	}
	return peer, nil
}

func (s *Service) recoverHop2AfterDisconnect(ctx context.Context, nodeID string, spec hop2RecoverySpec) (NodeRecord, *ApiError) {
	waitBudget := min(nodeUpgradeReconnectTimeout, time.Until(spec.deadline))
	if waitBudget <= 0 {
		return s.finishTimedOutUpgrade(ctx, nodeID, "", "", nil)
	}
	waitDeadline := time.Now().Add(waitBudget)
	waitCtx, cancelWait := context.WithDeadline(ctx, waitDeadline)
	defer cancelWait()
	answered, confirmed := "", ""
	var confirmedPeer remote.NodePeer
	for time.Now().Before(waitDeadline) {
		if !sleepContext(ctx, min(nodeUpgradePollInterval, time.Until(waitDeadline))) {
			return NodeRecord{}, Err("cancelled")
		}
		if waitCtx.Err() != nil {
			break
		}
		nextAnswered, peer := s.pollOnlineNodeVersion(waitCtx, nodeID)
		if ctx.Err() != nil {
			return NodeRecord{}, Err("cancelled")
		}
		if nextAnswered == "" && waitCtx.Err() != nil {
			break
		}
		answered = nextAnswered
		if answered == spec.target {
			return s.nodes.recordCLIVersion(nodeID, answered)
		}
		if isSupersededBridgePeer(answered, spec.bridge, peer, spec.issuingPeer) {
			return s.redispatchHop2Once(ctx, nodeID, spec)
		}
		if answered != "" {
			confirmed, confirmedPeer = answered, peer
		}
	}
	return s.finishTimedOutUpgrade(ctx, nodeID, answered, confirmed, confirmedPeer)
}

func (s *Service) redispatchHop2Once(ctx context.Context, nodeID string, spec hop2RecoverySpec) (NodeRecord, *ApiError) {
	if ctx.Err() != nil {
		return NodeRecord{}, Err("cancelled")
	}
	if time.Until(spec.deadline) <= 0 {
		return NodeRecord{}, Err("node_upgrade_timeout")
	}
	_, reErr := s.dispatchNodeUpgradeRaw(ctx, nodeID, spec.target, spec.deadline)
	if reErr != nil && reErr.Code != "node_offline" {
		return NodeRecord{}, formatNodeUpgradeCallError(ctx, reErr, spec.target, spec.nodeOS)
	}
	return s.waitForNodeUpgrade(ctx, nodeID, spec.target)
}
