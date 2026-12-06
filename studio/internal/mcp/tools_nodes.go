package mcp

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

func nodeTools() []Tool {
	return []Tool{
		{
			Meta: ToolMeta{
				Name:        "nodes_list",
				Description: "List all paired remote nodes with live status, services, jobs, downloads, and tunnels, or inspect one node by node_id.",
				InputSchema: objSchema(map[string]any{
					"node_id": strProp("Optional remote node ID to fetch a single NodeSnapshot."),
				}),
				Annotations: readOnlyAnnotations("List Remote Nodes", false),
			},
			Handler: handleNodesList,
		},
		{
			Meta: ToolMeta{
				Name:        "nodes_probe",
				Description: "Actively probe one remote node or all paired remote nodes for online status and latency.",
				InputSchema: objSchema(map[string]any{
					"node_id": strProp("Optional remote node ID; omit to probe all nodes."),
				}),
				Annotations: readOnlyAnnotations("Probe Remote Nodes", true),
			},
			Handler: handleNodesProbe,
		},
		{
			Meta: ToolMeta{
				Name:        "node_manage",
				Description: "Rename a remote node, upgrade its InferYard CLI, or inspect/update its workspace and model root directories.",
				InputSchema: objSchema(map[string]any{
					"node_id":      strProp("Remote node ID."),
					"action":       enumProp("Management action.", "rename", "upgrade_cli", "get_roots", "add_model_root", "remove_model_root", "set_workspace"),
					"display_name": strProp("New display name (for action='rename')."),
					"dir_path":     strProp("Directory path on the remote node (for add_model_root, remove_model_root, set_workspace)."),
				}, "node_id", "action"),
				Annotations: writeAnnotations("Manage Remote Node", false, false),
			},
			Handler: handleNodeManage,
		},
		{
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
		},
		{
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
		},
		{
			Meta: ToolMeta{
				Name:        "node_ssh_connect",
				Description: "Parse an SSH command, connect a remote node over SSH (password only via password_env), inspect pending SSH host key requests, or decide a host key with explicit option ('trust_once', 'trust_and_save', 'reject').",
				InputSchema: objSchema(map[string]any{
					"action":          enumProp("SSH action.", "parse", "connect", "pending_hostkeys", "decide_hostkey"),
					"command":         strProp("SSH command string (for parse/connect)."),
					"display_name":    strProp("Optional display name (for connect)."),
					"password_env":    strProp("Optional environment variable name holding SSH password (never pass raw passwords)."),
					"cli_version":     strProp("Optional CLI version (for connect)."),
					"download_source": strProp("Optional download source (for connect)."),
					"download_proxy":  strProp("Optional download proxy (for connect)."),
					"request_id":      strProp("Pending host key request_id (for decide_hostkey)."),
					"option":          enumProp("Explicit host key decision (for decide_hostkey).", "trust_once", "trust_and_save", "reject"),
				}, "action"),
				Annotations: writeAnnotations("SSH Remote Node", false, true),
			},
			Handler: handleNodeSSHConnect,
		},
		{
			Meta: ToolMeta{
				Name:        "tunnels_list",
				Description: "List active local port-mapping tunnels to remote node services.",
				InputSchema: objSchema(nil),
				Annotations: readOnlyAnnotations("List Local Tunnels", false),
			},
			Handler: func(_ context.Context, svc *core.Service, _ json.RawMessage) (any, error) {
				return map[string]any{"tunnels": svc.Tunnels()}, nil
			},
		},
		{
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
		},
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
		snap, apiE := svc.Node(args.NodeID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return snap, nil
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
		res, apiE := svc.ProbeNode(ctx, args.NodeID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return res, nil
	}
	results, apiE := svc.ProbeAllNodes(ctx)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return map[string]any{"results": results}, nil
}

func handleNodeManage(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID      string `json:"node_id"`
		Action      string `json:"action"`
		DisplayName string `json:"display_name"`
		DirPath     string `json:"dir_path"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.NodeID, "node_id"); err != nil {
		return nil, err
	}
	switch args.Action {
	case "rename":
		if err := requireNonEmpty(args.DisplayName, "display_name"); err != nil {
			return nil, err
		}
		rec, apiE := svc.RenameNode(args.NodeID, args.DisplayName)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return rec, nil
	case "upgrade_cli":
		rec, apiE := svc.UpgradeNode(ctx, args.NodeID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return rec, nil
	case "get_roots":
		roots, apiE := svc.GetNodeModelRoots(ctx, args.NodeID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return roots, nil
	case "add_model_root":
		if err := requireNonEmpty(args.DirPath, "dir_path"); err != nil {
			return nil, err
		}
		roots, apiE := svc.AddNodeModelRoot(ctx, args.NodeID, args.DirPath)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return roots, nil
	case "remove_model_root":
		if err := requireNonEmpty(args.DirPath, "dir_path"); err != nil {
			return nil, err
		}
		roots, apiE := svc.RemoveNodeModelRoot(ctx, args.NodeID, args.DirPath)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return roots, nil
	case "set_workspace":
		if err := requireNonEmpty(args.DirPath, "dir_path"); err != nil {
			return nil, err
		}
		roots, apiE := svc.SetNodeWorkspace(ctx, args.NodeID, args.DirPath)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return roots, nil
	default:
		return nil, newToolError("invalid_request", "unsupported node_manage action")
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
		session, apiE := svc.StartNodePairing(ctx, opts)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return session, nil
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
		rec, apiE := svc.DecideNodePairing(remote.PairingDecision{
			RequestID:   args.RequestID,
			Option:      opt,
			DisplayName: args.DisplayName,
		})
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return rec, nil
	default:
		return nil, newToolError("invalid_request", "action must be start, status, cancel, or decide")
	}
}

func handleNodeSSHConnect(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		Action         string `json:"action"`
		Command        string `json:"command"`
		DisplayName    string `json:"display_name"`
		PasswordEnv    string `json:"password_env"`
		CLIVersion     string `json:"cli_version"`
		DownloadSource string `json:"download_source"`
		DownloadProxy  string `json:"download_proxy"`
		RequestID      string `json:"request_id"`
		Option         string `json:"option"`
	}](raw)
	if err != nil {
		return nil, err
	}
	switch args.Action {
	case "parse":
		if err := requireNonEmpty(args.Command, "command"); err != nil {
			return nil, err
		}
		parsed, apiE := svc.ParseSSHCommand(args.Command)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return parsed, nil
	case "connect":
		if err := requireNonEmpty(args.Command, "command"); err != nil {
			return nil, err
		}
		var password string
		if envName := strings.TrimSpace(args.PasswordEnv); envName != "" {
			password = os.Getenv(envName)
		}
		rec, apiE := svc.ConnectSSHNode(ctx, remote.SSHConnectRequest{
			Command:        args.Command,
			DisplayName:    args.DisplayName,
			Password:       password,
			CLIVersion:     args.CLIVersion,
			DownloadSource: args.DownloadSource,
			DownloadProxy:  args.DownloadProxy,
		})
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return rec, nil
	case "pending_hostkeys":
		return map[string]any{"pending_requests": svc.PendingHostKeyRequests()}, nil
	case "decide_hostkey":
		if err := requireNonEmpty(args.RequestID, "request_id"); err != nil {
			return nil, err
		}
		opt := remote.HostKeyOption(args.Option)
		if opt != remote.HostKeyTrustOnce && opt != remote.HostKeyTrustAndSave && opt != remote.HostKeyReject {
			return nil, newToolError("invalid_request", "option must be trust_once, trust_and_save, or reject")
		}
		if apiE := svc.DecideHostKey(remote.HostKeyDecision{RequestID: args.RequestID, Option: opt}); apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"decided": true, "request_id": args.RequestID, "option": args.Option}, nil
	default:
		return nil, newToolError("invalid_request", "action must be parse, connect, pending_hostkeys, or decide_hostkey")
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
		info, apiE := svc.OpenNodeTunnel(ctx, remote.OpenTunnelRequest{
			NodeID:     args.NodeID,
			NodeName:   args.NodeName,
			ServiceID:  args.ServiceID,
			ModelName:  args.ModelName,
			EngineName: args.EngineName,
			RemotePort: args.RemotePort,
			LocalPort:  args.LocalPort,
		})
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return info, nil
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
