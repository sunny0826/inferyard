package mcp

import (
	"context"
	"encoding/json"

	"inferyard/studio/internal/core"
)

func downloadTools() []Tool {
	return []Tool{
		{
			Meta: ToolMeta{
				Name:        "model_resolve_url",
				Description: "Resolve a Hugging Face or ModelScope model URL into pinned download metadata without downloading.",
				InputSchema: objSchema(map[string]any{
					"url":       strProp("Raw model URL or repository reference."),
					"token_env": strProp("Optional environment variable name holding an auth token (never pass raw secrets)."),
				}, "url"),
				Annotations: readOnlyAnnotations("Resolve Model URL", true),
			},
			Handler: handleModelResolveURL,
		},
		{
			Meta: ToolMeta{
				Name:        "downloads_list",
				Description: "List active and recent download/install tasks on this machine or a remote node.",
				InputSchema: objSchema(map[string]any{
					"node_id": strProp("Target node ID; omit or 'local' for this machine."),
				}),
				Annotations: readOnlyAnnotations("List Downloads", false),
			},
			Handler: handleDownloadsList,
		},
		{
			Meta: ToolMeta{
				Name:        "download_start",
				Description: "Start a model download or engine installation task locally or on a remote node.",
				InputSchema: objSchema(map[string]any{
					"node_id":          strProp("Target node ID; omit or 'local' for this machine. When remote, pass node_request."),
					"mode":             enumProp("Local install/download mode.", "model", "engine", "managed_engine", "polystrata_setup", "polystrata_model", "strata_setup", "node"),
					"source_url":       strProp("Source URL (for mode=model or mode=engine)."),
					"out_name":         strProp("Output name (for mode=model or mode=engine)."),
					"resolve":          boolProp("For mode=model: resolve URL first (default true)."),
					"token_env":        strProp("Optional environment variable name for download auth token."),
					"managed_engine":   objProp("ManagedEngineInstallRequest JSON object (for mode=managed_engine)."),
					"polystrata_setup": objProp("PolystrataSetupRequest JSON object (for mode=polystrata_setup)."),
					"polystrata_model": objProp("PolystrataModelRequest JSON object (for mode=polystrata_model)."),
					"strata_setup":     objProp("StrataSetupRequest JSON object (for mode=strata_setup)."),
					"node_request":     objProp("NodeDownloadStartRequest JSON object (for remote node downloads)."),
				}, "mode"),
				Annotations: writeAnnotations("Start Download or Install", false, true),
			},
			Handler: handleDownloadStart,
		},
		{
			Meta: ToolMeta{
				Name:        "download_control",
				Description: "Cancel or retry a download task on this machine or cancel a download task on a remote node.",
				InputSchema: objSchema(map[string]any{
					"node_id": strProp("Target node ID; omit or 'local' for this machine."),
					"action":  enumProp("Control action.", "cancel", "retry"),
					"task_id": strProp("Download task ID."),
				}, "action", "task_id"),
				Annotations: writeAnnotations("Control Download", false, false),
			},
			Handler: handleDownloadControl,
		},
	}
}

func handleModelResolveURL(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		URL      string `json:"url"`
		TokenEnv string `json:"token_env"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.URL, "url"); err != nil {
		return nil, err
	}
	resolved, apiE := svc.ResolveModelURL(ctx, args.URL, args.TokenEnv)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return resolved, nil
}

func handleDownloadsList(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID string `json:"node_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if isLocalNode(args.NodeID) {
		return map[string]any{
			"node_id":   core.LocalNodeID,
			"downloads": svc.Downloads(),
		}, nil
	}
	snap, apiE := svc.Node(args.NodeID)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return map[string]any{
		"node_id":   args.NodeID,
		"downloads": snap.Downloads,
	}, nil
}

func handleDownloadStart(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID          string                            `json:"node_id"`
		Mode            string                            `json:"mode"`
		SourceURL       string                            `json:"source_url"`
		OutName         string                            `json:"out_name"`
		Resolve         *bool                             `json:"resolve"`
		TokenEnv        string                            `json:"token_env"`
		ManagedEngine   *core.ManagedEngineInstallRequest `json:"managed_engine"`
		PolystrataSetup *core.PolystrataSetupRequest      `json:"polystrata_setup"`
		PolystrataModel *core.PolystrataModelRequest      `json:"polystrata_model"`
		StrataSetup     *core.StrataSetupRequest          `json:"strata_setup"`
		NodeRequest     *core.NodeDownloadStartRequest    `json:"node_request"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if !isLocalNode(args.NodeID) || args.Mode == "node" {
		if isLocalNode(args.NodeID) {
			return nil, newToolError("invalid_request", "node_id must specify a remote node for mode='node'")
		}
		if args.NodeRequest == nil {
			return nil, newToolError("invalid_request", "node_request is required for remote node downloads")
		}
		task, apiE := svc.StartNodeDownload(ctx, args.NodeID, *args.NodeRequest)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	}
	switch args.Mode {
	case "model":
		if err := requireNonEmpty(args.SourceURL, "source_url"); err != nil {
			return nil, err
		}
		req := core.CreateDownloadRequest{SourceUrl: args.SourceURL, OutName: args.OutName}
		var (
			task core.DownloadTask
			apiE *core.ApiError
		)
		if args.Resolve == nil || *args.Resolve {
			task, apiE = svc.CreateOrResolveModelDownload(ctx, req, args.TokenEnv)
		} else {
			task, apiE = svc.CreateModelDownload(req, args.TokenEnv)
		}
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	case "engine":
		if err := requireNonEmpty(args.SourceURL, "source_url"); err != nil {
			return nil, err
		}
		task, apiE := svc.CreateEngineDownload(args.SourceURL, args.OutName)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	case "managed_engine":
		if args.ManagedEngine == nil {
			return nil, newToolError("invalid_request", "managed_engine payload is required")
		}
		task, apiE := svc.CreateManagedEngineInstall(ctx, *args.ManagedEngine)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	case "polystrata_setup":
		if args.PolystrataSetup == nil {
			return nil, newToolError("invalid_request", "polystrata_setup payload is required")
		}
		task, apiE := svc.CreatePolystrataSetup(*args.PolystrataSetup)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	case "polystrata_model":
		if args.PolystrataModel == nil {
			return nil, newToolError("invalid_request", "polystrata_model payload is required")
		}
		task, apiE := svc.CreatePolystrataModelAcquire(*args.PolystrataModel)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	case "strata_setup":
		if args.StrataSetup == nil {
			return nil, newToolError("invalid_request", "strata_setup payload is required")
		}
		task, apiE := svc.CreateStrataSetup(*args.StrataSetup, nil)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	default:
		return nil, newToolError("invalid_request", "unsupported download mode")
	}
}

func handleDownloadControl(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID string `json:"node_id"`
		Action string `json:"action"`
		TaskID string `json:"task_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.TaskID, "task_id"); err != nil {
		return nil, err
	}
	if !isLocalNode(args.NodeID) {
		if args.Action != "cancel" {
			return nil, newToolError("invalid_request", "remote node downloads only support action='cancel'")
		}
		task, apiE := svc.CancelNodeDownload(ctx, args.NodeID, args.TaskID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	}
	switch args.Action {
	case "cancel":
		task, apiE := svc.CancelDownload(args.TaskID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	case "retry":
		task, apiE := svc.RetryDownload(args.TaskID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	default:
		return nil, newToolError("invalid_request", "action must be cancel or retry")
	}
}
