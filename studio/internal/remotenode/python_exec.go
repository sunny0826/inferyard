package remotenode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"inferyard/studio/internal/remote"
)

const (
	pythonEnvVar        = "INFERYARD_PYTHON"
	rpcWorkerFramePrefx = "\x1eINFERYARD_RPC:"
)

// ErrPythonRuntimeUnavailable indicates no usable local Python interpreter could be resolved.
var ErrPythonRuntimeUnavailable = errors.New("python runtime unavailable")

// PythonExecOptions configures local Python interpreter discovery for stateless CLI and worker calls.
type PythonExecOptions struct {
	StateDir               string
	PythonExecutable       string
	ConfigPythonExecutable string
	UVPath                 string
	Env                    []string
}

type oneShotRPCEnvelope struct {
	OK     bool             `json:"ok"`
	Result json.RawMessage  `json:"result"`
	Error  *remote.RPCError `json:"error"`
}

// ResolvePythonExecutable resolves the local Python interpreter in priority order:
//  1. Explicit opts.PythonExecutable
//  2. "python_executable" in <state_dir>/migration.json or <state_dir>/agent_config.json
//  3. INFERYARD_PYTHON environment variable
//  4. uv_path / sibling venv candidates or python3 / python on PATH
func ResolvePythonExecutable(opts PythonExecOptions) (string, error) {
	if explicit := strings.TrimSpace(opts.PythonExecutable); explicit != "" {
		if resolved, ok := resolveExecutablePath(explicit); ok {
			return resolved, nil
		}
		return "", fmt.Errorf("%w: configured python executable %q not found", ErrPythonRuntimeUnavailable, explicit)
	}
	if resolved, ok := resolveRecordedPython(opts); ok {
		return resolved, nil
	}
	if envPy := strings.TrimSpace(os.Getenv(pythonEnvVar)); envPy != "" {
		if resolved, ok := resolveExecutablePath(envPy); ok {
			return resolved, nil
		}
	}
	for _, candidate := range fallbackPythonCandidates(opts) {
		if resolved, ok := resolveExecutablePath(candidate); ok {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("%w: no usable python executable found", ErrPythonRuntimeUnavailable)
}

func runOneShotPythonWorker(
	ctx context.Context, opts PythonExecOptions, action string, payload any,
) (json.RawMessage, *remote.RPCError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	}
	pythonExe, err := ResolvePythonExecutable(opts)
	if err != nil {
		return nil, &remote.RPCError{Code: "python_runtime_unavailable", Message: err.Error()}
	}
	rawIn, err := json.Marshal(payload)
	if err != nil {
		return nil, &remote.RPCError{Code: "invalid_params", Message: err.Error()}
	}
	cmd := exec.CommandContext(ctx, pythonExe, "-P", "-u", "-m", "inferyard.node.rpc_workers", action)
	cmd.Env = statelessPythonEnv(opts.Env)
	cmd.Stdin = bytes.NewReader(rawIn)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return nil, &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	}
	env, parsed := parseOneShotWorkerFrame(stdout.Bytes())
	if parsed {
		if !env.OK {
			if env.Error != nil {
				return nil, env.Error
			}
			return nil, &remote.RPCError{Code: "operation_failed", Message: "worker failed"}
		}
		return env.Result, nil
	}
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		return nil, &remote.RPCError{Code: "operation_failed", Message: msg}
	}
	return nil, &remote.RPCError{Code: "operation_failed", Message: "invalid worker response"}
}

func parseOneShotWorkerFrame(stdout []byte) (oneShotRPCEnvelope, bool) {
	prefix := []byte(rpcWorkerFramePrefx)
	lines := bytes.Split(stdout, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSuffix(lines[i], []byte("\r"))
		if !bytes.HasPrefix(line, prefix) {
			continue
		}
		var env oneShotRPCEnvelope
		if json.Unmarshal(bytes.TrimPrefix(line, prefix), &env) == nil {
			return env, true
		}
	}
	return oneShotRPCEnvelope{}, false
}

func resolveRecordedPython(opts PythonExecOptions) (string, bool) {
	if opts.StateDir != "" {
		migPath := filepath.Join(opts.StateDir, MigrationFileName)
		if migPy := readJSONStringField(migPath, "python_executable"); migPy != "" {
			if resolved, ok := resolveExecutablePath(migPy); ok {
				return resolved, true
			}
		}
	}
	if cfgPy := strings.TrimSpace(opts.ConfigPythonExecutable); cfgPy != "" {
		if resolved, ok := resolveExecutablePath(cfgPy); ok {
			return resolved, true
		}
	}
	if opts.StateDir != "" {
		cfgPath := filepath.Join(opts.StateDir, configFileName)
		if cfgPy := readJSONStringField(cfgPath, "python_executable"); cfgPy != "" {
			if resolved, ok := resolveExecutablePath(cfgPy); ok {
				return resolved, true
			}
		}
	}
	return "", false
}

func fallbackPythonCandidates(opts PythonExecOptions) []string {
	candidates := make([]string, 0, 12)
	uvPath := strings.TrimSpace(opts.UVPath)
	if uvPath == "" && opts.StateDir != "" {
		uvPath = readJSONStringField(filepath.Join(opts.StateDir, configFileName), "uv_path")
	}
	candidates = append(candidates, uvSiblingCandidates(uvPath)...)
	candidates = append(candidates, uvToolVenvCandidates()...)
	if opts.StateDir != "" {
		candidates = append(candidates, venvPythonPaths(filepath.Join(opts.StateDir, ".venv"))...)
	}
	if runtime.GOOS == "windows" {
		return append(candidates, "python", "python3")
	}
	return append(candidates, "python3", "python")
}

func uvSiblingCandidates(uvPath string) []string {
	if uvPath == "" {
		return nil
	}
	uvDir := filepath.Dir(uvPath)
	parent := filepath.Dir(uvDir)
	out := make([]string, 0, 6)
	out = append(out, venvPythonPaths(filepath.Join(parent, "tools", "inferyard"))...)
	out = append(out, venvPythonPaths(filepath.Join(parent, ".venv"))...)
	if runtime.GOOS == "windows" {
		return append(out, filepath.Join(uvDir, "python.exe"), filepath.Join(uvDir, "python3.exe"))
	}
	return append(out, filepath.Join(uvDir, "python3"), filepath.Join(uvDir, "python"))
}

func uvToolVenvCandidates() []string {
	dirs := make([]string, 0, 4)
	if envDir := strings.TrimSpace(os.Getenv("UV_TOOL_DIR")); envDir != "" {
		dirs = append(dirs, envDir)
	}
	if runtime.GOOS == "windows" {
		for _, envName := range []string{"APPDATA", "LOCALAPPDATA"} {
			if base := strings.TrimSpace(os.Getenv(envName)); base != "" {
				dirs = append(dirs, filepath.Join(base, "uv", "tools"))
			}
		}
	} else {
		if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
			dirs = append(dirs, filepath.Join(xdg, "uv", "tools"))
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dirs = append(dirs, filepath.Join(home, ".local", "share", "uv", "tools"))
		}
	}
	out := make([]string, 0, len(dirs)*2)
	for _, dir := range dirs {
		out = append(out, venvPythonPaths(filepath.Join(dir, "inferyard"))...)
	}
	return out
}

func venvPythonPaths(venvDir string) []string {
	if runtime.GOOS == "windows" {
		return []string{filepath.Join(venvDir, "Scripts", "python.exe")}
	}
	return []string{
		filepath.Join(venvDir, "bin", "python3"),
		filepath.Join(venvDir, "bin", "python"),
	}
}

func resolveExecutablePath(candidate string) (string, bool) {
	if strings.ContainsRune(candidate, os.PathSeparator) || (runtime.GOOS == "windows" && strings.ContainsRune(candidate, '/')) {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			return "", false
		}
		if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
			return "", false
		}
		abs, err := filepath.Abs(candidate)
		if err != nil {
			return candidate, true
		}
		return abs, true
	}
	resolved, err := exec.LookPath(candidate)
	if err != nil {
		return "", false
	}
	return resolved, true
}
