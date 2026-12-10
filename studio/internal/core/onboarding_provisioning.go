package core

import (
	"cmp"
	"context"
	"errors"
	"inferyard/internal/evidence"
	"inferyard/internal/provisioning"
	"inferyard/studio/internal/inferyard"
	"math"
	"strconv"
	"strings"
	"time"
)

func parseWizardTimeout(flags map[string][]string) (time.Duration, bool) {
	raw := strings.TrimSpace(value(flags, "--timeout-seconds"))
	if raw == "" {
		return 0, true
	}
	secs, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(secs) || math.IsInf(secs, 0) || secs <= 0 {
		return 0, false
	}
	return time.Duration(secs * float64(time.Second)), true
}

func finishWizardProvisioningError(ctx context.Context, err error) (WizardResult, *ApiError) {
	result := WizardResult{Tasks: []RunTask{}}
	if isProvisioningCancelled(ctx, err) {
		return result, Err("cancelled")
	}
	var prep *provisioning.PreparationError
	if errors.As(err, &prep) {
		code := cmp.Or(prep.Code, inferyard.ExitBlocked)
		result.Status, result.ExitCode = inferyard.MapExitCode(code), code
		result.Limitations = filterFixedReasons([]string{strings.TrimSpace(prep.Reason)})
		return result, nil
	}
	var ce *evidence.ContractError
	if errors.As(err, &ce) {
		result.Status, result.ExitCode = inferyard.MapExitCode(inferyard.ExitBlocked), inferyard.ExitBlocked
		result.Limitations = []string{"invalid_input"}
		return result, nil
	}
	if isProvisioningIOError(err) {
		result.Status, result.ExitCode = inferyard.MapExitCode(inferyard.ExitToolError), inferyard.ExitToolError
		result.Limitations = []string{"io_error"}
		return result, nil
	}
	return result, Err("internal_error")
}

func (s *Service) wizardExecuteInit(ctx context.Context, flags map[string][]string) (WizardResult, *ApiError) {
	result := WizardResult{Tasks: []RunTask{}}
	if ctx = normalizeProgressCtx(ctx); ctx.Err() != nil {
		return result, Err("cancelled")
	}
	outDir := value(flags, "--out")
	if err := wizardPrepareOutputPath("init", outDir); err != nil {
		return result, err
	}
	if _, err := s.runProvisioning(ctx, func(callCtx context.Context) (map[string]any, error) {
		return initWorkspace(callCtx, provisioning.InitWorkspaceOptions{OutDir: outDir})
	}); err != nil {
		return finishWizardProvisioningError(ctx, err)
	}
	result.Status, result.ExitCode = inferyard.MapExitCode(0), 0
	return result, s.wizardFinalizeSuccess("init", flags)
}

func (s *Service) wizardExecuteModelAcquire(ctx context.Context, flags map[string][]string) (WizardResult, *ApiError) {
	result := WizardResult{Tasks: []RunTask{}}
	if ctx = normalizeProgressCtx(ctx); ctx.Err() != nil {
		return result, Err("cancelled")
	}
	timeout, ok := parseWizardTimeout(flags)
	if !ok {
		result.Status, result.ExitCode, result.Limitations = inferyard.MapExitCode(inferyard.ExitBlocked), inferyard.ExitBlocked, []string{"invalid_input"}
		return result, nil
	}
	outDir := value(flags, "--out")
	if err := wizardPrepareOutputPath("model", outDir); err != nil {
		return result, err
	}
	opts := provisioning.ModelAcquireOptions{
		Source: value(flags, "--source"), OutDir: outDir, TokenEnv: value(flags, "--token-env"),
		Timeout: timeout, ProxyOrigin: s.downloadProxy(), HFEndpoint: s.hfEndpointOverride(), RequirePinned: true,
	}
	if _, err := s.runProvisioning(ctx, func(callCtx context.Context) (map[string]any, error) {
		return acquireModel(callCtx, opts)
	}); err != nil {
		return finishWizardProvisioningError(ctx, err)
	}
	result.Status, result.ExitCode = inferyard.MapExitCode(0), 0
	return result, s.wizardFinalizeSuccess("model", flags)
}

func (s *Service) wizardExecuteEngineAcquire(ctx context.Context, flags map[string][]string) (WizardResult, *ApiError) {
	result := WizardResult{Tasks: []RunTask{}}
	if ctx = normalizeProgressCtx(ctx); ctx.Err() != nil {
		return result, Err("cancelled")
	}
	timeout, ok := parseWizardTimeout(flags)
	if !ok {
		result.Status, result.ExitCode, result.Limitations = inferyard.MapExitCode(inferyard.ExitBlocked), inferyard.ExitBlocked, []string{"invalid_input"}
		return result, nil
	}
	outDir := value(flags, "--out")
	if err := wizardPrepareOutputPath("engine", outDir); err != nil {
		return result, err
	}
	opts := provisioning.EngineAcquireOptions{
		Source: value(flags, "--source"), OutDir: outDir, Timeout: timeout, ProxyOrigin: s.downloadProxy(),
	}
	if _, err := s.runProvisioning(ctx, func(callCtx context.Context) (map[string]any, error) {
		return acquireEngine(callCtx, opts)
	}); err != nil {
		return finishWizardProvisioningError(ctx, err)
	}
	result.Status, result.ExitCode = inferyard.MapExitCode(0), 0
	return result, s.wizardFinalizeSuccess("engine", flags)
}

func (s *Service) wizardExecuteProvisioning(ctx context.Context, args []string, flags map[string][]string) (WizardResult, bool, *ApiError) {
	if args[0] == "init" {
		res, err := s.wizardExecuteInit(ctx, flags)
		return res, true, err
	}
	if len(args) > 1 && args[0] == "model" && args[1] == "acquire" {
		res, err := s.wizardExecuteModelAcquire(ctx, flags)
		return res, true, err
	}
	if len(args) > 1 && args[0] == "engine" && args[1] == "acquire" {
		res, err := s.wizardExecuteEngineAcquire(ctx, flags)
		return res, true, err
	}
	return WizardResult{}, false, nil
}
