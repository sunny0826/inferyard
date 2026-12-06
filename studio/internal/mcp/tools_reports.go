package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"inferyard/studio/internal/core"
)

func reportTools() []Tool {
	return []Tool{
		{
			Meta: ToolMeta{
				Name:        "reports_list",
				Description: "List all local and imported remote benchmark reports.",
				InputSchema: objSchema(map[string]any{
					"local_only": boolProp("When true, list only local reports along with reports_root."),
				}),
				Annotations: readOnlyAnnotations("List Reports", false),
			},
			Handler: handleReportsList,
		},
		{
			Meta: ToolMeta{
				Name:        "report_get",
				Description: "Read a full studio.json report index by report_ref (local) or by node_id + remote_report_id (imported remote).",
				InputSchema: objSchema(map[string]any{
					"report_ref":       strProp("Local report reference/ID/path from reports_list."),
					"node_id":          strProp("Remote node ID (paired with remote_report_id)."),
					"remote_report_id": strProp("Remote report ID (paired with node_id)."),
				}),
				Annotations: readOnlyAnnotations("Get Report Detail", false),
			},
			Handler: handleReportGet,
		},
		{
			Meta: ToolMeta{
				Name:        "report_create",
				Description: "Generate a studio.json report from one or more local benchmark run paths.",
				InputSchema: objSchema(map[string]any{
					"run_paths": strArrayProp("Run directory paths to aggregate into a report."),
				}, "run_paths"),
				Annotations: writeAnnotations("Create Report", false, false),
			},
			Handler: handleReportCreate,
		},
		{
			Meta: ToolMeta{
				Name:        "report_compare",
				Description: "Compare two local or remote reports side-by-side by report_ref.",
				InputSchema: objSchema(map[string]any{
					"left_ref":  strProp("First report_ref from reports_list."),
					"right_ref": strProp("Second report_ref from reports_list."),
				}, "left_ref", "right_ref"),
				Annotations: readOnlyAnnotations("Compare Reports", false),
			},
			Handler: handleReportCompare,
		},
		{
			Meta: ToolMeta{
				Name:        "report_remote_action",
				Description: "Sync a report from a remote node, or resume/rerun the remote benchmark runs referenced by a remote report.",
				InputSchema: objSchema(map[string]any{
					"action":           enumProp("Remote report action.", "sync", "resume", "rerun"),
					"node_id":          strProp("Remote node ID."),
					"remote_report_id": strProp("Remote report ID."),
				}, "action", "node_id", "remote_report_id"),
				Annotations: writeAnnotations("Remote Report Action", false, false),
			},
			Handler: handleReportRemoteAction,
		},
	}
}

func handleReportsList(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		LocalOnly bool `json:"local_only"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if args.LocalOnly {
		root, reports, apiE := svc.Reports()
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{
			"reports_root": root,
			"reports":      reports,
		}, nil
	}
	reports, apiE := svc.AllReports()
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return map[string]any{"reports": reports}, nil
}

func handleReportGet(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		ReportRef      string `json:"report_ref"`
		NodeID         string `json:"node_id"`
		RemoteReportID string `json:"remote_report_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.NodeID) != "" && !isLocalNode(args.NodeID) && strings.TrimSpace(args.RemoteReportID) != "" {
		report, apiE := svc.RemoteReportIndex(args.NodeID, args.RemoteReportID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		meta, _ := svc.RemoteReportMetadata(args.NodeID, args.RemoteReportID)
		return map[string]any{
			"node_id":          args.NodeID,
			"remote_report_id": args.RemoteReportID,
			"metadata":         meta,
			"report":           report,
		}, nil
	}
	if err := requireNonEmpty(args.ReportRef, "report_ref"); err != nil {
		return nil, err
	}
	report, apiE := svc.ReportIndex(args.ReportRef)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return map[string]any{
		"report_ref":  args.ReportRef,
		"exclusivity": svc.ReportExclusivity(args.ReportRef),
		"report":      report,
	}, nil
}

func handleReportCreate(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[core.CreateReportRequest](raw)
	if err != nil {
		return nil, err
	}
	if len(args.RunPaths) == 0 {
		return nil, newToolError("invalid_request", "run_paths must contain at least one path")
	}
	summary, apiE := svc.CreateReport(args)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return summary, nil
}

func handleReportCompare(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		LeftRef  string `json:"left_ref"`
		RightRef string `json:"right_ref"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.LeftRef, "left_ref"); err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.RightRef, "right_ref"); err != nil {
		return nil, err
	}
	cmp, apiE := svc.CompareReports(args.LeftRef, args.RightRef)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return cmp, nil
}

func handleReportRemoteAction(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		Action         string `json:"action"`
		NodeID         string `json:"node_id"`
		RemoteReportID string `json:"remote_report_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.NodeID, "node_id"); err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.RemoteReportID, "remote_report_id"); err != nil {
		return nil, err
	}
	switch args.Action {
	case "sync":
		summary, apiE := svc.SyncNodeReport(ctx, args.NodeID, args.RemoteReportID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return summary, nil
	case "resume":
		tasks, apiE := svc.ResumeRemoteReport(ctx, args.NodeID, args.RemoteReportID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"node_id": args.NodeID, "tasks": tasks}, nil
	case "rerun":
		tasks, apiE := svc.RerunRemoteReport(ctx, args.NodeID, args.RemoteReportID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"node_id": args.NodeID, "tasks": tasks}, nil
	default:
		return nil, newToolError("invalid_request", "action must be sync, resume, or rerun")
	}
}
