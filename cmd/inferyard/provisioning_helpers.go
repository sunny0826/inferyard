package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/signal"
	"time"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/provisioning"
)

type provisionedRunConfig struct {
	label         string
	successStatus string
	includeCause  bool
	dedupeCause   bool
	catchOSError  bool
}

type boolFlagCheck struct {
	name string
	val  *bool
}

func runProvisioned(cmd string, cfg provisionedRunConfig, fn func(context.Context) (map[string]any, error)) int {
	if cfg.successStatus == "" {
		cfg.successStatus = "prepared"
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	details, err := fn(ctx)
	if err != nil {
		return handleProvisioningError(cmd, cfg, ctx, err)
	}
	var det any
	if details != nil {
		det = details
	}
	return emitResult(exitOK, commandResult{
		Command:      cmd,
		Status:       cfg.successStatus,
		Completeness: "complete",
		Limitations:  []string{},
		Details:      det,
	})
}

func emitPreparationError(cmd string, cfg provisionedRunConfig, pe *provisioning.PreparationError) int {
	code := pe.Code
	if code == 0 {
		code = exitBlocked
	}
	reason := pe.Reason
	if reason == "" {
		reason = "invalid_input"
	}
	suffix := ""
	if cfg.includeCause && pe.Details != nil {
		if cause, ok := pe.Details["failure_cause"].(string); ok && cause != "" {
			if !cfg.dedupeCause || cause != reason {
				suffix = " (" + cause + ")"
			}
		}
	}
	_, _ = fmt.Fprintf(os.Stderr, "%s: %s%s\n", cfg.label, reason, suffix)
	status := "error"
	switch code {
	case exitInterrupted:
		status = "interrupted"
	case exitBlocked:
		status = "blocked"
	}
	var det any
	if pe.Details != nil {
		det = pe.Details
	}
	return emitResult(code, commandResult{
		Command:      cmd,
		Status:       status,
		Completeness: "incomplete",
		Limitations:  []string{reason},
		Details:      det,
	})
}

func handleProvisioningError(cmd string, cfg provisionedRunConfig, ctx context.Context, err error) int {
	var pe *provisioning.PreparationError
	hasPrep := errors.As(err, &pe)
	if !hasPrep {
		var cpe *config.PreparationError
		if errors.As(err, &cpe) {
			pe = provisioning.NewPrepError(cpe.Reason, cpe.Code, nil)
			hasPrep = true
		}
	}
	if hasPrep && pe.Code == exitInterrupted {
		return emitPreparationError(cmd, cfg, pe)
	}
	if errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) {
		_, _ = fmt.Fprintln(os.Stderr, "cancelled")
		return emitResult(exitInterrupted, commandResult{
			Command:      cmd,
			Status:       "interrupted",
			Completeness: "incomplete",
			Limitations:  []string{"cancelled"},
			Details:      nil,
		})
	}
	if hasPrep {
		return emitPreparationError(cmd, cfg, pe)
	}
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
		return emitBlocked(cmd, ece.Field, ece.Reason)
	}
	var bce *bundles.ContractError
	if errors.As(err, &bce) {
		return emitBlocked(cmd, bce.Field, bce.Reason)
	}
	var pfe *evidence.PreflightError
	if errors.As(err, &pfe) {
		code := safeConfigErrorCode(pfe.Code, pfe.Message, "preflight_blocked")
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
		code := safeConfigErrorCode(ee.Code, ee.Message, "evidence_error")
		_, _ = fmt.Fprintln(os.Stderr, "evidence integrity or storage error")
		return emitResult(exitError, commandResult{
			Command:      cmd,
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{code},
			Details:      nil,
		})
	}
	var pathErr *os.PathError
	var linkErr *os.LinkError
	var syscallErr *os.SyscallError
	if errors.As(err, &pathErr) || errors.As(err, &linkErr) || errors.As(err, &syscallErr) ||
		errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrExist) {
		return emitProvisioningIOError(cmd, cfg)
	}
	_, _ = fmt.Fprintf(os.Stderr, "internal tool error: %v\n", err)
	return emitResult(exitError, commandResult{
		Command:      cmd,
		Status:       "error",
		Completeness: "incomplete",
		Limitations:  []string{"tool_internal_error"},
		Details:      map[string]any{"detail": err.Error()},
	})
}

func emitProvisioningIOError(cmd string, cfg provisionedRunConfig) int {
	if cfg.catchOSError {
		_, _ = fmt.Fprintf(os.Stderr, "%s: io_error\n", cfg.label)
	} else {
		_, _ = fmt.Fprintln(os.Stderr, "local input/output error; check file accessibility")
	}
	return emitResult(exitError, commandResult{
		Command:      cmd,
		Status:       "error",
		Completeness: "incomplete",
		Limitations:  []string{"io_error"},
		Details:      nil,
	})
}

func parseTransferTimeout(sec float64) time.Duration {
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec <= 0 {
		return -1
	}
	const maxSec = 1e9
	if sec > maxSec {
		sec = maxSec
	}
	d := time.Duration(sec * float64(time.Second))
	if d <= 0 {
		return time.Nanosecond
	}
	return d
}

// explicitFlagString preserves explicit empty string flags as an invalid sentinel (" ")
// when the underlying provisioning validator treats "" as unset (nil in Python).
func explicitFlagString(fs *flag.FlagSet, name, val string) string {
	if val == "" && flagWasSet(fs, name) {
		return " "
	}
	return val
}

func rejectExplicitFalseFlags(fs *flag.FlagSet, cmd string, checks ...boolFlagCheck) (int, bool) {
	for _, c := range checks {
		if flagWasSet(fs, c.name) && !*c.val {
			return emitArgumentError(cmd, "--"+c.name+" does not accept false"), false
		}
	}
	return exitOK, true
}

func progressEmitterIfEnabled(enabled bool) *provisioning.ProgressEmitter {
	if !enabled {
		return nil
	}
	return provisioning.NewProgressEmitter(os.Stderr, nil)
}

func runInit(args []string) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	outFlag := fs.String("out", "", "new output workspace directory path (required)")
	var bundleSpecs stringSliceFlag
	fs.Var(&bundleSpecs, "bundle", "registered bundle name or local bundle JSON path (repeatable)")
	if code, ok := parseFlagSet(fs, "init", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("init", "unexpected positional arguments")
	}
	if !flagWasSet(fs, "out") {
		return emitArgumentError("init", "--out is required")
	}
	cfg := provisionedRunConfig{label: "preparation failed", successStatus: "prepared"}
	absOut, err := preserveLinkPath(*outFlag)
	if err != nil {
		return emitProvisioningIOError("init", cfg)
	}
	return runProvisioned("init", cfg, func(ctx context.Context) (map[string]any, error) {
		return provisioning.InitWorkspace(ctx, provisioning.InitWorkspaceOptions{
			OutDir:  absOut,
			Bundles: []string(bundleSpecs),
		})
	})
}
