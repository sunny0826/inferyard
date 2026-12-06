package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"inferyard/studio/internal/core"
)

func benchmarkTools() []Tool {
	return []Tool{
		{
			Meta: ToolMeta{
				Name:        "runs_list",
				Description: "List active/queued benchmark runs (local or remote), plus optional local run history and workspace progress.",
				InputSchema: objSchema(map[string]any{
					"node_id":          strProp("Target node ID; omit or 'local' for this machine."),
					"include_history":  boolProp("Local only: include scanned run history batches and standalone runs."),
					"include_progress": boolProp("Local only: include CLI workspace progress check."),
				}),
				Annotations: readOnlyAnnotations("List Benchmark Runs", false),
			},
			Handler: handleRunsList,
		},
		{
			Meta: ToolMeta{
				Name:        "run_detail",
				Description: "Get live task status, case progress, and resource telemetry samples for a local or remote benchmark task.",
				InputSchema: objSchema(map[string]any{
					"node_id": strProp("Target node ID; omit or 'local' for this machine."),
					"task_id": strProp("Run task ID."),
				}, "task_id"),
				Annotations: readOnlyAnnotations("Get Run Detail", false),
			},
			Handler: handleRunDetail,
		},
		{
			Meta: ToolMeta{
				Name:        "benchmark_start",
				Description: "Start benchmark runs on this machine or a remote node, either by (model_name + engine_name + bundles) or by explicit config_paths.",
				InputSchema: objSchema(map[string]any{
					"node_id":             strProp("Target node ID; omit or 'local' for this machine."),
					"model_name":          strProp("Model name for candidate benchmark mode."),
					"engine_name":         strProp("Engine name for candidate benchmark mode."),
					"bundles":             strArrayProp("Benchmark bundle names (e.g. ['zh-core', 'zh-svg-pelican'])."),
					"context_size":        intProp("Optional context window override (remote candidate mode)."),
					"reasoning_mode":      enumProp("Optional reasoning/thinking mode.", "off", "on"),
					"service_id":          strProp("Optional running service ID to reuse for benchmarking."),
					"endpoint":            strProp("Local only: explicit endpoint URL to reuse."),
					"service_pid":         intProp("Local only: explicit service PID paired with endpoint."),
					"config_paths":        strArrayProp("Explicit candidate config paths (alternative to model_name/engine_name)."),
					"allow_single_bundle": boolProp("Allow starting a single bundle without the full default suite."),
					"initial_exclusivity": strProp("Optional exclusivity marker."),
				}),
				Annotations: writeAnnotations("Start Benchmark", false, false),
			},
			Handler: handleBenchmarkStart,
		},
		{
			Meta: ToolMeta{
				Name:        "benchmark_control",
				Description: "Cancel, resume, or rerun a benchmark task on this machine or a remote node.",
				InputSchema: objSchema(map[string]any{
					"node_id":             strProp("Target node ID; omit or 'local' for this machine."),
					"action":              enumProp("Control action.", "cancel", "resume", "rerun"),
					"task_id":             strProp("Task/job ID (for action='cancel')."),
					"from_run":            strProp("Run path or run ID to resume (for action='resume')."),
					"endpoint_url":        strProp("Optional endpoint URL override for resume."),
					"server_pid":          intProp("Optional server PID override for resume."),
					"config_paths":        strArrayProp("Config paths for remote action='rerun'."),
					"allow_single_bundle": boolProp("Allow single bundle for remote rerun."),
				}, "action"),
				Annotations: writeAnnotations("Control Benchmark", false, false),
			},
			Handler: handleBenchmarkControl,
		},
		{
			Meta: ToolMeta{
				Name:        "context_speed_start",
				Description: "Start a Long-Context Speed benchmark (e.g. 64K / 128K / 256K) on this machine or a remote node.",
				InputSchema: objSchema(map[string]any{
					"node_id": strProp("Target node ID; omit or 'local' for this machine."),
					"model":   strProp("Model name."),
					"engine":  strProp("Engine name."),
					"context": intProp("Target context length (e.g. 65536, 131072, 262144)."),
				}, "model", "engine", "context"),
				Annotations: writeAnnotations("Start Context Speed Benchmark", false, false),
			},
			Handler: handleContextSpeedStart,
		},
		{
			Meta: ToolMeta{
				Name:        "context_speed_get",
				Description: "Read a specific Context Speed benchmark result by task_id (local or remote), or list local Context Speed history when task_id is omitted.",
				InputSchema: objSchema(map[string]any{
					"node_id": strProp("Target node ID; omit or 'local' for this machine."),
					"task_id": strProp("Context Speed task ID; omit on local node to list history."),
				}),
				Annotations: readOnlyAnnotations("Get Context Speed Result", false),
			},
			Handler: handleContextSpeedGet,
		},
	}
}

func handleRunsList(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID          string `json:"node_id"`
		IncludeHistory  bool   `json:"include_history"`
		IncludeProgress bool   `json:"include_progress"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if !isLocalNode(args.NodeID) {
		snap, apiE := svc.Node(args.NodeID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{
			"node_id": args.NodeID,
			"online":  snap.Online,
			"jobs":    snap.Jobs,
		}, nil
	}
	out := map[string]any{
		"node_id": core.LocalNodeID,
		"tasks":   svc.RunTasks(),
	}
	if args.IncludeHistory {
		hist, apiE := svc.History()
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		out["history"] = hist
	}
	if args.IncludeProgress {
		prog, apiE := svc.Progress(ctx)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		out["progress"] = prog
	}
	return out, nil
}

func handleRunDetail(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID string `json:"node_id"`
		TaskID string `json:"task_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.TaskID, "task_id"); err != nil {
		return nil, err
	}
	if isLocalNode(args.NodeID) {
		detail, apiE := svc.RunDetail(args.TaskID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return detail, nil
	}
	detail, apiE := svc.NodeRunDetail(args.NodeID, args.TaskID)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return detail, nil
}

func handleBenchmarkStart(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID             string   `json:"node_id"`
		ModelName          string   `json:"model_name"`
		EngineName         string   `json:"engine_name"`
		Bundles            []string `json:"bundles"`
		ContextSize        int64    `json:"context_size"`
		ReasoningMode      string   `json:"reasoning_mode"`
		ServiceID          string   `json:"service_id"`
		Endpoint           string   `json:"endpoint"`
		ServicePID         int64    `json:"service_pid"`
		ConfigPaths        []string `json:"config_paths"`
		AllowSingleBundle  *bool    `json:"allow_single_bundle"`
		InitialExclusivity string   `json:"initial_exclusivity"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if len(args.ConfigPaths) > 0 {
		req := core.StartRunsRequest{
			ConfigPaths:        args.ConfigPaths,
			AllowSingleBundle:  args.AllowSingleBundle,
			InitialExclusivity: args.InitialExclusivity,
		}
		if isLocalNode(args.NodeID) {
			tasks, apiE := svc.StartRuns(req)
			if apiE != nil {
				return nil, apiErr(apiE)
			}
			return map[string]any{"node_id": core.LocalNodeID, "tasks": tasks}, nil
		}
		tasks, apiE := svc.StartNodeBenchmark(ctx, args.NodeID, req)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"node_id": args.NodeID, "tasks": tasks}, nil
	}
	if err := requireNonEmpty(args.ModelName, "model_name"); err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.EngineName, "engine_name"); err != nil {
		return nil, err
	}
	if !isLocalNode(args.NodeID) {
		task, apiE := svc.StartNodeCandidateBenchmark(ctx, args.NodeID, core.RemoteCandidateBenchmarkRequest{
			ModelName:          args.ModelName,
			EngineName:         args.EngineName,
			Bundles:            args.Bundles,
			ContextSize:        args.ContextSize,
			ReasoningMode:      args.ReasoningMode,
			ReuseServiceID:     args.ServiceID,
			InitialExclusivity: args.InitialExclusivity,
		})
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	}
	endpoint := args.Endpoint
	pid := args.ServicePID
	var existing *core.EngineState
	if strings.TrimSpace(args.ServiceID) != "" {
		st, ok := svc.ManagedService(args.ServiceID)
		if !ok {
			return nil, newToolError("not_found", "specified service_id not found")
		}
		existing = &st
		if endpoint == "" && st.Endpoint != "" {
			endpoint = st.Endpoint
		}
		if pid == 0 && st.Pid != 0 {
			pid = st.Pid
		}
	}
	candidates, apiE := svc.PrepareLocalCandidates(ctx, core.LocalCandidateRequest{
		ModelName:     args.ModelName,
		EngineName:    args.EngineName,
		Bundles:       args.Bundles,
		ServicePID:    pid,
		Endpoint:      endpoint,
		ReasoningMode: args.ReasoningMode,
	})
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	allowSingle := args.AllowSingleBundle != nil && *args.AllowSingleBundle
	tasks, apiE := svc.StartCandidateRuns(core.CandidateRunsRequest{
		Candidates:         candidates,
		AllowSingleBundle:  allowSingle,
		ExistingService:    existing,
		InitialExclusivity: args.InitialExclusivity,
	})
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return map[string]any{"node_id": core.LocalNodeID, "tasks": tasks}, nil
}

func handleBenchmarkControl(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID            string   `json:"node_id"`
		Action            string   `json:"action"`
		TaskID            string   `json:"task_id"`
		FromRun           string   `json:"from_run"`
		EndpointURL       *string  `json:"endpoint_url"`
		ServerPID         *int64   `json:"server_pid"`
		ConfigPaths       []string `json:"config_paths"`
		AllowSingleBundle *bool    `json:"allow_single_bundle"`
	}](raw)
	if err != nil {
		return nil, err
	}
	switch args.Action {
	case "cancel":
		if err := requireNonEmpty(args.TaskID, "task_id"); err != nil {
			return nil, err
		}
		if isLocalNode(args.NodeID) {
			task, apiE := svc.CancelRun(args.TaskID)
			if apiE != nil {
				return nil, apiErr(apiE)
			}
			return task, nil
		}
		task, apiE := svc.CancelNodeBenchmark(ctx, args.NodeID, args.TaskID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	case "resume":
		if err := requireNonEmpty(args.FromRun, "from_run"); err != nil {
			return nil, err
		}
		req := core.ResumeRunRequest{
			FromRun:     args.FromRun,
			EndpointUrl: args.EndpointURL,
			ServerPid:   args.ServerPID,
		}
		if isLocalNode(args.NodeID) {
			task, apiE := svc.Resume(req)
			if apiE != nil {
				return nil, apiErr(apiE)
			}
			return task, nil
		}
		tasks, apiE := svc.ResumeNodeBenchmark(ctx, args.NodeID, req)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"node_id": args.NodeID, "tasks": tasks}, nil
	case "rerun":
		if isLocalNode(args.NodeID) {
			return nil, newToolError("invalid_request", "use benchmark_start for local reruns; action='rerun' is for remote nodes")
		}
		tasks, apiE := svc.RerunNodeBenchmark(ctx, args.NodeID, core.NodeBenchmarkStartRequest{
			ConfigPaths:       args.ConfigPaths,
			AllowSingleBundle: args.AllowSingleBundle,
		})
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"node_id": args.NodeID, "tasks": tasks}, nil
	default:
		return nil, newToolError("invalid_request", "action must be cancel, resume, or rerun")
	}
}

func handleContextSpeedStart(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID  string `json:"node_id"`
		Model   string `json:"model"`
		Engine  string `json:"engine"`
		Context int    `json:"context"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.Model, "model"); err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.Engine, "engine"); err != nil {
		return nil, err
	}
	if args.Context <= 0 {
		return nil, newToolError("invalid_request", "context must be positive")
	}
	req := core.StartContextSpeedRequest{Model: args.Model, Engine: args.Engine, Context: args.Context}
	if isLocalNode(args.NodeID) {
		task, apiE := svc.StartContextSpeed(req)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	}
	task, apiE := svc.StartNodeContextSpeed(ctx, args.NodeID, req)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return task, nil
}

func handleContextSpeedGet(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID string `json:"node_id"`
		TaskID string `json:"task_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.TaskID) == "" {
		if !isLocalNode(args.NodeID) {
			return nil, newToolError("invalid_request", "task_id is required for remote nodes")
		}
		tasks, apiE := svc.ContextSpeedHistory()
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"node_id": core.LocalNodeID, "tasks": tasks}, nil
	}
	if isLocalNode(args.NodeID) {
		res, apiE := svc.ReadContextSpeed(ctx, args.TaskID)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return res, nil
	}
	res, apiE := svc.ReadNodeContextSpeed(ctx, args.NodeID, args.TaskID)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return res, nil
}
