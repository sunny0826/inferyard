package core

import (
	"context"
	"inferyard/studio/internal/remote"
	"maps"
	"strings"
	"time"
)

func (m *NodeManager) enrichNodeSnapshot(snapshot *NodeSnapshot) {
	if !snapshot.Online || m.hub == nil {
		return
	}
	peer, ok := m.hub.Peer(snapshot.Record.NodeID)
	if !ok || peer == nil || !peer.Connected() {
		return
	}
	if v2, isV2 := peer.(remote.ControlV2Peer); isV2 {
		snapshot.ProtocolVersion = v2.ProtocolVersion()
	}
}

func isWindowsOSHint(nodeOS string) bool {
	lower := strings.ToLower(strings.TrimSpace(nodeOS))
	return lower == "windows" || strings.HasPrefix(lower, "windows/")
}

func NodeManualInstallOnlyCommand(target string) string {
	return NodeManualInstallOnlyCommandForOS(target, "")
}

func NodeManualInstallOnlyCommandForOS(target, nodeOS string) string {
	if isWindowsOSHint(nodeOS) {
		return remote.ManualUpgradeCommandWindows(target, "", false)
	}
	return remote.ManualUpgradeCommandUnix(target, "", false)
}

func NodeManualUpgradeCommand(target, stateDir string) string {
	return NodeManualUpgradeCommandForOS(target, stateDir, "")
}

func NodeManualUpgradeCommandForOS(target, stateDir, nodeOS string) string {
	if isWindowsOSHint(nodeOS) {
		return remote.ManualUpgradeCommandWindows(target, stateDir, true)
	}
	return remote.ManualUpgradeCommandUnix(target, stateDir, true)
}

func detailString(details map[string]any, key string) string {
	if details == nil {
		return ""
	}
	v, _ := details[key].(string)
	return strings.TrimSpace(v)
}

func detailBool(details map[string]any, key string) (bool, bool) {
	if details == nil {
		return false, false
	}
	v, ok := details[key].(bool)
	return v, ok
}

func formatNodeUpgradeCallError(ctx context.Context, failure *ApiError, target, nodeOS string) *ApiError {
	if failure.Code == "cancelled" && ctx.Err() == nil {
		return Err("node_upgrade_timeout")
	}
	if failure.Code == "method_not_found" {
		return &ApiError{
			Code:        "cli_upgrade_unsupported",
			Message:     failure.Message,
			Limitations: []string{},
			Details: map[string]any{
				"manual_command":    NodeManualInstallOnlyCommandForOS(target, nodeOS),
				"state_dir_unknown": true,
				"reason":            "legacy_agent",
			},
		}
	}
	if failure.Code != "cli_upgrade_unsupported" {
		return failure
	}
	out := *failure
	out.Details = maps.Clone(failure.Details)
	if out.Details == nil {
		out.Details = map[string]any{}
	}
	stateDir := detailString(failure.Details, "state_dir")
	isDefault, hasDefault := detailBool(failure.Details, "default_state_dir")
	switch {
	case stateDir != "" && !(hasDefault && isDefault):
		out.Details["manual_command"] = NodeManualUpgradeCommandForOS(target, stateDir, nodeOS)
	case hasDefault && isDefault:
		out.Details["manual_command"] = NodeManualUpgradeCommandForOS(target, "", nodeOS)
	default:
		out.Details["manual_command"] = NodeManualInstallOnlyCommandForOS(target, nodeOS)
		out.Details["state_dir_unknown"] = true
	}
	return &out
}

func (s *Service) nodeUpgradeParams(version string) map[string]string {
	params := map[string]string{"version": version}
	if proxy := str(s.Settings().Effective.DownloadProxy); proxy != "" {
		params["proxy_origin"] = proxy
	}
	return params
}

func (s *Service) pollOnlineNodeVersion(ctx context.Context, nodeID string) (string, remote.NodePeer) {
	if snap, err := s.Node(nodeID); err != nil || !snap.Online {
		return "", nil
	}
	return s.pingNodeVersion(ctx, nodeID)
}

func (s *Service) waitForNodeUpgrade(ctx context.Context, nodeID, target string) (NodeRecord, *ApiError) {
	answered, confirmed := "", ""
	var confirmedPeer remote.NodePeer
	deadline := time.Now().Add(nodeUpgradeReconnectTimeout)
	for time.Now().Before(deadline) {
		if !sleepContext(ctx, nodeUpgradePollInterval) {
			return NodeRecord{}, Err("cancelled")
		}
		var peer remote.NodePeer
		if answered, peer = s.pollOnlineNodeVersion(ctx, nodeID); answered == target {
			return s.nodes.recordCLIVersion(nodeID, answered)
		}
		if answered != "" {
			confirmed, confirmedPeer = answered, peer
		}
	}
	return s.finishTimedOutUpgrade(ctx, nodeID, answered, confirmed, confirmedPeer)
}

func (s *Service) finishTimedOutUpgrade(ctx context.Context, nodeID, answered, confirmed string, confirmedPeer remote.NodePeer) (NodeRecord, *ApiError) {
	if ctx.Err() != nil {
		return NodeRecord{}, Err("cancelled")
	}
	if current, failure := s.nodes.peer(nodeID); failure == nil && confirmed != "" && current == confirmedPeer {
		if _, failure := s.nodes.recordCLIVersion(nodeID, confirmed); failure != nil {
			return NodeRecord{}, failure
		}
	}
	if answered != "" {
		return NodeRecord{}, Err("node_upgrade_version_mismatch")
	}
	return NodeRecord{}, Err("node_upgrade_timeout")
}

func (m *NodeManager) recordCLIVersion(nodeID, version string) (NodeRecord, *ApiError) {
	record, apiErr := m.updateRecord(nodeID, func(r *NodeRecord) { r.CLIVersion = version })
	if apiErr == nil || apiErr.Code == "internal_error" {
		m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID})
	}
	return record, apiErr
}

func (s *Service) pingNodeVersion(ctx context.Context, nodeID string) (string, remote.NodePeer) {
	peer, failure := s.nodes.peer(nodeID)
	if failure != nil {
		return "", nil
	}
	pingCtx, cancel := context.WithTimeout(ctx, nodeProbeTimeout)
	defer cancel()
	var ping struct {
		CLIVersion string `json:"cli_version"`
	}
	if peer.Call(pingCtx, remote.MethodNodePing, struct{}{}, &ping) != nil {
		return "", peer
	}
	return strings.TrimPrefix(ping.CLIVersion, "v"), peer
}
