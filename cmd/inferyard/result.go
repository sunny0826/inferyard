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

	"inferyard/internal/analysis"
	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	exitOK          = 0
	exitBlocked     = 2
	exitIncomplete  = 3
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
	if detailsMap, ok := res.Details.(map[string]any); ok || res.Details == nil {
		var runIDVal, evDirVal any
		if res.RunID != nil {
			runIDVal = *res.RunID
		}
		if res.EvidenceDir != nil {
			evDirVal = *res.EvidenceDir
		}
		limits := make([]any, len(res.Limitations))
		for i, l := range res.Limitations {
			limits[i] = l
		}
		var det any
		if ok {
			det = detailsMap
		}
		env := map[string]any{
			"command":      res.Command,
			"status":       res.Status,
			"completeness": res.Completeness,
			"run_id":       runIDVal,
			"evidence_dir": evDirVal,
			"limitations":  limits,
			"details":      det,
		}
		if raw, err := canonicaljson.MarshalCompact(env); err == nil {
			if len(raw) == 0 || raw[len(raw)-1] != '\n' {
				raw = append(raw, '\n')
			}
			if _, wErr := os.Stdout.Write(raw); wErr != nil {
				_, _ = fmt.Fprintf(os.Stderr, "write result: %v\n", wErr)
				return exitError
			}
			return code
		}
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
	if resolved, err := evidence.ResolvePath(trimmed); err == nil && resolved != "" {
		return resolved
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return filepath.Clean(trimmed)
	}
	return abs
}

func handleContractOrIOError(cmd string, err error) int {
	var uf *evidence.UnsupportedFormatError
	if errors.As(err, &uf) {
		_, _ = fmt.Fprintf(os.Stderr, "%s: %s\n", cmd, uf.Error())
		var supported any = []int{}
		if len(uf.SupportedLabels) > 0 {
			supported = uf.SupportedLabels
		} else if len(uf.SupportedVersions) > 0 {
			supported = uf.SupportedVersions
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
	var auf *analysis.UnsupportedFormatError
	if errors.As(err, &auf) {
		_, _ = fmt.Fprintf(os.Stderr, "%s: %s\n", cmd, auf.Error())
		supported := auf.Supported
		if supported == nil {
			supported = []any{}
		}
		return emitResult(exitBlocked, commandResult{
			Command:      cmd,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{"unsupported_format"},
			Details: map[string]any{
				"artifact":           auf.Artifact,
				"saved_version":      auf.Found,
				"supported_versions": supported,
			},
		})
	}
	var ce *bundles.ContractError
	if errors.As(err, &ce) {
		return emitBlocked(cmd, ce.Field, ce.Reason)
	}
	var ee *evidence.EvidenceError
	if errors.As(err, &ee) {
		code := strings.TrimSpace(ee.Code)
		if code == "" {
			code = "evidence_error"
		}
		_, _ = fmt.Fprintf(os.Stderr, "%s: %s\n", cmd, ee.Error())
		return emitResult(exitError, commandResult{
			Command:      cmd,
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{code},
			Details:      nil,
		})
	}
	var aee *analysis.EvidenceError
	if errors.As(err, &aee) {
		code := strings.TrimSpace(aee.Code)
		if code == "" {
			code = "evidence_error"
		}
		_, _ = fmt.Fprintf(os.Stderr, "%s: %s\n", cmd, aee.Error())
		return emitResult(exitError, commandResult{
			Command:      cmd,
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{code},
			Details:      nil,
		})
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrExist) {
		return emitIOError(cmd, err)
	}
	return emitBlocked(cmd, cmd, err.Error())
}
