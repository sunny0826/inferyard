package core

import (
	"context"
	"strings"
	"time"

	"inferyard/studio/internal/remote"
)

var (
	nodeUpgradeCallTimeout      = 20 * time.Minute
	nodeUpgradeReconnectTimeout = 3 * time.Minute
	nodeUpgradePollInterval     = 500 * time.Millisecond
)

// NodeCLIOutdated reports whether a node CLI version is older than the Hub version.
func NodeCLIOutdated(nodeVersion, hubVersion string) bool {
	node, okNode := parseSemver(strings.TrimSpace(nodeVersion))
	hub, okHub := parseSemver(strings.TrimSpace(hubVersion))
	return okNode && okHub && compareSemver(node, hub) < 0
}

// UpgradeNode upgrades a remote node CLI to the Hub version and waits for it to reconnect.
func (s *Service) UpgradeNode(ctx context.Context, nodeID string) (NodeRecord, *ApiError) {
	if s.nodes == nil || !validNodeID(nodeID) {
		return NodeRecord{}, Err("not_found")
	}
	snap, failure := s.Node(nodeID)
	if failure != nil {
		return NodeRecord{}, failure
	}
	if !snap.Online {
		return NodeRecord{}, Err("node_offline")
	}
	target := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if !NodeCLIOutdated(snap.Record.CLIVersion, target) {
		return NodeRecord{}, Conflict("node_upgrade_not_needed")
	}
	settings := s.Settings().Effective
	params := map[string]string{"version": target}
	if proxy := str(settings.DownloadProxy); proxy != "" {
		params["proxy_origin"] = proxy
	}
	callCtx, cancel := context.WithTimeout(ctx, nodeUpgradeCallTimeout)
	defer cancel()
	if failure := s.nodes.call(callCtx, nodeID, remote.MethodNodeCLIUpgrade, params, nil); failure != nil && failure.Code != "node_offline" {
		if failure.Code == "cancelled" && ctx.Err() == nil {
			return NodeRecord{}, Err("node_upgrade_timeout")
		}
		return NodeRecord{}, failure
	}
	lastPinged := ""
	deadline := time.Now().Add(nodeUpgradeReconnectTimeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return NodeRecord{}, Err("cancelled")
		case <-time.After(nodeUpgradePollInterval):
		}
		lastPinged = ""
		if snap, err := s.Node(nodeID); err != nil || !snap.Online {
			continue
		}
		if lastPinged = s.pingNodeVersion(ctx, nodeID); lastPinged == target {
			return s.nodes.recordCLIVersion(nodeID, lastPinged)
		}
	}
	if ctx.Err() != nil {
		return NodeRecord{}, Err("cancelled")
	}
	if lastPinged != "" {
		if _, failure := s.nodes.recordCLIVersion(nodeID, lastPinged); failure != nil {
			return NodeRecord{}, failure
		}
		return NodeRecord{}, Err("node_upgrade_version_mismatch")
	}
	return NodeRecord{}, Err("node_upgrade_timeout")
}

func (m *NodeManager) recordCLIVersion(nodeID, version string) (NodeRecord, *ApiError) {
	m.mu.Lock()
	record, ok := m.records[nodeID]
	if !ok || record.Revoked {
		m.mu.Unlock()
		return NodeRecord{}, Err("not_found")
	}
	record.CLIVersion = version
	m.records[nodeID] = record
	persistErr := m.persistLocked()
	m.mu.Unlock()
	m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID})
	if persistErr != nil {
		return NodeRecord{}, Err("internal_error")
	}
	return record, nil
}

func (s *Service) pingNodeVersion(ctx context.Context, nodeID string) string {
	pingCtx, cancel := context.WithTimeout(ctx, nodeProbeTimeout)
	defer cancel()
	var ping struct {
		CLIVersion string `json:"cli_version"`
	}
	if s.nodes.call(pingCtx, nodeID, remote.MethodNodePing, struct{}{}, &ping) != nil {
		return ""
	}
	return strings.TrimPrefix(ping.CLIVersion, "v")
}
