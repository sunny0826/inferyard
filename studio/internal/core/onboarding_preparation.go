package core

import (
	"context"
	"inferyard/internal/preparation"
	"inferyard/studio/internal/inferyard"
	"strconv"
)

func applyWizardConfigCreateFlag(opts *preparation.CreateCandidateOptions, flag, val string) bool {
	if flag == "--port" {
		port, err := strconv.Atoi(val)
		if err != nil {
			return false
		}
		opts.Port = &port
		return true
	}
	targets := map[string]*string{
		"--workspace":       &opts.Workspace,
		"--bundle":          &opts.Bundle,
		"--engine":          &opts.Engine,
		"--runtime-receipt": &opts.RuntimeReceipt,
		"--preflight":       &opts.Preflight,
		"--results":         &opts.Results,
		"--out":             &opts.Out,
		"--model-source":    &opts.ModelSourceRecord,
		"--model-repo":      &opts.ModelRepo,
		"--model-revision":  &opts.ModelRevision,
		"--reasoning-mode":  &opts.ReasoningMode,
	}
	dst, ok := targets[flag]
	if !ok {
		return false
	}
	*dst = val
	return true
}

func parseWizardConfigCreateOptions(args []string) (preparation.CreateCandidateOptions, bool) {
	var opts preparation.CreateCandidateOptions
	for i := 0; i < len(args); i += 2 {
		if i+1 >= len(args) || !applyWizardConfigCreateFlag(&opts, args[i], args[i+1]) {
			return opts, false
		}
	}
	return opts, true
}

func parseWizardConfigBindOptions(args []string) (preparation.BindServiceOptions, bool) {
	var opts preparation.BindServiceOptions
	for i := 0; i < len(args); i += 2 {
		if i+1 >= len(args) {
			return opts, false
		}
		flag, val := args[i], args[i+1]
		switch flag {
		case "--candidate":
			opts.CandidatePath = val
		case "--endpoint":
			opts.Endpoint = val
		case "--out":
			opts.OutDir = val
		case "--pid":
			pid, err := strconv.Atoi(val)
			if err != nil {
				return opts, false
			}
			opts.PID = pid
		default:
			return opts, false
		}
	}
	return opts, true
}

func (s *Service) wizardExecuteConfigCreate(ctx context.Context, args []string, flags map[string][]string) (WizardResult, *ApiError) {
	result := WizardResult{Tasks: []RunTask{}}
	if ctx = normalizeProgressCtx(ctx); ctx.Err() != nil {
		return result, Err("cancelled")
	}
	opts, ok := parseWizardConfigCreateOptions(args[2:])
	if !ok {
		result.Status, result.ExitCode, result.Limitations = inferyard.MapExitCode(inferyard.ExitBlocked), inferyard.ExitBlocked, []string{"invalid_input"}
		return result, nil
	}
	if err := wizardPrepareOutputPath("config", opts.Out); err != nil {
		return result, err
	}
	if _, err := s.runPreparation(ctx, func(callCtx context.Context) (map[string]any, error) {
		return createCandidate(callCtx, opts)
	}); err != nil {
		return finishWizardPreparationError(ctx, err)
	}
	if ctx.Err() != nil {
		return result, Err("cancelled")
	}
	result.Status, result.ExitCode = inferyard.MapExitCode(0), 0
	return result, s.wizardFinalizeSuccess("config", flags)
}

func (s *Service) wizardExecuteConfigBind(ctx context.Context, args []string, flags map[string][]string) (WizardResult, *ApiError) {
	result := WizardResult{Tasks: []RunTask{}}
	if ctx = normalizeProgressCtx(ctx); ctx.Err() != nil {
		return result, Err("cancelled")
	}
	opts, ok := parseWizardConfigBindOptions(args[2:])
	if !ok {
		result.Status, result.ExitCode, result.Limitations = inferyard.MapExitCode(inferyard.ExitBlocked), inferyard.ExitBlocked, []string{"invalid_input"}
		return result, nil
	}
	if err := wizardPrepareOutputPath("config", opts.OutDir); err != nil {
		return result, err
	}
	if _, err := s.runPreparation(ctx, func(callCtx context.Context) (map[string]any, error) {
		return bindService(callCtx, opts)
	}); err != nil {
		return finishWizardPreparationError(ctx, err)
	}
	if ctx.Err() != nil {
		return result, Err("cancelled")
	}
	result.Status, result.ExitCode = inferyard.MapExitCode(0), 0
	return result, s.wizardFinalizeSuccess("config", flags)
}

func (s *Service) wizardExecutePreparation(ctx context.Context, args []string, flags map[string][]string) (WizardResult, bool, *ApiError) {
	if len(args) > 1 && args[0] == "config" && args[1] == "create" {
		res, err := s.wizardExecuteConfigCreate(ctx, args, flags)
		return res, true, err
	}
	if len(args) > 1 && args[0] == "config" && args[1] == "bind" {
		res, err := s.wizardExecuteConfigBind(ctx, args, flags)
		return res, true, err
	}
	return WizardResult{}, false, nil
}
