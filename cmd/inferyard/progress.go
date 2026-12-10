package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/progress"
)

func runProgress(args []string) int {
	fs := flag.NewFlagSet("progress", flag.ContinueOnError)
	workspaceFlag := fs.String("workspace", "", "initialized onboarding workspace directory (required)")
	resultsFlag := fs.String("results", "", "optional results root directory override")
	reportsFlag := fs.String("reports", "", "optional reports root directory override")
	if code, ok := parseFlagSet(fs, "progress", args); !ok {
		return normalizeProgressExit(code)
	}
	if fs.NArg() > 0 {
		return normalizeProgressExit(emitArgumentError("progress", "unexpected positional arguments"))
	}
	workspace := canonicalPath(*workspaceFlag)
	if workspace == "" {
		return normalizeProgressExit(emitArgumentError("progress", "--workspace is required"))
	}
	doc, err := progress.InspectWorkspace(context.Background(), progress.InspectOptions{
		Workspace: workspace,
		Results:   canonicalPath(*resultsFlag),
		Reports:   canonicalPath(*reportsFlag),
	})
	if err != nil {
		return handleProgressError(err)
	}
	raw, err := canonicaljson.MarshalCompact(doc)
	if err != nil {
		detail := err.Error()
		_, _ = fmt.Fprintf(os.Stderr, "internal tool error: %s\n", detail)
		_ = emitResult(exitBlocked, commandResult{
			Command:      "progress",
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{"tool_internal_error"},
			Details:      map[string]any{"detail": detail},
		})
		return exitBlocked
	}
	if _, err := os.Stdout.Write(raw); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "write result: %v\n", err)
		return exitBlocked
	}
	return exitOK
}

func handleProgressError(err error) int {
	if errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintln(os.Stderr, "cancelled")
		return normalizeProgressExit(emitResult(exitInterrupted, commandResult{
			Command:      "progress",
			Status:       "interrupted",
			Completeness: "incomplete",
			Limitations:  []string{"cancelled"},
			Details:      nil,
		}))
	}
	_, _ = fmt.Fprintln(os.Stderr, "progress blocked: workspace_artifact_unreadable")
	_ = emitResult(exitBlocked, commandResult{
		Command:      "progress",
		Status:       "blocked",
		Completeness: "incomplete",
		Limitations:  []string{"workspace_artifact_unreadable"},
		Details:      nil,
	})
	return exitBlocked
}

func normalizeProgressExit(code int) int {
	if code == exitOK || code == exitInterrupted {
		return code
	}
	return exitBlocked
}
