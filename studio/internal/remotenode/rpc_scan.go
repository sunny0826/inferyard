package remotenode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/studio/internal/remote"
)

type cliCommandEnvelope struct {
	Command     string          `json:"command"`
	Status      string          `json:"status"`
	Details     json.RawMessage `json:"details"`
	Limitations []string        `json:"limitations"`
}

func (a *Agent) runStatelessPythonCLI(
	ctx context.Context, args []string,
) (cliCommandEnvelope, int, *remote.RPCError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return cliCommandEnvelope{}, 0, &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	}
	pythonExe, err := ResolvePythonExecutable(a.pythonOpts())
	if err != nil {
		return cliCommandEnvelope{}, 0, &remote.RPCError{Code: "python_runtime_unavailable", Message: err.Error()}
	}
	cmdArgs := append([]string{"-m", "inferyard"}, args...)
	cmd := exec.CommandContext(ctx, pythonExe, cmdArgs...)
	cmd.Env = statelessPythonEnv(a.pythonOpts().Env)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return cliCommandEnvelope{}, 0, &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	}
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			return cliCommandEnvelope{}, 0, &remote.RPCError{Code: "python_runtime_unavailable", Message: runErr.Error()}
		}
		exitCode = exitErr.ExitCode()
	}
	env, parseErr := parseCLIEnvelope(stdout.Bytes())
	if parseErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = parseErr.Error()
		}
		return cliCommandEnvelope{}, exitCode, &remote.RPCError{Code: "operation_failed", Message: msg}
	}
	return env, exitCode, nil
}

func statelessPythonEnv(baseEnv []string) []string {
	env := os.Environ()
	if len(baseEnv) > 0 {
		env = append([]string(nil), baseEnv...)
	}
	return append(env, "PYTHONDONTWRITEBYTECODE=1", "INFERYARD_NO_DAEMON=1")
}

func parseCLIEnvelope(stdout []byte) (cliCommandEnvelope, error) {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return cliCommandEnvelope{}, errors.New("empty CLI output")
	}
	var env cliCommandEnvelope
	if err := json.Unmarshal(trimmed, &env); err == nil && len(bytes.TrimSpace(env.Details)) > 0 {
		return env, nil
	}
	lines := bytes.Split(trimmed, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		if err := json.Unmarshal(line, &env); err == nil && env.Command != "" {
			return env, nil
		}
	}
	return cliCommandEnvelope{}, errors.New("invalid CLI JSON envelope")
}

func (a *Agent) pythonOpts() PythonExecOptions {
	return PythonExecOptions{
		StateDir:               a.creds.StateDir,
		PythonExecutable:       a.opts.PythonExecutable,
		ConfigPythonExecutable: a.creds.Config.PythonExecutable,
		UVPath:                 a.creds.Config.UVPath,
	}
}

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

func (a *Agent) handleAssetsScan(ctx context.Context, rawParams json.RawMessage) (any, *remote.RPCError) {
	params, rpcErr := decodeRPCParamsObject(rawParams)
	if rpcErr != nil {
		return nil, rpcErr
	}
	scanRoots, _, rpcErr := modelScanRoots(a.creds.StateDir, params)
	if rpcErr != nil {
		return nil, rpcErr
	}
	defaultEngineRoots := engineScanRoots(a.creds.StateDir)
	engineRoots, customEngines, rpcErr := extractStringSliceParam(params, "engine_roots")
	if rpcErr != nil {
		return nil, rpcErr
	}
	if !customEngines {
		engineRoots = defaultEngineRoots
	}
	includeMeta, _ := params["include_engine_meta"].(bool)

	args := []string{"assets", "scan"}
	for _, root := range scanRoots {
		args = append(args, "--models-root", root)
	}
	for _, root := range engineRoots {
		args = append(args, "--engine-root", root)
	}
	if includeMeta {
		args = append(args, "--include-engine-meta")
	}

	env, exitCode, rpcErr := a.runStatelessPythonCLI(ctx, args)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if exitCode != 0 || len(bytes.TrimSpace(env.Details)) == 0 {
		return nil, &remote.RPCError{
			Code:    "operation_failed",
			Message: fmt.Sprintf("assets scan failed (exit=%d)", exitCode),
		}
	}
	if !includeMeta {
		return env.Details, nil
	}
	return annotateScannedAssetsJSON(env.Details, allWorkspaces(a.creds.StateDir), defaultEngineRoots)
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
