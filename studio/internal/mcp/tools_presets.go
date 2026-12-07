package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"inferyard/studio/internal/core"
)

func presetTools() []Tool {
	return []Tool{
		{
			Meta: ToolMeta{
				Name:        "service_exit_notice_dismiss",
				Description: "Dismiss an unexpected-exit service notice on this machine or a remote node.",
				InputSchema: objSchema(map[string]any{
					"node_id":   strProp("Target node ID; omit or 'local' for this machine."),
					"notice_id": strProp("Specific exit notice ID; omit on local node to dismiss all."),
				}),
				Annotations: writeAnnotations("Dismiss Exit Notice", true, false),
			},
			Handler: handleServiceExitNoticeDismiss,
		},
		{
			Meta: ToolMeta{
				Name:        "service_presets_list",
				Description: "List saved or recently used service launch presets for this machine or a remote node.",
				InputSchema: objSchema(map[string]any{
					"node_id": strProp("Target node ID; omit or 'local' for this machine."),
					"model":   strProp("Optional model name filter (use together with engine)."),
					"engine":  strProp("Optional engine name filter (use together with model)."),
				}),
				Annotations: readOnlyAnnotations("List Service Presets", false),
			},
			Handler: handleServicePresetsList,
		},
		{
			Meta: ToolMeta{
				Name:        "service_preset_manage",
				Description: "Save or delete a service launch preset for this machine or a remote node.",
				InputSchema: objSchema(map[string]any{
					"node_id":         strProp("Target node ID; omit or 'local' for this machine."),
					"action":          enumProp("Preset operation.", "save", "delete"),
					"preset":          objProp("ServicePreset object (required for action='save')."),
					"allow_overwrite": boolProp("For action='save': allow overwriting an existing preset of the same name."),
					"model":           strProp("Model name (required for action='delete')."),
					"engine":          strProp("Engine name (required for action='delete')."),
					"preset_name":     strProp("Preset name to delete (empty string deletes the default preset)."),
				}, "action"),
				Annotations: writeAnnotations("Manage Service Preset", false, false),
			},
			Handler: handleServicePresetManage,
		},
	}
}

func handleServiceExitNoticeDismiss(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID   string `json:"node_id"`
		NoticeID string `json:"notice_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	nodeID := normalizeNodeID(args.NodeID)
	if isLocalNode(nodeID) && strings.TrimSpace(args.NoticeID) == "" {
		if err := svc.DismissExitedServiceNotice(); err != nil {
			return nil, goErr("internal_error", err)
		}
		return map[string]any{"dismissed": true, "node_id": nodeID}, nil
	}
	if err := svc.DismissTargetExitedServiceNotice(nodeID, args.NoticeID); err != nil {
		return nil, goErr("internal_error", err)
	}
	return map[string]any{"dismissed": true, "node_id": nodeID, "notice_id": args.NoticeID}, nil
}

func handleServicePresetsList(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID string `json:"node_id"`
		Model  string `json:"model"`
		Engine string `json:"engine"`
	}](raw)
	if err != nil {
		return nil, err
	}
	nodeID := normalizeNodeID(args.NodeID)
	if strings.TrimSpace(args.Model) != "" && strings.TrimSpace(args.Engine) != "" {
		return map[string]any{
			"node_id": nodeID,
			"presets": svc.NodeServicePresetsFor(nodeID, args.Model, args.Engine),
		}, nil
	}
	return map[string]any{
		"node_id": nodeID,
		"presets": svc.RecentNodeServices(nodeID),
	}, nil
}

func handleServicePresetManage(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID         string              `json:"node_id"`
		Action         string              `json:"action"`
		Preset         *core.ServicePreset `json:"preset"`
		AllowOverwrite bool                `json:"allow_overwrite"`
		Model          string              `json:"model"`
		Engine         string              `json:"engine"`
		PresetName     string              `json:"preset_name"`
	}](raw)
	if err != nil {
		return nil, err
	}
	nodeID := normalizeNodeID(args.NodeID)
	switch args.Action {
	case "save":
		if args.Preset == nil {
			return nil, newToolError("invalid_request", "preset object is required")
		}
		if err := svc.SaveNodeServicePresetChecked(nodeID, *args.Preset, args.AllowOverwrite); err != nil {
			var ae *core.ApiError
			if errors.As(err, &ae) {
				return nil, apiErr(ae)
			}
			return nil, goErr("internal_error", err)
		}
		return map[string]any{"saved": true, "node_id": nodeID, "preset": args.Preset}, nil
	case "delete":
		if err := requireNonEmpty(args.Model, "model"); err != nil {
			return nil, err
		}
		if err := requireNonEmpty(args.Engine, "engine"); err != nil {
			return nil, err
		}
		if err := svc.DeleteNodeServicePreset(nodeID, args.Model, args.Engine, args.PresetName); err != nil {
			return nil, goErr("internal_error", err)
		}
		return map[string]any{"deleted": true, "node_id": nodeID, "model": args.Model, "engine": args.Engine, "preset_name": args.PresetName}, nil
	default:
		return nil, newToolError("invalid_request", "action must be save or delete")
	}
}
