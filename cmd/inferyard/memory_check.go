package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"inferyard/internal/platforms"
)

type intSliceFlag []int

func (s *intSliceFlag) String() string {
	if len(*s) == 0 {
		return ""
	}
	parts := make([]string, len(*s))
	for i, n := range *s {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}

func (s *intSliceFlag) Set(raw string) error {
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("invalid integer %q", raw)
	}
	*s = append(*s, n)
	return nil
}

func resolveExplicitPath(raw string) string {
	if raw == "" {
		return canonicalPath(".")
	}
	return canonicalPath(raw)
}

func runMemoryCheck(args []string) int {
	fs := flag.NewFlagSet("memory-check", flag.ContinueOnError)
	var protectPIDs intSliceFlag
	fs.Var(&protectPIDs, "protect-pid", "process ID to mark as protected (repeatable positive integer)")
	outFlag := fs.String("out", "", "save diagnostic JSON to a new directory")

	if code, ok := parseFlagSet(fs, "memory-check", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("memory-check", "unexpected positional arguments")
	}
	for _, pid := range protectPIDs {
		if pid <= 0 {
			return emitArgumentError("memory-check", "protected PID must be positive")
		}
	}

	outDir := ""
	if flagWasSet(fs, "out") {
		outDir = resolveExplicitPath(*outFlag)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	exec, err := platforms.RunMemoryCheck(ctx, platforms.MemoryCheckOptions{
		ProtectPIDs: []int(protectPIDs),
		OutDir:      outDir,
	})
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		_, _ = fmt.Fprintln(os.Stderr, "cancelled")
		return emitResult(exitInterrupted, commandResult{
			Command:      "memory-check",
			Status:       "interrupted",
			Completeness: "incomplete",
			Limitations:  []string{"cancelled"},
		})
	}
	if err != nil {
		return handleContractOrIOError("memory-check", err)
	}
	if exec == nil {
		return emitIOError("memory-check", errors.New("empty memory-check result"))
	}
	if exec.ExitCode == exitError {
		_, _ = fmt.Fprintln(os.Stderr, "local input/output error; check file accessibility")
	}

	var evDir *string
	if exec.EvidenceDir != "" {
		dir := exec.EvidenceDir
		evDir = &dir
	}
	limits := exec.Limitations
	if limits == nil {
		limits = []string{}
	}
	return emitResult(exec.ExitCode, commandResult{
		Command:      "memory-check",
		Status:       exec.Status,
		Completeness: exec.Completeness,
		EvidenceDir:  evDir,
		Limitations:  limits,
		Details:      exec.Details,
	})
}
