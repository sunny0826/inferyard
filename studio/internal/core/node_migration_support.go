package core

import (
	"context"
	"inferyard/studio/internal/remote"
	"maps"
	"strings"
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
	snapshot.NeedsRuntimeMigration = !NodeCLIOutdated(snapshot.Record.CLIVersion, target)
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

func NodeManualUpgradeCommand(target, stateDir string) string {
	ver := strings.TrimPrefix(strings.TrimSpace(target), "v")
	cmd := "uv tool install --python 3.15 --upgrade inferyard==" + ver + " && inferyard agent run"
	dir := strings.TrimSpace(stateDir)
	if dir != "" && !strings.ContainsAny(dir, "\r\n") {
		cmd += " --state-dir " + shellQuoteArg(dir)
	}
	return cmd
}

func isSafeShellArgRune(r rune) bool {
	if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
		return true
	}
	return strings.ContainsRune("._/@:+-", r)
}

func shellQuoteArg(arg string) string {
	if arg == "" {
		return "''"
	}
	if strings.IndexFunc(arg, func(r rune) bool { return !isSafeShellArgRune(r) }) == -1 {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

func detailString(details map[string]any, key string) string {
	if details == nil {
		return ""
	}
	v, _ := details[key].(string)
	return strings.TrimSpace(v)
}

func formatNodeUpgradeCallError(ctx context.Context, failure *ApiError, target string) *ApiError {
	if failure.Code == "cancelled" && ctx.Err() == nil {
		return Err("node_upgrade_timeout")
	}
	if failure.Code != "cli_upgrade_unsupported" {
		return failure
	}
	out := *failure
	out.Details = maps.Clone(failure.Details)
	if out.Details == nil {
		out.Details = map[string]any{}
	}
	out.Details["manual_command"] = NodeManualUpgradeCommand(target, detailString(failure.Details, "state_dir"))
	return &out
}
