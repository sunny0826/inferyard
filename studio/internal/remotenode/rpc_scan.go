package remotenode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/studio/internal/remote"
)

func buildDeviceCheckOptions(stateDir string, params map[string]any) (platforms.InspectDeviceOptions, *remote.RPCError) {
	scanRoots, explicitRoots, rpcErr := modelScanRoots(stateDir, params)
	if rpcErr != nil {
		return platforms.InspectDeviceOptions{}, rpcErr
	}
	currentWorkspace, _ := loadWorkspaces(stateDir)
	opts := platforms.InspectDeviceOptions{
		DiskPath: currentWorkspace,
	}
	if explicitRoots && len(scanRoots) == 0 {
		opts.NoModelsRoots = true
	} else {
		opts.ModelsRoots = scanRoots
	}
	if rawModel, exists := params["model_path"]; exists && rawModel != nil {
		modelPath, ok := rawModel.(string)
		if !ok {
			return platforms.InspectDeviceOptions{}, &remote.RPCError{
				Code:    "invalid_params",
				Message: "model_path must be a string",
			}
		}
		if strings.TrimSpace(modelPath) != "" {
			opts.ModelPath = modelPath
		}
	}
	return opts, nil
}

func deviceCheckExecutionToRPC(execRes *platforms.DeviceCheckExecution, err error) (any, *remote.RPCError) {
	if err != nil {
		var contractErr *evidence.ContractError
		if errors.As(err, &contractErr) {
			return nil, &remote.RPCError{Code: "invalid_params", Message: contractErr.Error()}
		}
		return nil, &remote.RPCError{Code: "operation_failed", Message: err.Error()}
	}
	if execRes == nil {
		return nil, &remote.RPCError{Code: "operation_failed", Message: "device-check returned empty result"}
	}
	if slices.Contains(execRes.Limitations, "invalid_input") {
		return nil, &remote.RPCError{
			Code:    "invalid_params",
			Message: fmt.Sprintf("device-check invalid input (exit=%d)", execRes.ExitCode),
		}
	}
	if (execRes.ExitCode != 0 && execRes.ExitCode != 2) || execRes.Details == nil {
		return nil, &remote.RPCError{
			Code:    "operation_failed",
			Message: fmt.Sprintf("device-check failed (exit=%d)", execRes.ExitCode),
		}
	}
	raw, marshalErr := canonicaljson.MarshalCompact(execRes.Details)
	if marshalErr != nil {
		return nil, &remote.RPCError{Code: "operation_failed", Message: marshalErr.Error()}
	}
	return json.RawMessage(bytes.TrimSpace(raw)), nil
}

func (a *Agent) handleDeviceCheck(ctx context.Context, rawParams json.RawMessage) (any, *remote.RPCError) {
	if ctx == nil {
		ctx = context.Background()
	}
	params, rpcErr := decodeRPCParamsObject(rawParams)
	if rpcErr != nil {
		return nil, rpcErr
	}
	opts, rpcErr := buildDeviceCheckOptions(a.creds.StateDir, params)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if ctx.Err() != nil {
		return nil, &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	}
	execRes, err := platforms.InspectDevice(ctx, opts)
	if ctx.Err() != nil {
		return nil, &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	}
	return deviceCheckExecutionToRPC(execRes, err)
}

func buildAssetsScanOptions(
	stateDir string, params map[string]any,
) (platforms.ScanAssetsOptions, []string, *remote.RPCError) {
	scanRoots, _, rpcErr := modelScanRoots(stateDir, params)
	if rpcErr != nil {
		return platforms.ScanAssetsOptions{}, nil, rpcErr
	}
	defaultEngineRoots := engineScanRoots(stateDir)
	engineRoots, customEngines, rpcErr := extractStringSliceParam(params, "engine_roots")
	if rpcErr != nil {
		return platforms.ScanAssetsOptions{}, nil, rpcErr
	}
	if !customEngines {
		engineRoots = defaultEngineRoots
	}
	includeMeta, _ := params["include_engine_meta"].(bool)
	opts := platforms.ScanAssetsOptions{
		ModelsRoots:       scanRoots,
		EngineRoots:       engineRoots,
		IncludeEngineMeta: includeMeta,
	}
	return opts, defaultEngineRoots, nil
}

func mapScanExecutionError(err error) *remote.RPCError {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	}
	var contractErr *evidence.ContractError
	if errors.As(err, &contractErr) {
		return &remote.RPCError{Code: "invalid_params", Message: contractErr.Error()}
	}
	return &remote.RPCError{Code: "operation_failed", Message: err.Error()}
}

func assetsScanExecutionToRPC(execRes *platforms.AssetScanExecution, err error) (json.RawMessage, *remote.RPCError) {
	if err != nil {
		return nil, mapScanExecutionError(err)
	}
	if execRes == nil {
		return nil, &remote.RPCError{Code: "operation_failed", Message: "assets scan returned empty result"}
	}
	if slices.Contains(execRes.Limitations, "invalid_input") {
		return nil, &remote.RPCError{
			Code:    "invalid_params",
			Message: fmt.Sprintf("assets scan invalid input (exit=%d)", execRes.ExitCode),
		}
	}
	if execRes.ExitCode != 0 || execRes.Details == nil {
		msg := fmt.Sprintf("assets scan failed (exit=%d)", execRes.ExitCode)
		if reason := strings.TrimSpace(execRes.ErrReason); reason != "" {
			msg = fmt.Sprintf("assets scan failed (%s, exit=%d)", reason, execRes.ExitCode)
		}
		return nil, &remote.RPCError{Code: "operation_failed", Message: msg}
	}
	raw, marshalErr := canonicaljson.MarshalCompact(execRes.Details)
	if marshalErr != nil {
		return nil, &remote.RPCError{Code: "operation_failed", Message: marshalErr.Error()}
	}
	return json.RawMessage(bytes.TrimSpace(raw)), nil
}

func (a *Agent) handleAssetsScan(ctx context.Context, rawParams json.RawMessage) (any, *remote.RPCError) {
	if ctx == nil {
		ctx = context.Background()
	}
	params, rpcErr := decodeRPCParamsObject(rawParams)
	if rpcErr != nil {
		return nil, rpcErr
	}
	opts, defaultEngineRoots, rpcErr := buildAssetsScanOptions(a.creds.StateDir, params)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if ctx.Err() != nil {
		return nil, &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	}
	execRes, err := platforms.ScanAssets(ctx, opts)
	if ctx.Err() != nil {
		return nil, &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	}
	raw, rpcErr := assetsScanExecutionToRPC(execRes, err)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if !opts.IncludeEngineMeta {
		return raw, nil
	}
	return annotateScannedAssetsJSON(raw, allWorkspaces(a.creds.StateDir), defaultEngineRoots)
}

func annotateScannedAssetsJSON(raw json.RawMessage, workspaces, defaultEngineRoots []string) (any, *remote.RPCError) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return nil, &remote.RPCError{Code: "operation_failed", Message: "invalid assets scan payload"}
	}
	resolvedWorkspaces := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		resolvedWorkspaces = append(resolvedWorkspaces, resolvePathLikePython(ws))
	}
	annotateAssetBucket(doc["models"], "models", resolvedWorkspaces, defaultEngineRoots)
	annotateAssetBucket(doc["engines"], "engines", resolvedWorkspaces, defaultEngineRoots)
	return doc, nil
}

func annotateAssetBucket(rawBucket any, bucket string, workspaces, defaultEngineRoots []string) {
	items, ok := rawBucket.([]any)
	if !ok {
		return
	}
	for _, entry := range items {
		item, okMap := entry.(map[string]any)
		if !okMap {
			continue
		}
		rawPath, _ := item["path"].(string)
		if strings.TrimSpace(rawPath) == "" {
			continue
		}
		resolved := resolvePathLikePython(rawPath)
		owner := owningWorkspace(resolved, workspaces)
		if bucket == "models" {
			item["deletable"] = owner != ""
		} else if bucket == "engines" {
			managed, _ := item["managed"].(bool)
			item["deletable"] = managed && isPathWithinRoots(resolved, defaultEngineRoots)
		}
		if owner != "" {
			if unit := managedDeleteUnit(resolved, owner); unit != resolved {
				item["delete_path"] = unit
			}
		}
	}
}
