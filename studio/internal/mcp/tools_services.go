package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"inferyard/studio/internal/core"
)

func serviceTools() []Tool {
	return []Tool{
		{
			Meta: ToolMeta{
				Name:        "services_list",
				Description: "List managed model services, exit notices, and memory summary on this machine or a remote node. Optionally include discovered external local OpenAI-compatible services and processes.",
				InputSchema: objSchema(map[string]any{
					"node_id":           strProp("Target node ID; omit or 'local' for this machine."),
					"include_discovery": boolProp("Local only: also probe external local services and running processes."),
				}),
				Annotations: readOnlyAnnotations("List Services", false),
			},
			Handler: handleServicesList,
		},
		{
			Meta: ToolMeta{
				Name:        "service_get",
				Description: "Get detailed state for a single local managed service by service_id.",
				InputSchema: objSchema(map[string]any{
					"service_id": strProp("Managed service ID."),
				}, "service_id"),
				Annotations: readOnlyAnnotations("Get Service", false),
			},
			Handler: handleServiceGet,
		},
		{
			Meta: ToolMeta{
				Name:        "service_memory_check",
				Description: "Estimate memory/VRAM budget before starting a local standalone model service.",
				InputSchema: objSchema(map[string]any{
					"model":        strProp("Model name from assets_list."),
					"engine":       strProp("Engine name from assets_list."),
					"context_size": intProp("Requested context window size (e.g. 8192, 32768)."),
					"gpu_layers":   intProp("Optional GPU layer count."),
					"threads":      intProp("Optional CPU thread count."),
					"extra_args":   strArrayProp("Optional engine-specific extra CLI arguments."),
				}, "model", "engine", "context_size"),
				Annotations: readOnlyAnnotations("Check Service Memory Budget", false),
			},
			Handler: handleServiceMemoryCheck,
		},
		{
			Meta: ToolMeta{
				Name:        "service_start",
				Description: "Start a standalone model service on this machine or a remote node, or start the local benchmark primary engine from a candidate config path.",
				InputSchema: objSchema(map[string]any{
					"node_id":      strProp("Target node ID; omit or 'local' for this machine."),
					"candidate":    strProp("Local only: start benchmark primary engine using a candidate config path instead of standalone mode."),
					"preset_name":  strProp("Optional preset label to associate with this service."),
					"model":        strProp("Model name from assets_list (standalone mode)."),
					"engine":       strProp("Engine name from assets_list (standalone mode)."),
					"context_size": intProp("Context window size (standalone mode)."),
					"port":         intProp("Optional explicit port (0 or omit for auto allocation)."),
					"lan_access":   boolProp("Bind to 0.0.0.0 when true; default false (loopback only)."),
					"gpu_layers":   intProp("Optional GPU layers override."),
					"threads":      intProp("Optional CPU threads override."),
					"extra_args":   strArrayProp("Optional extra engine CLI arguments."),
				}),
				Annotations: writeAnnotations("Start Model Service", false, false),
			},
			Handler: handleServiceStart,
		},
		{
			Meta: ToolMeta{
				Name:        "service_stop",
				Description: "Stop a managed service (local or remote), stop/discard a local orphan service, or stop/discard the local primary benchmark engine.",
				InputSchema: objSchema(map[string]any{
					"node_id":        strProp("Target node ID; omit or 'local' for this machine."),
					"service_id":     strProp("Managed or orphan service ID (required unless primary_engine=true)."),
					"wait":           boolProp("When true, wait until the service fully exits before returning."),
					"orphan":         boolProp("Local only: stop an orphaned service record."),
					"discard_orphan": boolProp("Local only: discard an orphaned service record without killing."),
					"primary_engine": boolProp("Local only: target the legacy primary benchmark engine instead of a managed standalone service."),
				}),
				Annotations: writeAnnotations("Stop Model Service", true, false),
			},
			Handler: handleServiceStop,
		},
		{
			Meta: ToolMeta{
				Name:        "services_stop_all",
				Description: "Stop all active local services and wait for exit, respecting active benchmark and sweep guards. Destructive: requires confirm=true.",
				InputSchema: objSchema(map[string]any{
					"confirm": boolProp("Must be true to stop all running local services."),
				}, "confirm"),
				Annotations: destructiveAnnotations("Stop All Local Services", false),
			},
			Handler: handleServicesStopAll,
		},
		{
			Meta: ToolMeta{
				Name:        "service_logs",
				Description: "Read recent log lines for a local or remote managed service, or the local primary benchmark engine.",
				InputSchema: objSchema(map[string]any{
					"node_id":        strProp("Target node ID; omit or 'local' for this machine."),
					"service_id":     strProp("Service ID (required unless primary_engine=true)."),
					"primary_engine": boolProp("Local only: read the primary benchmark engine log."),
					"lines":          intProp("Maximum log lines to return (default 100, max 1000)."),
				}),
				Annotations: readOnlyAnnotations("Read Service Logs", false),
			},
			Handler: handleServiceLogs,
		},
		{
			Meta: ToolMeta{
				Name:        "service_test_endpoint",
				Description: "Send a minimal health/inference probe request to a running OpenAI-compatible endpoint and report latency and reply.",
				InputSchema: objSchema(map[string]any{
					"base_url": strProp("Service OpenAI-compatible base URL (e.g. http://127.0.0.1:48857/v1)."),
					"model":    strProp("Served model identifier."),
				}, "base_url", "model"),
				Annotations: readOnlyAnnotations("Probe Service Endpoint", true),
			},
			Handler: handleServiceTestEndpoint,
		},
	}
}

func handleServicesList(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID           string `json:"node_id"`
		IncludeDiscovery bool   `json:"include_discovery"`
	}](raw)
	if err != nil {
		return nil, err
	}
	return routeNodeResult(args.NodeID, func() (any, error) {
		services, listErr := listLocalMCPServices(svc)
		if listErr != nil {
			return nil, listErr
		}
		out := map[string]any{
			"node_id":        core.LocalNodeID,
			"services":       services,
			"primary_engine": svc.Engine(),
			"exit_notices":   svc.ExitedServiceNotices(),
			"memory_summary": svc.CurrentServiceMemorySummary(),
		}
		if args.IncludeDiscovery {
			if discovered, apiE := svc.Discover(ctx); apiE != nil {
				out["discovery_error"] = apiE
			} else {
				out["discovered"] = discovered
			}
			if procs, procErr := svc.Processes(ctx); procErr != nil {
				out["processes_error"] = procErr
			} else {
				out["processes"] = procs
			}
		}
		return out, nil
	}, func(nodeID string) (any, error) {
		snap, err := fetchRemoteNode(svc, nodeID)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"node_id":      nodeID,
			"online":       snap.Online,
			"services":     snap.Services,
			"exit_notices": snap.ExitNotices,
			"tunnels":      snap.Tunnels,
		}, nil
	})
}

func listLocalMCPServices(svc *core.Service) ([]core.EngineState, error) {
	if !svc.HasLocalOwner() {
		return svc.ManagedServices(), nil
	}
	slice, _, err := svc.ReadNodeRuntime(core.LocalNodeID)
	if err != nil {
		return nil, err
	}
	if slice.Services == nil {
		return []core.EngineState{}, nil
	}
	return slice.Services, nil
}

func handleServiceGet(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		ServiceID string `json:"service_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.ServiceID, "service_id"); err != nil {
		return nil, err
	}
	if state, ok := svc.ManagedService(args.ServiceID); ok {
		return state, nil
	}
	if svc.HasLocalOwner() {
		slice, _, readErr := svc.ReadNodeRuntime(core.LocalNodeID)
		if readErr != nil {
			return nil, readErr
		}
		targetID := strings.TrimSpace(args.ServiceID)
		for _, st := range slice.Services {
			if st.ServiceID == targetID {
				return st, nil
			}
		}
	}
	return nil, newToolError("not_found", "managed service not found")
}

func handleServiceMemoryCheck(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	req, err := decodeArgs[core.StandaloneStartRequest](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(req.Model, "model"); err != nil {
		return nil, err
	}
	if err := requireNonEmpty(req.Engine, "engine"); err != nil {
		return nil, err
	}
	return svc.CheckServiceMemoryBudgetForRequest(req), nil
}

func handleServiceStart(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID      string   `json:"node_id"`
		Candidate   string   `json:"candidate"`
		PresetName  string   `json:"preset_name"`
		Model       string   `json:"model"`
		Engine      string   `json:"engine"`
		ContextSize int64    `json:"context_size"`
		Port        int      `json:"port"`
		LANAccess   bool     `json:"lan_access"`
		GPULayers   *int     `json:"gpu_layers"`
		Threads     *int     `json:"threads"`
		ExtraArgs   []string `json:"extra_args"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Candidate) != "" {
		if err := requireLocalNode(args.NodeID, "candidate primary engine start is only supported on local node"); err != nil {
			return nil, err
		}
		return apiResult(svc.StartEngine(args.Candidate))
	}
	if err := requireNonEmpty(args.Model, "model"); err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.Engine, "engine"); err != nil {
		return nil, err
	}
	req := core.StandaloneStartRequest{
		PresetName:  args.PresetName,
		Model:       args.Model,
		Engine:      args.Engine,
		ContextSize: args.ContextSize,
		Port:        args.Port,
		LANAccess:   args.LANAccess,
		GPULayers:   args.GPULayers,
		Threads:     args.Threads,
		ExtraArgs:   args.ExtraArgs,
	}
	return apiResult(svc.StartTargetService(ctx, normalizeNodeID(args.NodeID), req))
}

func stopLocalOwnedMCPService(ctx context.Context, svc *core.Service, nodeID, serviceID string, wait bool) (any, bool, error) {
	if !isLocalNode(nodeID) || !svc.HasLocalOwner() {
		return nil, false, nil
	}
	if _, ok := svc.ManagedService(serviceID); ok {
		return nil, false, nil
	}
	rec, apiE := svc.StopLocalOwnedService(ctx, serviceID)
	if apiE != nil {
		return nil, true, apiErr(apiE)
	}
	if wait {
		return map[string]any{"stopped": true, "node_id": nodeID, "service_id": serviceID, "state": rec.State}, true, nil
	}
	return rec, true, nil
}

func handleServiceStop(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID        string `json:"node_id"`
		ServiceID     string `json:"service_id"`
		Wait          bool   `json:"wait"`
		Orphan        bool   `json:"orphan"`
		DiscardOrphan bool   `json:"discard_orphan"`
		PrimaryEngine bool   `json:"primary_engine"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if args.PrimaryEngine {
		return handlePrimaryEngineStop(svc, args.NodeID, args.Orphan, args.DiscardOrphan)
	}
	if err := requireNonEmpty(args.ServiceID, "service_id"); err != nil {
		return nil, err
	}
	nodeID := normalizeNodeID(args.NodeID)
	if isLocalNode(nodeID) {
		if args.DiscardOrphan {
			return apiResult(svc.DiscardOrphanService(args.ServiceID))
		}
		if args.Orphan {
			return apiResult(svc.StopOrphanService(args.ServiceID))
		}
	}
	if res, handled, stopErr := stopLocalOwnedMCPService(ctx, svc, nodeID, args.ServiceID, args.Wait); handled {
		return res, stopErr
	}
	if args.Wait {
		if apiE := svc.StopTargetServiceAndWait(ctx, nodeID, args.ServiceID); apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"stopped": true, "node_id": nodeID, "service_id": args.ServiceID}, nil
	}
	return apiResult(svc.StopTargetService(ctx, nodeID, args.ServiceID))
}

func handlePrimaryEngineStop(svc *core.Service, nodeID string, orphan, discardOrphan bool) (any, error) {
	if err := requireLocalNode(nodeID, "primary_engine stop is only supported on local node"); err != nil {
		return nil, err
	}
	switch {
	case discardOrphan:
		return apiResult(svc.DiscardOrphanRecord())
	case orphan:
		return apiResult(svc.StopOrphanEngine())
	default:
		return apiResult(svc.StopEngine())
	}
}

func handleServicesStopAll(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		Confirm bool `json:"confirm"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireConfirm(args.Confirm, "services_stop_all"); err != nil {
		return nil, err
	}
	if apiE := svc.StopActiveServicesAndWait(ctx); apiE != nil {
		return nil, apiErr(apiE)
	}
	if svc.HasLocalOwner() {
		if apiE := svc.StopAllLocalOwnedServices(ctx); apiE != nil {
			return nil, apiErr(apiE)
		}
	}
	return map[string]any{"stopped": true}, nil
}

func handleServiceLogs(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID        string `json:"node_id"`
		ServiceID     string `json:"service_id"`
		PrimaryEngine bool   `json:"primary_engine"`
		Lines         int    `json:"lines"`
	}](raw)
	if err != nil {
		return nil, err
	}
	lines := args.Lines
	if lines <= 0 {
		lines = 100
	}
	if lines > 1000 {
		lines = 1000
	}
	if args.PrimaryEngine {
		if err := requireLocalNode(args.NodeID, "primary_engine logs are only supported on local node"); err != nil {
			return nil, err
		}
		eng := svc.Engine()
		if strings.TrimSpace(eng.LogPath) == "" {
			return nil, newToolError("not_found", "no primary engine log available")
		}
		text, readErr := svc.EngineLogTail(eng.LogPath, lines)
		if readErr != nil {
			return nil, goErr("io_error", readErr)
		}
		return map[string]any{"node_id": core.LocalNodeID, "primary_engine": true, "logs": text}, nil
	}
	if err := requireNonEmpty(args.ServiceID, "service_id"); err != nil {
		return nil, err
	}
	nodeID := normalizeNodeID(args.NodeID)
	text, apiE := svc.TargetServiceLogs(ctx, nodeID, args.ServiceID, lines)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return map[string]any{"node_id": nodeID, "service_id": args.ServiceID, "logs": text}, nil
}

func handleServiceTestEndpoint(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		BaseURL string `json:"base_url"`
		Model   string `json:"model"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.BaseURL, "base_url"); err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.Model, "model"); err != nil {
		return nil, err
	}
	return svc.TestServiceEndpoint(ctx, args.BaseURL, args.Model), nil
}
