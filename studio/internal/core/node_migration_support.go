package core

import (
	"context"
	"inferyard/studio/internal/core/version"
	"inferyard/studio/internal/remote"
	"maps"
	"strings"
)

func NodeCLIVersionMatches(nodeVersion, hubVersion string) bool {
	node, okNode := version.ParseSemver(strings.TrimSpace(nodeVersion))
	hub, okHub := version.ParseSemver(strings.TrimSpace(hubVersion))
	return okNode && okHub && version.CompareSemver(node, hub) == 0
}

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
		return
	}
	snapshot.ProtocolVersion = remote.ProtocolVersion
	if _, hasMig := m.hub.(remote.MigrationHub); !hasMig {
		return
	}
	target := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if _, err := normalizeMigrationTargetVersion(target); err != nil {
		return
	}
	snapshot.NeedsRuntimeMigration = NodeCLIVersionMatches(snapshot.Record.CLIVersion, target)
}

func (s *Service) migrateNodeRuntimeForUpgrade(ctx context.Context, nodeID, target string) (NodeRecord, *ApiError) {
	_, err := s.MigrateNodeRuntime(ctx, nodeID, NodeRuntimeMigrationRequest{
		TargetVersion: target,
		Proxy:         str(s.Settings().Effective.DownloadProxy),
	})
	if err != nil {
		return NodeRecord{}, err
	}
	updated, err := s.Node(nodeID)
	if err != nil {
		return NodeRecord{}, err
	}
	return updated.Record, nil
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
