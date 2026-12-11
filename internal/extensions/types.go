// Package extensions implements freeze, replay, and live execution for versioned
// InferYard extension protocols (closed_concurrency.v1, native_tools.v1,
// total_observer_control.v1, and total_observer_control.v2).
package extensions

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"inferyard/internal/embedded"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/redaction"
	"inferyard/internal/reporting"
	"inferyard/internal/runtime"
)

// DefaultToolVersion matches studio/VERSION (or embedded.VersionOverride at link time).
var DefaultToolVersion = embedded.ToolVersion()

const (
	exitOK          = 0
	exitBlocked     = 2
	exitError       = 4
	exitInterrupted = 130
)

var (
	fallbackMonoOrigin = time.Now()
	fallbackMonoBaseNS = computeFallbackBaseNS(fallbackMonoOrigin)
)

func computeFallbackBaseNS(t time.Time) int64 {
	if ns := t.UnixNano(); ns >= 1_000_000_000 {
		return ns
	}
	return 1_000_000_000
}

func fallbackMonotonicNS() int64 {
	return fallbackMonoBaseNS + time.Since(fallbackMonoOrigin).Nanoseconds()
}

// DefaultGuardPolicy returns a fresh copy of the frozen independent guard policy,
// matching cli/src/inferyard/extensions/workflow.py:POLICY.
func DefaultGuardPolicy() map[string]any {
	return map[string]any{
		"interval_seconds":         0.5,
		"max_external_cpu_percent": int64(20),
		"check_environment":        true,
	}
}

// Result is the structured CLI-compatible command execution envelope for extension commands.
type Result struct {
	ExitCode     int
	Command      string
	Status       string
	Completeness string
	RunID        *string
	EvidenceDir  *string
	Limitations  []string
	Details      map[string]any
	Stderr       string
}

// GuardCommandFactory constructs the OS subprocess command used by IndependentGuard.
// When nil, IndependentGuard spawns `os.Executable() _internal extension-guard`.
type GuardCommandFactory func(ctx context.Context, outputPath string) (*exec.Cmd, error)

// FreezeOptions configures FreezeExtension (`inferyard extension freeze`).
type FreezeOptions struct {
	SpecPath       string
	ConfigPath     string
	OutDir         string
	SourceIdentity string
	ToolVersion    string
	GuardPolicy    map[string]any
}

// ReplayOptions configures ReplayExtension (`inferyard extension replay`).
type ReplayOptions struct {
	PacketPath     string
	OutDir         string
	SourceIdentity string
	ToolVersion    string
}

// RunOptions configures RunExtension (`inferyard extension run`).
type RunOptions struct {
	PlanPath       string
	ConfigPath     string
	OutDir         string
	SourceIdentity string
	ToolVersion    string

	// Optional lock/state path overrides (empty uses default host lock directory).
	LockPath  string
	StatePath string

	// Optional seams for tests and deterministic execution.
	GuardCommandFactory GuardCommandFactory
	GuardPolicy         map[string]any
	PreflightFn         runtime.PreflightFunc
	EnvironmentFn       runtime.EnvironmentFunc
	AdapterFactory      runtime.AdapterFactoryFunc
	SamplerFactory      runtime.SamplerFactoryFunc
	GuardFn             runtime.GuardFunc
	ExternalCPUFn       func() (float64, bool, error)
	ProcessStartTicksFn func(pid int) (int64, error)
	ClockNS             func() int64
	BootIDFn            func() (string, error)
	HTTPTransport       http.RoundTripper
	DisableSensors      bool
	AllowWindowsLive    bool
}

// EmitFunc receives extension lifecycle events during execution.
type EmitFunc func(kind string, data map[string]any) error

func resolveSourceIdentity(override, toolVersion string) string {
	if override != "" {
		return override
	}
	if toolVersion == "" {
		toolVersion = DefaultToolVersion
	}
	return reporting.ToolSourceSHA256(toolVersion)
}

func resolveClock(fn func() int64) func() int64 {
	if fn != nil {
		return fn
	}
	return monotonicNS
}

func resolveGuardPolicy(override map[string]any) map[string]any {
	if override != nil {
		return deepCopyMap(override)
	}
	return DefaultGuardPolicy()
}

func okResult(cmd, status, evidenceDir string, details map[string]any) Result {
	var evPtr *string
	if evidenceDir != "" {
		p := evidenceDir
		evPtr = &p
	}
	return Result{
		ExitCode:     exitOK,
		Command:      cmd,
		Status:       status,
		Completeness: "complete",
		EvidenceDir:  evPtr,
		Limitations:  []string{},
		Details:      details,
	}
}

func mapErrorToResult(cmd string, err error) Result {
	if err == nil {
		return okResult(cmd, "finished", "", map[string]any{})
	}
	if errors.Is(err, context.Canceled) {
		return Result{
			ExitCode:     exitInterrupted,
			Command:      cmd,
			Status:       "interrupted",
			Completeness: "incomplete",
			Limitations:  []string{"cancelled"},
			Details:      map[string]any{},
			Stderr:       "cancelled\n",
		}
	}
	var ufe *evidence.UnsupportedFormatError
	if errors.As(err, &ufe) {
		var supported any = ufe.SupportedVersions
		if len(ufe.SupportedLabels) > 0 {
			supported = ufe.SupportedLabels
		}
		return Result{
			ExitCode:     exitBlocked,
			Command:      cmd,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{"unsupported_format"},
			Details: map[string]any{
				"artifact":           ufe.Artifact,
				"saved_version":      ufe.SavedVersion,
				"supported_versions": supported,
			},
			Stderr: "unsupported_format; use the original project for historical data\n",
		}
	}
	var ce *evidence.ContractError
	if errors.As(err, &ce) {
		return Result{
			ExitCode:     exitBlocked,
			Command:      cmd,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{"invalid_input"},
			Details:      map[string]any{"field": ce.Field, "reason": redaction.RedactSensitiveText(ce.Reason)},
			Stderr:       redaction.RedactSensitiveText(ce.Error()) + "\n",
		}
	}
	var pe *evidence.PreflightError
	if errors.As(err, &pe) {
		lim := pe.Code
		if lim == "" {
			lim = "preflight_blocked"
		}
		stderr := "preflight blocked; verify configuration, identity and service readiness\n"
		if lim == "windows_phase2_live_not_supported" {
			stderr = "Windows live experiments are not supported yet\n"
		}
		return Result{
			ExitCode:     exitBlocked,
			Command:      cmd,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{lim},
			Details:      map[string]any{},
			Stderr:       stderr,
		}
	}
	var hl *hostlock.Error
	if errors.As(err, &hl) {
		lim := hl.Code
		if lim == "" {
			lim = "preflight_blocked"
		}
		return Result{
			ExitCode:     exitBlocked,
			Command:      cmd,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{lim},
			Details:      map[string]any{},
			Stderr:       "preflight blocked; verify configuration, identity and service readiness\n",
		}
	}
	var ev *evidence.EvidenceError
	if errors.As(err, &ev) {
		lim := ev.Code
		if lim == "" {
			lim = "evidence_error"
		}
		return Result{
			ExitCode:     exitError,
			Command:      cmd,
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{lim},
			Details:      map[string]any{},
			Stderr:       "evidence integrity or storage error\n",
		}
	}
	var pathErr *os.PathError
	var linkErr *os.LinkError
	var syscallErr *os.SyscallError
	if errors.As(err, &pathErr) || errors.As(err, &linkErr) || errors.As(err, &syscallErr) ||
		errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrExist) {
		return Result{
			ExitCode:     exitError,
			Command:      cmd,
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{"io_error"},
			Details:      map[string]any{},
			Stderr:       "local input/output error; check file accessibility\n",
		}
	}
	return Result{
		ExitCode:     exitError,
		Command:      cmd,
		Status:       "error",
		Completeness: "incomplete",
		Limitations:  []string{"tool_internal_error"},
		Details:      map[string]any{},
		Stderr:       strings.TrimSpace(redaction.RedactSensitiveText(err.Error())) + "\n",
	}
}
