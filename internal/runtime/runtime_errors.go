package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/redaction"
)

const hostLockDirEnv = "INFERYARD_HOST_LOCK_DIR"

var backendLabels = []struct {
	token string
	label string
}{
	{"cuda", "GPU · CUDA"},
	{"rocm", "GPU · HIP"},
	{"hip", "GPU · HIP"},
	{"vulkan", "GPU · Vulkan"},
	{"sycl", "GPU · SYCL"},
	{"metal", "GPU · Metal"},
	{"gpu", "GPU"},
	{"cpu", "CPU"},
}

// ResolveHostStatePath resolves the effective host state file path (explicit statePath,
// INFERYARD_HOST_LOCK_DIR, or hostlock.ResolveDefaultStatePath) without creating directories.
func ResolveHostStatePath(statePath string) (string, error) {
	if statePath != "" {
		return statePath, nil
	}
	if dir := os.Getenv(hostLockDirEnv); dir != "" {
		return filepath.Join(dir, hostlock.StateFileName), nil
	}
	return hostlock.ResolveDefaultStatePath()
}

func resolveHostLockPaths(lockPath, statePath string) (string, string, error) {
	if lockPath != "" && statePath != "" {
		return lockPath, statePath, nil
	}
	if lockPath != "" {
		return lockPath, filepath.Join(filepath.Dir(lockPath), hostlock.StateFileName), nil
	}
	if statePath != "" {
		return filepath.Join(filepath.Dir(statePath), hostlock.LockFileName), statePath, nil
	}
	if dir := os.Getenv(hostLockDirEnv); dir != "" {
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
				return "", "", &evidence.PreflightError{Code: hostlock.ErrCodeLockUnavailable, Message: mkErr.Error()}
			}
		}
		return filepath.Join(dir, hostlock.LockFileName), filepath.Join(dir, hostlock.StateFileName), nil
	}
	lp, err := hostlock.ResolveDefaultLockPath()
	if err != nil {
		return "", "", err
	}
	sp, err := hostlock.ResolveDefaultStatePath()
	if err != nil {
		return "", "", err
	}
	return lp, sp, nil
}

func acquireHostLock(lockPath, statePath string) (*hostlock.Lock, error) {
	lp, sp, err := resolveHostLockPaths(lockPath, statePath)
	if err != nil {
		return nil, err
	}
	return hostlock.Acquire(lp, sp)
}

func safeErrorCode(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	var pe *evidence.PreflightError
	if errors.As(err, &pe) && pe.Code != "" {
		return pe.Code
	}
	var hl *hostlock.Error
	if errors.As(err, &hl) && hl.Code != "" {
		return hl.Code
	}
	var ev *evidence.EvidenceError
	if errors.As(err, &ev) && ev.Code != "" {
		return ev.Code
	}
	var ce *evidence.ContractError
	if errors.As(err, &ce) && ce.Reason != "" {
		return ce.Reason
	}
	if errors.Is(err, context.Canceled) {
		return "user_cancelled"
	}
	return fallback
}

func mapTopLevelError(err error) RunResult {
	if err == nil {
		return RunResult{ExitCode: 0, Status: "finished", Completeness: "complete", Limitations: []string{}, Details: map[string]any{}}
	}
	var ufe *evidence.UnsupportedFormatError
	if errors.As(err, &ufe) {
		var supported any = ufe.SupportedVersions
		if len(ufe.SupportedLabels) > 0 {
			supported = ufe.SupportedLabels
		}
		return RunResult{
			ExitCode: 2, Status: "blocked", Completeness: "incomplete",
			Limitations: []string{"unsupported_format"},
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
		return RunResult{
			ExitCode: 2, Status: "blocked", Completeness: "incomplete",
			Limitations: []string{"invalid_input"},
			Details:     map[string]any{"field": ce.Field, "reason": redaction.RedactSensitiveText(ce.Reason)},
			Stderr:      redaction.RedactSensitiveText(ce.Error()) + "\n",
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
		return RunResult{
			ExitCode: 2, Status: "blocked", Completeness: "incomplete",
			Limitations: []string{lim}, Details: map[string]any{}, Stderr: stderr,
		}
	}
	var hl *hostlock.Error
	if errors.As(err, &hl) {
		lim := hl.Code
		if lim == "" {
			lim = "preflight_blocked"
		}
		return RunResult{
			ExitCode: 2, Status: "blocked", Completeness: "incomplete",
			Limitations: []string{lim}, Details: map[string]any{},
			Stderr: "preflight blocked; verify configuration, identity and service readiness\n",
		}
	}
	var ev *evidence.EvidenceError
	if errors.As(err, &ev) {
		lim := ev.Code
		if lim == "" {
			lim = "evidence_error"
		}
		return RunResult{
			ExitCode: 4, Status: "error", Completeness: "incomplete",
			Limitations: []string{lim}, Details: map[string]any{},
			Stderr: "evidence integrity or storage error\n",
		}
	}
	if errors.Is(err, context.Canceled) {
		return RunResult{
			ExitCode: 130, Status: "interrupted", Completeness: "incomplete",
			Limitations: []string{"cancelled"}, Details: map[string]any{},
			Stderr: "cancelled\n",
		}
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return RunResult{
			ExitCode: 4, Status: "error", Completeness: "incomplete",
			Limitations: []string{"io_error"}, Details: map[string]any{},
			Stderr: "local input/output error; check file accessibility\n",
		}
	}
	return RunResult{
		ExitCode: 4, Status: "error", Completeness: "incomplete",
		Limitations: []string{"tool_internal_error"}, Details: map[string]any{},
		Stderr: strings.TrimSpace(redaction.RedactSensitiveText(err.Error())) + "\n",
	}
}

func computeBackendLabel(raw string) string {
	val := strings.ToLower(strings.TrimSpace(raw))
	if val == "" {
		return ""
	}
	for _, item := range backendLabels {
		if val == item.token {
			return item.label
		}
	}
	for _, item := range backendLabels {
		if strings.Contains(val, item.token) {
			return item.label
		}
	}
	return strings.TrimSpace(raw)
}

func backendDetailsFromRunDir(runPath string) map[string]any {
	if runPath == "" {
		return map[string]any{}
	}
	raw, err := os.ReadFile(evidence.JoinRaw(runPath, "inputs.json"))
	if err != nil {
		return map[string]any{}
	}
	var inputs map[string]any
	if err := json.Unmarshal(raw, &inputs); err != nil {
		return map[string]any{}
	}
	var cfg map[string]any
	if docs := asMap(inputs["documents"]); docs != nil {
		if cdoc := asMap(docs["config"]); cdoc != nil {
			cfg = asMap(cdoc["payload"])
		}
	}
	if cfg == nil {
		cfg = asMap(inputs["config"])
	}
	rawBackend := strings.TrimSpace(asString(asMap(cfg["engine"])["backend"]))
	if rawBackend == "" {
		return map[string]any{}
	}
	lower := strings.ToLower(rawBackend)
	return map[string]any{
		"compute_backend":       lower,
		"compute_backend_label": computeBackendLabel(lower),
	}
}
