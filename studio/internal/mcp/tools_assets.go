package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"inferyard/studio/internal/core"
)

func assetTools() []Tool {
	return []Tool{
		{
			Meta: ToolMeta{
				Name:        "assets_list",
				Description: "List installed models, engines, model roots, and disk space for this machine or a remote node. Pass refresh=true to rescan assets.",
				InputSchema: objSchema(map[string]any{
					"node_id": strProp("Target node ID; omit or 'local' for this machine."),
					"refresh": boolProp("When true, trigger an asset rescan before returning."),
				}),
				Annotations: readOnlyAnnotations("List Assets", false),
			},
			Handler: handleAssetsList,
		},
		{
			Meta: ToolMeta{
				Name:        "model_evidence",
				Description: "Get benchmark-backed model speed evidence across engines, or the best measured speed for a specific model and engine.",
				InputSchema: objSchema(map[string]any{
					"model":  strProp("Optional model name for best-speed lookup."),
					"engine": strProp("Optional engine name (used together with model)."),
				}),
				Annotations: readOnlyAnnotations("Model Benchmark Evidence", false),
			},
			Handler: handleModelEvidence,
		},
		{
			Meta: ToolMeta{
				Name:        "engines_detect",
				Description: "Detect local unregistered engine binaries and inspect current engine eligibility checks. Pass verify=true to trigger engine re-verification.",
				InputSchema: objSchema(map[string]any{
					"detect": boolProp("When true (default), run local engine detection."),
					"verify": boolProp("When true, trigger VerifyEngines asynchronously."),
				}),
				Annotations: readOnlyAnnotations("Detect & Check Engines", false),
			},
			Handler: handleEnginesDetect,
		},
		{
			Meta: ToolMeta{
				Name:        "engines_catalog",
				Description: "List downloadable engine catalog and update status for this machine or a remote node.",
				InputSchema: objSchema(map[string]any{
					"node_id":       strProp("Target node ID; omit or 'local' for this machine."),
					"check_updates": boolProp("When true, actively check online for engine updates."),
				}),
				Annotations: readOnlyAnnotations("Engine Catalog & Updates", true),
			},
			Handler: handleEnginesCatalog,
		},
		{
			Meta: ToolMeta{
				Name:        "engine_register",
				Description: "Register an existing local engine installation, initialize and register a raw executable, or unregister an external engine installation.",
				InputSchema: objSchema(map[string]any{
					"action":            enumProp("Registration action.", "register", "init_and_register", "unregister"),
					"path":              strProp("Engine installation path (for register/unregister)."),
					"family":            strProp("Engine family (for init_and_register)."),
					"executable":        strProp("Engine binary path (for init_and_register)."),
					"working_directory": strProp("Optional working directory (for init_and_register)."),
					"runtime_roots":     strArrayProp("Optional runtime library roots (for init_and_register)."),
					"models_root":       strProp("Optional models root (for init_and_register)."),
					"data_dir":          strProp("Optional engine data directory (for init_and_register)."),
				}, "action"),
				Annotations: writeAnnotations("Manage Engine Registration", false, false),
			},
			Handler: handleEngineRegister,
		},
		{
			Meta: ToolMeta{
				Name:        "engine_update",
				Description: "Start a managed engine update on this machine or a remote node.",
				InputSchema: objSchema(map[string]any{
					"node_id":     strProp("Target node ID; omit or 'local' for this machine."),
					"engine_name": strProp("Installed engine name to update."),
				}, "engine_name"),
				Annotations: writeAnnotations("Update Engine", false, true),
			},
			Handler: handleEngineUpdate,
		},
		{
			Meta: ToolMeta{
				Name:        "asset_inspect_delete",
				Description: "Inspect what deleting a local model or engine asset will remove, returning target_path, fingerprint, and reclaimable bytes.",
				InputSchema: objSchema(map[string]any{
					"kind": enumProp("Asset kind.", "model", "engine"),
					"name": strProp("Asset name from assets_list."),
				}, "kind", "name"),
				Annotations: readOnlyAnnotations("Inspect Asset Deletion", false),
			},
			Handler: handleAssetInspectDelete,
		},
		{
			Meta: ToolMeta{
				Name:        "asset_delete",
				Description: "Delete a managed model or engine asset on this machine or a remote node. Destructive: requires confirm=true. For local assets, passing expected_target_path and expected_fingerprint from asset_inspect_delete verifies target safety.",
				InputSchema: objSchema(map[string]any{
					"node_id":              strProp("Target node ID; omit or 'local' for this machine."),
					"kind":                 enumProp("Asset kind.", "model", "engine"),
					"name":                 strProp("Local asset name (required when local)."),
					"target_path":          strProp("Remote asset target path (required when node_id is remote)."),
					"expected_target_path": strProp("Optional verified local target path from asset_inspect_delete."),
					"expected_fingerprint": strProp("Optional verified local fingerprint from asset_inspect_delete."),
					"confirm":              boolProp("Must be true to delete the asset."),
				}, "kind", "confirm"),
				Annotations: destructiveAnnotations("Delete Asset", false),
			},
			Handler: handleAssetDelete,
		},
	}
}

func handleAssetsList(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID  string `json:"node_id"`
		Refresh bool   `json:"refresh"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if isLocalNode(args.NodeID) {
		if args.Refresh {
			if apiE := svc.RefreshAssets(); apiE != nil {
				return nil, apiErr(apiE)
			}
		}
		return map[string]any{
			"node_id":  core.LocalNodeID,
			"registry": svc.Registry(),
			"assets":   svc.Assets(),
		}, nil
	}
	if args.Refresh {
		if _, apiE := svc.RefreshNodeAssets(ctx, args.NodeID); apiE != nil {
			return nil, apiErr(apiE)
		}
	}
	reg, apiE := svc.NodeRegistry(args.NodeID)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return map[string]any{
		"node_id":  args.NodeID,
		"registry": reg,
	}, nil
}

func handleModelEvidence(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		Model  string `json:"model"`
		Engine string `json:"engine"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Model) != "" && strings.TrimSpace(args.Engine) != "" {
		rec, ok := svc.BestSpeedFor(args.Model, args.Engine)
		return map[string]any{"found": ok, "record": rec}, nil
	}
	return map[string]any{"evidence": svc.ModelBenchmarkEvidence()}, nil
}

func handleEnginesDetect(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		Detect *bool `json:"detect"`
		Verify bool  `json:"verify"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if args.Verify {
		svc.VerifyEngines()
	}
	out := map[string]any{
		"checks": svc.EngineChecks(),
	}
	runDetect := args.Detect == nil || *args.Detect
	if runDetect {
		detected, apiE := svc.DetectLocalEngines(ctx)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		out["detected"] = detected
	}
	return out, nil
}

func handleEnginesCatalog(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID       string `json:"node_id"`
		CheckUpdates bool   `json:"check_updates"`
	}](raw)
	if err != nil {
		return nil, err
	}
	nodeID := normalizeNodeID(args.NodeID)
	catalog, apiE := svc.EngineCatalogForNode(nodeID)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	out := map[string]any{
		"node_id": nodeID,
		"catalog": catalog,
	}
	if isLocalNode(nodeID) {
		if args.CheckUpdates {
			status, checkErr := svc.CheckEngineUpdates(ctx)
			if checkErr != nil {
				return nil, apiErr(checkErr)
			}
			out["updates"] = status
		} else {
			out["updates"] = svc.EngineUpdates()
		}
		return out, nil
	}
	if args.CheckUpdates {
		status, checkErr := svc.CheckNodeEngineUpdates(ctx, nodeID)
		if checkErr != nil {
			return nil, apiErr(checkErr)
		}
		out["updates"] = status
	} else {
		out["updates"] = svc.NodeEngineUpdates(nodeID)
	}
	return out, nil
}

func handleEngineRegister(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		Action           string   `json:"action"`
		Path             string   `json:"path"`
		Family           string   `json:"family"`
		Executable       string   `json:"executable"`
		WorkingDirectory string   `json:"working_directory"`
		RuntimeRoots     []string `json:"runtime_roots"`
		ModelsRoot       string   `json:"models_root"`
		DataDir          string   `json:"data_dir"`
	}](raw)
	if err != nil {
		return nil, err
	}
	switch args.Action {
	case "register":
		if err := requireNonEmpty(args.Path, "path"); err != nil {
			return nil, err
		}
		res, apiE := svc.RegisterEngineInstallation(ctx, args.Path)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return res, nil
	case "unregister":
		if err := requireNonEmpty(args.Path, "path"); err != nil {
			return nil, err
		}
		res, apiE := svc.RemoveEngineInstallation(args.Path)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return res, nil
	case "init_and_register":
		if err := requireNonEmpty(args.Family, "family"); err != nil {
			return nil, err
		}
		if err := requireNonEmpty(args.Executable, "executable"); err != nil {
			return nil, err
		}
		res, apiE := svc.InitAndRegisterLocalEngine(ctx, core.InitLocalEngineRequest{
			Family:           args.Family,
			Executable:       args.Executable,
			WorkingDirectory: args.WorkingDirectory,
			RuntimeRoots:     args.RuntimeRoots,
			ModelsRoot:       args.ModelsRoot,
			DataDir:          args.DataDir,
		})
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return res, nil
	default:
		return nil, newToolError("invalid_request", "action must be register, init_and_register, or unregister")
	}
}

func handleEngineUpdate(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID     string `json:"node_id"`
		EngineName string `json:"engine_name"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.EngineName, "engine_name"); err != nil {
		return nil, err
	}
	if isLocalNode(args.NodeID) {
		task, apiE := svc.UpdateEngine(args.EngineName)
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return task, nil
	}
	req, apiE := svc.BuildNodeEngineUpdateRequest(args.NodeID, args.EngineName)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	task, apiE := svc.StartNodeDownload(ctx, args.NodeID, req)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return task, nil
}

func handleAssetInspectDelete(_ context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.Kind, "kind"); err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.Name, "name"); err != nil {
		return nil, err
	}
	info, apiE := svc.InspectDeleteAsset(args.Kind, args.Name)
	if apiE != nil {
		return nil, apiErr(apiE)
	}
	return map[string]any{
		"kind":               info.Kind,
		"name":               info.Name,
		"target_path":        info.TargetPath,
		"fingerprint":        info.Fingerprint,
		"reclaimable_bytes":  info.ReclaimableBytes,
		"scope":              info.Scope,
		"preserved_shared":   info.PreservedShared,
		"preserved_external": info.PreservedExternal,
		"keeps_model_data":   info.KeepsModelData,
	}, nil
}

func handleAssetDelete(ctx context.Context, svc *core.Service, raw json.RawMessage) (any, error) {
	args, err := decodeArgs[struct {
		NodeID              string `json:"node_id"`
		Kind                string `json:"kind"`
		Name                string `json:"name"`
		TargetPath          string `json:"target_path"`
		ExpectedTargetPath  string `json:"expected_target_path"`
		ExpectedFingerprint string `json:"expected_fingerprint"`
		Confirm             bool   `json:"confirm"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if err := requireConfirm(args.Confirm, "asset_delete"); err != nil {
		return nil, err
	}
	if err := requireNonEmpty(args.Kind, "kind"); err != nil {
		return nil, err
	}
	if isLocalNode(args.NodeID) {
		if err := requireNonEmpty(args.Name, "name"); err != nil {
			return nil, err
		}
		var apiE *core.ApiError
		if strings.TrimSpace(args.ExpectedTargetPath) != "" || strings.TrimSpace(args.ExpectedFingerprint) != "" {
			apiE = svc.DeleteManagedAssetVerified(args.Kind, args.Name, args.ExpectedTargetPath, args.ExpectedFingerprint)
		} else {
			apiE = svc.DeleteManagedAsset(args.Kind, args.Name)
		}
		if apiE != nil {
			return nil, apiErr(apiE)
		}
		return map[string]any{"deleted": true, "node_id": core.LocalNodeID, "kind": args.Kind, "name": args.Name}, nil
	}
	if err := requireNonEmpty(args.TargetPath, "target_path"); err != nil {
		return nil, err
	}
	if apiE := svc.DeleteNodeAsset(ctx, args.NodeID, args.TargetPath, args.Kind); apiE != nil {
		return nil, apiErr(apiE)
	}
	return map[string]any{"deleted": true, "node_id": args.NodeID, "kind": args.Kind, "target_path": args.TargetPath}, nil
}
