package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

func runConfig(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("config", "expected subcommand: describe")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard config <describe> [options]")
		return exitOK
	}
	switch args[0] {
	case "describe":
		return runConfigDescribe(args[1:])
	default:
		return emitArgumentError("config", "unknown subcommand: "+args[0])
	}
}

func runConfigDescribe(args []string) int {
	fs := flag.NewFlagSet("config describe", flag.ContinueOnError)
	candidate := fs.String("candidate", "", "frozen local engine candidate config path (required)")
	if code, ok := parseFlagSet(fs, "config describe", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("config describe", "unexpected positional arguments")
	}
	rawCandidate := strings.TrimSpace(*candidate)
	if rawCandidate == "" {
		return emitArgumentError("config describe", "--candidate is required")
	}
	// Preserve link paths matching Python request.py _PRESERVE_LINK_COMMANDS (Path.absolute()).
	absCandidate, err := evidence.AbsolutePreserveLinks(rawCandidate)
	if err != nil {
		return emitIOError("config describe", err)
	}
	desc, err := config.DescribeCandidate(context.Background(), absCandidate, config.DescribeOptions{})
	if err != nil {
		return handleConfigError("config describe", err)
	}
	return emitResult(exitOK, commandResult{
		Command:      "config describe",
		Status:       "prepared",
		Completeness: "complete",
		Limitations:  []string{},
		Details:      desc,
	})
}

func handleConfigError(cmd string, err error) int {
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
	var ce *evidence.ContractError
	if errors.As(err, &ce) {
		reason := strings.TrimSpace(ce.Reason)
		if reason == "" {
			reason = "invalid_input"
		}
		_, _ = fmt.Fprintf(os.Stderr, "%s: %s\n", ce.Field, reason)
		return emitResult(exitBlocked, commandResult{
			Command:      cmd,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{"invalid_input"},
			Details: map[string]any{
				"field":  ce.Field,
				"reason": reason,
			},
		})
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
	var pe *config.PreparationError
	if errors.As(err, &pe) {
		code := pe.Code
		if code == 0 {
			code = exitBlocked
		}
		status := "error"
		switch code {
		case exitInterrupted:
			status = "interrupted"
		case exitBlocked:
			status = "blocked"
		}
		reason := strings.TrimSpace(pe.Reason)
		if reason == "" {
			reason = "invalid_input"
		}
		_, _ = fmt.Fprintf(os.Stderr, "preparation failed: %s\n", reason)
		return emitResult(code, commandResult{
			Command:      cmd,
			Status:       status,
			Completeness: "incomplete",
			Limitations:  []string{reason},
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
		return emitIOError(cmd, err)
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

func safeConfigErrorCode(code, message, fallback string) string {
	cand := strings.TrimSpace(code)
	if cand == "" {
		cand = strings.TrimSpace(message)
	}
	if prefix, _, ok := strings.Cut(cand, ":"); ok {
		cand = strings.TrimSpace(prefix)
	}
	if cand == "" || !isSafeConfigCode(cand) {
		return fallback
	}
	return cand
}

func isSafeConfigCode(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}
