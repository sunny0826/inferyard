package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/redaction"
)

func runPlan(args []string) int {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	experimentFlag := fs.String("experiment", "", "experiment definition TOML/JSON path")
	presetFlag := fs.String("preset", "", "named plan preset (context-speed)")
	configFlag := fs.String("config", "", "config path required with --preset")
	dryRunFlag := fs.Bool("dry-run", false, "preview plan JSON without writing files")
	outFlag := fs.String("out", "", "new output directory to freeze the plan")
	if code, ok := parseFlagSet(fs, "plan", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("plan", "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(fs, "plan", boolFlagCheck{"dry-run", dryRunFlag}); !ok {
		return code
	}
	hasExp := flagWasSet(fs, "experiment")
	hasPreset := flagWasSet(fs, "preset")
	hasConfig := flagWasSet(fs, "config")
	hasDryRun := flagWasSet(fs, "dry-run")
	hasOut := flagWasSet(fs, "out")

	if !hasExp && !hasPreset {
		return emitArgumentError("plan", "one of the arguments --experiment --preset is required")
	}
	if hasExp && hasPreset {
		return emitArgumentError("plan", "arguments --experiment and --preset are mutually exclusive")
	}
	if hasPreset && *presetFlag != "context-speed" {
		return emitArgumentError("plan", fmt.Sprintf("invalid --preset %q: choose from 'context-speed'", *presetFlag))
	}
	if !hasDryRun && !hasOut {
		return emitArgumentError("plan", "one of the arguments --dry-run --out is required")
	}
	if hasDryRun && hasOut {
		return emitArgumentError("plan", "arguments --dry-run and --out are mutually exclusive")
	}
	if hasPreset != hasConfig {
		return emitArgumentError("plan", "--config requires --preset and vice versa")
	}

	resolvedOut := ""
	if hasOut {
		var err error
		resolvedOut, err = resolveExecPath(*outFlag)
		if err != nil {
			return emitExecIOError("plan")
		}
	}

	var (
		plan map[string]any
		err  error
	)
	if hasPreset {
		resolvedCfg, rErr := resolveExecPath(*configFlag)
		if rErr != nil {
			return emitExecIOError("plan")
		}
		opts := config.ContextSpeedPlanOptions{
			ConfigPath: resolvedCfg,
			OutDir:     resolvedOut,
		}
		if hasDryRun {
			plan, err = config.PrepareContextSpeedPlan(opts)
		} else {
			plan, err = config.WriteContextSpeedPlan(opts)
		}
	} else {
		resolvedExp, rErr := resolveExecPath(*experimentFlag)
		if rErr != nil {
			return emitExecIOError("plan")
		}
		plan, err = config.PlanFromExperiment(resolvedExp, resolvedOut)
	}
	if err != nil {
		return handleExecutionError("plan", err)
	}

	status := "frozen"
	var evDir *string
	if hasDryRun {
		status = "previewed"
	} else {
		outCopy := resolvedOut
		evDir = &outCopy
	}
	return emitResult(exitOK, commandResult{
		Command:      "plan",
		Status:       status,
		Completeness: "complete",
		RunID:        nil,
		EvidenceDir:  evDir,
		Limitations:  stringSliceFromAny(plan["limitations"]),
		Details:      plan,
	})
}

func handleExecutionError(cmd string, err error) int {
	var uf *evidence.UnsupportedFormatError
	if errors.As(err, &uf) {
		_, _ = fmt.Fprintln(os.Stderr, "unsupported_format; use the original project for historical data")
		var supported any = []int{}
		if len(uf.SupportedVersions) > 0 {
			supported = uf.SupportedVersions
		} else if len(uf.SupportedLabels) > 0 {
			supported = uf.SupportedLabels
		}
		return emitResult(exitBlocked, commandResult{
			Command:      cmd,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{"unsupported_format"},
			Details: map[string]any{
				"artifact":           uf.Artifact,
				"saved_version":      uf.SavedVersion,
				"supported_versions": supported,
			},
		})
	}
	var ece *evidence.ContractError
	if errors.As(err, &ece) {
		reason := redaction.RedactSensitiveText(strings.TrimSpace(ece.Reason))
		if reason == "" {
			reason = "invalid_input"
		}
		_, _ = fmt.Fprintln(os.Stderr, redaction.RedactSensitiveText(ece.Error()))
		return emitResult(exitBlocked, commandResult{
			Command:      cmd,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{"invalid_input"},
			Details: map[string]any{
				"field":  ece.Field,
				"reason": reason,
			},
		})
	}
	var bce *bundles.ContractError
	if errors.As(err, &bce) {
		reason := redaction.RedactSensitiveText(strings.TrimSpace(bce.Reason))
		if reason == "" {
			reason = "invalid_input"
		}
		_, _ = fmt.Fprintln(os.Stderr, redaction.RedactSensitiveText(bce.Error()))
		return emitResult(exitBlocked, commandResult{
			Command:      cmd,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{"invalid_input"},
			Details: map[string]any{
				"field":  bce.Field,
				"reason": reason,
			},
		})
	}
	var pe *evidence.PreflightError
	if errors.As(err, &pe) {
		raw := pe.Code
		if raw == "" {
			raw = pe.Message
		}
		code := safeReason(raw, "preflight_blocked")
		if code == "windows_phase2_live_not_supported" {
			_, _ = fmt.Fprintln(os.Stderr, "Windows live experiments are not supported yet")
		} else {
			_, _ = fmt.Fprintln(os.Stderr, "preflight blocked; verify configuration, identity and service readiness")
		}
		return emitResult(exitBlocked, commandResult{
			Command:      cmd,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{code},
			Details:      nil,
		})
	}
	var ee *evidence.EvidenceError
	if errors.As(err, &ee) {
		raw := ee.Code
		if raw == "" {
			raw = ee.Message
		}
		code := safeReason(raw, "evidence_error")
		_, _ = fmt.Fprintln(os.Stderr, "evidence integrity or storage error")
		return emitResult(exitError, commandResult{
			Command:      cmd,
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{code},
			Details:      nil,
		})
	}
	if errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintln(os.Stderr, "cancelled")
		return emitResult(exitInterrupted, commandResult{
			Command:      cmd,
			Status:       "interrupted",
			Completeness: "incomplete",
			Limitations:  []string{"cancelled"},
			Details:      nil,
		})
	}
	var pathErr *os.PathError
	var linkErr *os.LinkError
	var syscallErr *os.SyscallError
	if errors.As(err, &pathErr) || errors.As(err, &linkErr) || errors.As(err, &syscallErr) ||
		errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrExist) {
		return emitExecIOError(cmd)
	}
	detail := redaction.RedactSensitiveText(strings.TrimSpace(err.Error()))
	_, _ = fmt.Fprintf(os.Stderr, "internal tool error: %s\n", detail)
	return emitResult(exitError, commandResult{
		Command:      cmd,
		Status:       "error",
		Completeness: "incomplete",
		Limitations:  []string{"tool_internal_error"},
		Details:      map[string]any{"detail": detail},
	})
}
