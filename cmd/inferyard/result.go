package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"inferyard/internal/bundles"
)

const (
	exitOK          = 0
	exitBlocked     = 2
	exitError       = 4
	exitInterrupted = 130
)

type commandResult struct {
	Command      string   `json:"command"`
	Status       string   `json:"status"`
	Completeness string   `json:"completeness"`
	RunID        *string  `json:"run_id"`
	EvidenceDir  *string  `json:"evidence_dir"`
	Limitations  []string `json:"limitations"`
	Details      any      `json:"details"`
}

func writeJSONLine(w io.Writer, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

func emitOK(cmd, status string, details any) int {
	res := commandResult{
		Command:      cmd,
		Status:       status,
		Completeness: "complete",
		Limitations:  []string{},
		Details:      details,
	}
	if err := writeJSONLine(os.Stdout, res); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "encode result: %v\n", err)
		return exitError
	}
	return exitOK
}

func emitResult(code int, res commandResult) int {
	if res.Limitations == nil {
		res.Limitations = []string{}
	}
	if err := writeJSONLine(os.Stdout, res); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "encode result: %v\n", err)
		return exitError
	}
	return code
}

func emitBlocked(cmd, field, reason string) int {
	clean := strings.TrimSpace(reason)
	if clean == "" {
		clean = "invalid_input"
	}
	_, _ = fmt.Fprintf(os.Stderr, "%s: %s\n", field, clean)
	details := map[string]any{"reason": clean}
	if field != "" {
		details["field"] = field
	}
	return emitResult(exitBlocked, commandResult{
		Command:      cmd,
		Status:       "blocked",
		Completeness: "incomplete",
		Limitations:  []string{"invalid_input"},
		Details:      details,
	})
}

func emitArgumentError(cmd, reason string) int {
	clean := strings.TrimSpace(reason)
	if clean == "" {
		clean = "invalid arguments"
	}
	_, _ = fmt.Fprintf(os.Stderr, "invalid arguments: %s\n", clean)
	return emitResult(exitBlocked, commandResult{
		Command:      cmd,
		Status:       "blocked",
		Completeness: "incomplete",
		Limitations:  []string{"invalid_input"},
		Details:      map[string]any{"reason": clean},
	})
}

func emitIOError(cmd string, err error) int {
	_, _ = fmt.Fprintf(os.Stderr, "%s: %v\n", cmd, err)
	return emitResult(exitError, commandResult{
		Command:      cmd,
		Status:       "error",
		Completeness: "incomplete",
		Limitations:  []string{"io_error"},
		Details:      nil,
	})
}

func isHelpArg(arg string) bool {
	return arg == "-h" || arg == "--help"
}

func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if isHelpArg(a) {
			return true
		}
	}
	return false
}

func parseFlagSet(fs *flag.FlagSet, cmd string, args []string) (int, bool) {
	if hasHelpFlag(args) {
		fs.SetOutput(os.Stdout)
		_, _ = fmt.Fprintf(os.Stdout, "usage: inferyard %s [options]\n", cmd)
		fs.PrintDefaults()
		return exitOK, false
	}
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(os.Stdout)
			_, _ = fmt.Fprintf(os.Stdout, "usage: inferyard %s [options]\n", cmd)
			fs.PrintDefaults()
			return exitOK, false
		}
		return emitArgumentError(cmd, err.Error()), false
	}
	return exitOK, true
}

func canonicalPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		abs = filepath.Clean(trimmed)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && resolved != "" {
		return resolved
	}
	return abs
}

func handleContractOrIOError(cmd string, err error) int {
	var ce *bundles.ContractError
	if errors.As(err, &ce) {
		return emitBlocked(cmd, ce.Field, ce.Reason)
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return emitIOError(cmd, err)
	}
	return emitBlocked(cmd, cmd, err.Error())
}
