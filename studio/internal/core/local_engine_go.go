package core

import (
	"cmp"
	"context"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/engines"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"path/filepath"
)

var (
	detectLocalEngines     = engines.Detect
	initEngineInstallation = engines.InitInstallation
)

func SetTestDetectLocalEngines(fn func(context.Context, engines.DetectOptions) (*engines.DetectExecution, error)) func() {
	prev := detectLocalEngines
	detectLocalEngines = fn
	return func() { detectLocalEngines = prev }
}

func SetTestInitEngineInstallation(fn func(context.Context, engines.InitInstallationOptions) (*engines.InitInstallationExecution, error)) func() {
	prev := initEngineInstallation
	initEngineInstallation = fn
	return func() { initEngineInstallation = prev }
}

func commandEnvelope(command, status, completeness string, limitations []string, details map[string]any) ([]byte, error) {
	if limitations == nil {
		limitations = []string{}
	}
	var det any
	if details != nil {
		det = details
	}
	return canonicaljson.MarshalCompact(map[string]any{
		"command":      command,
		"status":       status,
		"completeness": completeness,
		"run_id":       nil,
		"evidence_dir": nil,
		"limitations":  limitations,
		"details":      det,
	})
}

func engineExecutionExitError(exitCode int, raw []byte) *ApiError {
	if exitCode == inferyard.ExitCancelled {
		e := Err("cancelled")
		if r, err := inferyard.Parse(raw); err == nil {
			populateCLIExecutionError(e, &r, nil)
		}
		return e
	}
	return cmp.Or(exitError(inferyard.Execution{ExitCode: exitCode, Stdout: raw}, nil), Err("cli_error"))
}

func parseDetectLocalEnginesResult(
	callerCtx, cmdCtx context.Context,
	execRes *engines.DetectExecution,
) (inferyard.EngineDetectResult, *ApiError) {
	if callerCtx.Err() != nil {
		return inferyard.EngineDetectResult{}, Err("cancelled")
	}
	if cmdCtx.Err() != nil {
		return inferyard.EngineDetectResult{}, &ApiError{Code: "engine_detect_error", Message: l10n.TR("core.local_engine.err.detect_failed")}
	}
	if execRes.ExitCode == inferyard.ExitCancelled {
		return inferyard.EngineDetectResult{}, Err("cancelled")
	}
	raw, envErr := commandEnvelope("engine detect", execRes.Status, execRes.Completeness, execRes.Limitations, execRes.Details)
	if execRes.ExitCode != inferyard.ExitComplete {
		return inferyard.EngineDetectResult{}, engineExecutionExitError(execRes.ExitCode, raw)
	}
	if envErr != nil {
		return inferyard.EngineDetectResult{}, &ApiError{Code: "engine_detect_invalid_response", Message: l10n.TR("core.local_engine.err.detect_invalid_response")}
	}
	result, err := inferyard.ParseEngineDetect(raw)
	if err != nil {
		return inferyard.EngineDetectResult{}, &ApiError{Code: "engine_detect_invalid_response", Message: l10n.TR("core.local_engine.err.detect_invalid_response")}
	}
	return result, nil
}

func initInvalidResponseError(msg string) *ApiError {
	if msg != "" {
		return &ApiError{Code: "engine_init_invalid_response", Message: msg}
	}
	return Err("engine_init_invalid_response")
}

func runInitEngineInstallation(
	ctx context.Context,
	opts engines.InitInstallationOptions,
	invalidMsg string,
) (inferyard.InitInstallationResult, *ApiError) {
	ctx = normalizeProgressCtx(ctx)
	if ctx.Err() != nil {
		return inferyard.InitInstallationResult{}, Err("cancelled")
	}
	initCtx, cancel := context.WithTimeout(ctx, installationCheckTimeout)
	defer cancel()
	execRes, err := initEngineInstallation(initCtx, opts)
	if isContextCancelled(initCtx, err) {
		return inferyard.InitInstallationResult{}, Err("cancelled")
	}
	if err != nil || execRes == nil {
		return inferyard.InitInstallationResult{}, Err("internal_error")
	}
	raw, envErr := commandEnvelope("engine init-installation", execRes.Status, execRes.Completeness, execRes.Limitations, execRes.Details)
	if execRes.ExitCode != inferyard.ExitComplete {
		return inferyard.InitInstallationResult{}, engineExecutionExitError(execRes.ExitCode, raw)
	}
	if envErr != nil {
		return inferyard.InitInstallationResult{}, initInvalidResponseError(invalidMsg)
	}
	parsed, err := inferyard.ParseInitInstallation(raw)
	if err != nil {
		return inferyard.InitInstallationResult{}, initInvalidResponseError(invalidMsg)
	}
	return parsed, nil
}

func sameInstallationOutPath(got, want string) bool {
	if sameFileOrPath(got, want) || sameDirPath(got, want) {
		return true
	}
	gotParent, errA := canonical(filepath.Dir(got))
	wantParent, errB := canonical(filepath.Dir(want))
	return errA == nil && errB == nil && gotParent == wantParent && filepath.Base(got) == filepath.Base(want)
}
