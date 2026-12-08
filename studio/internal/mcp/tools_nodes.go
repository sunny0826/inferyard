package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

func nodeTools() []Tool {
	return []Tool{
		nodeListTool(),
		nodeProbeTool(),
		nodeManageTool(),
		nodeRemoveTool(),
		nodePairingTool(),
		tunnelsListTool(),
		tunnelManageTool(),
	}
}

func nodeListTool() Tool {
	return Tool{
		Meta: ToolMeta{
			Name:        "nodes_list",
			Description: "List all paired remote nodes with live status, services, jobs, downloads, and tunnels, or inspect one node by node_id.",
			InputSchema: objSchema(map[string]any{
				"node_id": strProp("Optional remote node ID to fetch a single NodeSnapshot."),
			}),
			Annotations: readOnlyAnnotations("List Remote Nodes", false),
		},
		Handler: handleNodesList,
	}
}

func nodeProbeTool() Tool {
	return Tool{
		Meta: ToolMeta{
			Name:        "nodes_probe",
			Description: "Actively probe one remote node or all paired remote nodes for online status and latency.",
			InputSchema: objSchema(map[string]any{
				"node_id": strProp("Optional remote node ID; omit to probe all nodes."),
			}),
			Annotations: readOnlyAnnotations("Probe Remote Nodes", true),
		},
		Handler: handleNodesProbe,
	}
}

func nodeManageTool() Tool {
	return Tool{
		Meta: ToolMeta{
			Name:        "node_manage",
			Description: "Rename a remote node, upgrade its InferYard CLI, migrate its runtime to control protocol v2, or inspect/update its workspace and model root directories.",
			InputSchema: objSchema(map[string]any{
				"node_id":          strProp("Remote node ID."),
				"action":           enumProp("Management action.", "rename", "upgrade_cli", "migrate_runtime", "get_roots", "add_model_root", "remove_model_root", "set_workspace"),
				"display_name":     strProp("New display name (for action='rename')."),
				"dir_path":         strProp("Directory path on the remote node (for add_model_root, remove_model_root, set_workspace)."),
				"target_version":   strProp("Optional target runtime version (for action='migrate_runtime'; defaults to Hub version)."),
				"migration_id":     strProp("Optional migration ID (for action='migrate_runtime')."),
				"proxy":            strProp("Optional download proxy URL (for action='migrate_runtime'; defaults to Studio settings)."),
				"probe_timeout_s":  intProp("Optional candidate probe timeout in seconds (for action='migrate_runtime')."),
				"enable_autostart": boolProp("When true, ensure autostart is enabled on the migrated runtime (for action='migrate_runtime')."),
			}, "node_id", "action"),
			Annotations: writeAnnotations("Manage Remote Node", false, false),
		},
		Handler: handleNodeManage,
	}
}

func nodeRemoveTool() Tool {
	return Tool{
		Meta: ToolMeta{
			Name:        "node_remove",
			Description: "Unpair and remove a remote node from Studio. Destructive: requires confirm=true.",
			InputSchema: objSchema(map[string]any{
				"node_id":              strProp("Remote node ID to remove."),
				"clean_cached_reports": boolProp("When true, also remove locally cached reports imported from this node."),
				"confirm":              boolProp("Must be true to remove the node."),
			}, "node_id", "confirm"),
			Annotations: destructiveAnnotations("Remove Remote Node", false),
		},
		Handler: handleNodeRemove,
	}
}

func nodePairingTool() Tool {
	return Tool{
		Meta: ToolMeta{
			Name:        "node_pairing",
			Description: "Manage zero-IP remote node pairing sessions: start a session, inspect active session and pending requests, cancel, or decide with explicit option ('approve_pair' or 'reject_pair').",
			InputSchema: objSchema(map[string]any{
				"action":          enumProp("Pairing action.", "start", "status", "cancel", "decide"),
				"ttl_seconds":     intProp("For action='start': optional pairing TTL in seconds."),
				"cli_version":     strProp("For action='start': optional target CLI version."),
				"download_source": strProp("For action='start': optional download source."),
				"download_proxy":  strProp("For action='start': optional download proxy URL."),
				"code":            strProp("For action='cancel': pairing code to cancel."),
				"request_id":      strProp("For action='decide': pending pairing request_id."),
				"option":          enumProp("For action='decide': explicit pairing decision.", "approve_pair", "reject_pair"),
				"display_name":    strProp("For action='decide': optional custom node display name."),
			}, "action"),
			Annotations: writeAnnotations("Manage Node Pairing", false, true),
		},
		Handler: handleNodePairing,
	}
}

func tunnelsListTool() Tool {
	return Tool{
		Meta: ToolMeta{
			Name:        "tunnels_list",
			Description: "List active local port-mapping tunnels to remote node services.",
			InputSchema: objSchema(nil),
			Annotations: readOnlyAnnotations("List Local Tunnels", false),
		},
		Handler: func(_ context.Context, svc *core.Service, _ json.RawMessage) (any, error) {
			return map[string]any{"tunnels": svc.Tunnels()}, nil
		},
	}
}

func tunnelManageTool() Tool {
	return Tool{
		Meta: ToolMeta{
			Name:        "tunnel_manage",
			Description: "Open or close a local loopback port-mapping tunnel to a remote node service.",
			InputSchema: objSchema(map[string]any{
				"action":      enumProp("Tunnel action.", "open", "close"),
				"tunnel_id":   strProp("Tunnel ID (required for action='close')."),
				"node_id":     strProp("Remote node ID (required for action='open')."),
				"node_name":   strProp("Optional display node name."),
				"service_id":  strProp("Remote service ID (required for action='open')."),
				"model_name":  strProp("Optional model name label."),
				"engine_name": strProp("Optional engine name label."),
				"remote_port": intProp("Remote service port (required for action='open')."),
				"local_port":  intProp("Optional preferred local port (0 for auto)."),
			}, "action"),
			Annotations: writeAnnotations("Manage Local Tunnel", false, false),
		},
		Handler: handleTunnelManage,
	}
}

func handleNodesList(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID string `json:"node_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.NodeID) != "" {
		return fetchRemoteNode(svc, args.NodeID)
	}
	return map[string]any{"nodes": svc.Nodes()}, nil
}

func handleNodesProbe(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID string `json:"node_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.NodeID) != "" {
		return apiResult(svc.ProbeNode(ctx, args.NodeID))
	}
	return apiEnvelope("results", func() ([]core.NodeProbeResult, *core.ApiError) {
		return svc.ProbeAllNodes(ctx)
	})
}

type nodeManageArgs struct {
	NodeID              string `json:"node_id"`
	Action              string `json:"action"`
	DisplayName         string `json:"display_name"`
	DirPath             string `json:"dir_path"`
	TargetVersion       string `json:"target_version"`
	MigrationID         string `json:"migration_id"`
	Proxy               string `json:"proxy"`
	ProbeTimeoutSeconds int    `json:"probe_timeout_s"`
	EnableAutostart     bool   `json:"enable_autostart"`
}

func handleNodeManage(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[nodeManageArgs](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.NodeID, "node_id"); err != nil {
		return nil, err
	}
	switch args.Action {
	case "rename":
		return handleNodeRename(svc, args.NodeID, args.DisplayName)
	case "upgrade_cli":
		return apiResult(svc.UpgradeNode(ctx, args.NodeID))
	case "migrate_runtime":
		return handleNodeMigrateRuntime(ctx, svc, args)
	case "get_roots":
		return apiResult(svc.GetNodeModelRoots(ctx, args.NodeID))
	case "add_model_root", "remove_model_root", "set_workspace":
		return handleNodePathAction(ctx, svc, args.NodeID, args.Action, args.DirPath)
	default:
		return nil, newToolError("invalid_request", "unsupported node_manage action")
	}
}

func handleNodeRename(svc *core.Service, nodeID, displayName string) (any, error) {
	if err := requireNonEmpty(displayName, "display_name"); err != nil {
		return nil, err
	}
	return apiResult(svc.RenameNode(nodeID, displayName))
}

func handleNodeMigrateRuntime(ctx context.Context, svc *core.Service, args nodeManageArgs) (any, error) {
	proxy := strings.TrimSpace(args.Proxy)
	if proxy == "" && svc != nil {
		if p := svc.Settings().Effective.DownloadProxy; p != nil {
			proxy = strings.TrimSpace(*p)
		}
	}
	req := core.NodeRuntimeMigrationRequest{
		TargetVersion:   args.TargetVersion,
		MigrationID:     args.MigrationID,
		Proxy:           proxy,
		EnableAutostart: args.EnableAutostart,
	}
	if args.ProbeTimeoutSeconds > 0 {
		req.ProbeTimeout = time.Duration(args.ProbeTimeoutSeconds) * time.Second
	}
	return apiResult(svc.MigrateNodeRuntime(ctx, args.NodeID, req))
}

func handleNodePathAction(ctx context.Context, svc *core.Service, nodeID, action, dirPath string) (any, error) {
	if err := requireNonEmpty(dirPath, "dir_path"); err != nil {
		return nil, err
	}
	switch action {
	case "add_model_root":
		return apiResult(svc.AddNodeModelRoot(ctx, nodeID, dirPath))
	case "remove_model_root":
		return apiResult(svc.RemoveNodeModelRoot(ctx, nodeID, dirPath))
	default:
		return apiResult(svc.SetNodeWorkspace(ctx, nodeID, dirPath))
	}
}

func handleNodeRemove(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID             string `json:"node_id"`
		CleanCachedReports bool   `json:"clean_cached_reports"`
		Confirm            bool   `json:"confirm"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireConfirm(args.Confirm, "node_remove"); err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.NodeID, "node_id"); err != nil {
		return nil, err
	}
	if apiE := svc.RemoveNodeWithOptions(args.NodeID, core.NodeRemoveOptions{CleanCachedReports: args.CleanCachedReports}); apiE != nil {
		return nil, apiErr(apiE)
	}
	return map[string]any{"removed": true, "node_id": args.NodeID}, nil
}

func handleNodePairing(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		Action         string `json:"action"`
		TTLSeconds     int    `json:"ttl_seconds"`
		CLIVersion     string `json:"cli_version"`
		DownloadSource string `json:"download_source"`
		DownloadProxy  string `json:"download_proxy"`
		Code           string `json:"code"`
		RequestID      string `json:"request_id"`
		Option         string `json:"option"`
		DisplayName    string `json:"display_name"`
	}](raw)
	if err != nil {
		return nil, err
	}
	switch args.Action {
	case "start":
		opts := remote.PairingSessionOptions{
			CLIVersion:     args.CLIVersion,
			DownloadSource: args.DownloadSource,
			DownloadProxy:  args.DownloadProxy,
		}
		if args.TTLSeconds > 0 {
			opts.TTL = time.Duration(args.TTLSeconds) * time.Second
		}
		return apiResult(svc.StartNodePairing(ctx, opts))
	case "status":
		session, active := svc.ActiveNodePairing()
		out := map[string]any{
			"active":           active,
			"pending_requests": svc.PendingPairingRequests(),
		}
		if active {
			out["session"] = session
		}
		return out, nil
	case "cancel":
		if err := requireNonEmpty(args.Code, "code"); err != nil {
			return nil, err
		}
		if apiE := svc.CancelNodePairing(args.Code); apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"cancelled": true, "code": args.Code}, nil
	case "decide":
		if err := requireNonEmpty(args.RequestID, "request_id"); err != nil {
			return nil, err
		}
		opt := remote.PairingOption(args.Option)
		if opt != remote.PairingApprove && opt != remote.PairingReject {
			return nil, newToolError("invalid_request", "option must be approve_pair or reject_pair")
		}
		return apiResult(svc.DecideNodePairing(remote.PairingDecision{
			RequestID:   args.RequestID,
			Option:      opt,
			DisplayName: args.DisplayName,
		}))
	default:
		return nil, newToolError("invalid_request", "action must be start, status, cancel, or decide")
	}
}

func handleTunnelManage(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		Action     string `json:"action"`
		TunnelID   string `json:"tunnel_id"`
		NodeID     string `json:"node_id"`
		NodeName   string `json:"node_name"`
		ServiceID  string `json:"service_id"`
		ModelName  string `json:"model_name"`
		EngineName string `json:"engine_name"`
		RemotePort int    `json:"remote_port"`
		LocalPort  int    `json:"local_port"`
	}](raw)
	if err != nil {
		return nil, err
	}
	switch args.Action {
	case "open":
		if err := requireNonEmpty(args.NodeID, "node_id"); err != nil {
			return nil, err
		}
		if err := requireNonEmpty(args.ServiceID, "service_id"); err != nil {
			return nil, err
		}
		if args.RemotePort <= 0 {
			return nil, newToolError("invalid_request", "remote_port must be positive")
		}
		return apiResult(svc.OpenNodeTunnel(ctx, remote.OpenTunnelRequest{
			NodeID:     args.NodeID,
			NodeName:   args.NodeName,
			ServiceID:  args.ServiceID,
			ModelName:  args.ModelName,
			EngineName: args.EngineName,
			RemotePort: args.RemotePort,
			LocalPort:  args.LocalPort,
		}))
	case "close":
		if err := requireNonEmpty(args.TunnelID, "tunnel_id"); err != nil {
			return nil, err
		}
		if apiE := svc.CloseNodeTunnel(args.TunnelID); apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"closed": true, "tunnel_id": args.TunnelID}, nil
	default:
		return nil, newToolError("invalid_request", "action must be open or close")
	}
}
