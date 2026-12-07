package e2e

import (
	"context"
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

type Env struct {
	Workspace  string
	Results    string
	Models     string
	Settings   string
	CLIPath    string
	PythonPath string
	Recorder   *Recorder
	Options    core.Options
}

//go:embed cli_bootstrap.py
var cliBootstrap []byte

func allowParallel(t *testing.T) {
	t.Helper()
	if strings.TrimSpace(os.Getenv("INFERYARD_E2E_ROOT")) == "" {
		t.Parallel()
	}
}

func withEnvOverride(environ []string, key, value string) []string {
	out := make([]string, 0, len(environ)+1)
	replaced := false
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if ok && (k == key || (runtime.GOOS == "windows" && strings.EqualFold(k, key))) {
			if !replaced {
				out = append(out, key+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, key+"="+value)
	}
	return out
}

func (e *Env) Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Env = withEnvOverride(os.Environ(), "PYTHONPATH", e.PythonPath)
	return cmd
}

func (e *Env) CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = withEnvOverride(os.Environ(), "PYTHONPATH", e.PythonPath)
	return cmd
}

func NewEnv(t *testing.T, cliPath string) *Env {
	t.Helper()
	root := t.TempDir()
	if keep := os.Getenv("INFERYARD_E2E_ROOT"); keep != "" {
		root = keep
		if _, sub, isSubtest := strings.Cut(t.Name(), "/"); isSubtest && sub != "" {
			root = filepath.Join(keep, strings.ReplaceAll(sub, "/", "_"))
		}
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	hostRoot, err := os.MkdirTemp(root, "host-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostRoot, "sitecustomize.py"), cliBootstrap, 0o600); err != nil {
		t.Fatal(err)
	}
	pythonPath := hostRoot
	if inherited := os.Getenv("PYTHONPATH"); inherited != "" {
		pythonPath += string(os.PathListSeparator) + inherited
	}
	workspace := filepath.Join(root, "workspace")
	env := &Env{
		Workspace:  workspace,
		Results:    filepath.Join(workspace, "results"),
		Models:     filepath.Join(workspace, "models"),
		Settings:   filepath.Join(root, "settings.json"),
		CLIPath:    cliPath,
		PythonPath: pythonPath,
	}
	real := func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
		return (inferyard.Client{
			Path: path,
			Env:  []string{"PYTHONPATH=" + pythonPath},
		}).Exec(ctx, args...)
	}
	env.Recorder = NewRecorder(t, filepath.Join(root, "transcript"), real)
	env.Options = core.Options{
		SettingsPath:       env.Settings,
		HostStatePath:      filepath.Join(hostRoot, "host-state.json"),
		Execute:            env.Recorder.Exec,
		EngineStartTimeout: 30 * time.Second,
	}
	return env
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve source path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func ResolveCLI(t *testing.T) string {
	t.Helper()
	if override := os.Getenv("INFERYARD_E2E_CLI"); override != "" {
		abs, err := filepath.Abs(override)
		if err != nil {
			t.Fatal(err)
		}
		return abs
	}
	project := filepath.Join(repoRoot(t), "cli")
	for _, rel := range []string{
		filepath.Join(".venv", "bin", "inferyard"),
		filepath.Join(".venv", "Scripts", "inferyard.exe"),
	} {
		candidate := filepath.Join(project, rel)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if path, err := resolvePath("inferyard"); err == nil {
		if _, helpErr := exec.Command(path, "config", "describe", "--help").CombinedOutput(); helpErr == nil {
			return path
		}
	}
	uv, err := resolvePath("uv")
	if err != nil || runtime.GOOS == "windows" {
		skipOrFailOnCI(t, "inferyard CLI not available (set INFERYARD_E2E_CLI or uv sync cli/)")
	}
	if _, err := os.Stat(filepath.Join(project, "pyproject.toml")); err != nil {
		skipOrFailOnCI(t, "in-repo cli project not found")
	}
	wrapper := filepath.Join(t.TempDir(), "inferyard-e2e")
	script := "#!/bin/sh\nexec " + uv + " run --frozen --project " + shellQuote(project) + " inferyard \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func resolvePath(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

func shellQuote(s string) string {
	return "'" + s + "'"
}

func isCI() bool {
	return os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") == "true"
}

func skipOrFailOnCI(t *testing.T, msg string) {
	t.Helper()
	if isCI() {
		t.Fatalf("CI precondition missing: %s", msg)
	}
	t.Skip(msg)
}
