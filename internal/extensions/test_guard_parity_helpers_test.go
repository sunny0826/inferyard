package extensions

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"inferyard/internal/contracts/canonicaljson"
)

// TestExtensionGuardHelperProcess acts as a real child OS process for IndependentGuard tests.
func TestExtensionGuardHelperProcess(t *testing.T) {
	if os.Getenv("INFERYARD_TEST_EXTENSION_GUARD") != "1" {
		return
	}
	var workerArgs []string
	for i, arg := range os.Args {
		if arg == "--" {
			workerArgs = os.Args[i+1:]
			break
		}
	}
	mode := os.Getenv("INFERYARD_TEST_GUARD_MODE")
	switch mode {
	case "", "real":
		os.Exit(RunExtensionGuardWorker(context.Background(), workerArgs, os.Stdin, os.Stdout, os.Stderr))
	case "mock_ok":
		deps := guardWorkerDeps{
			envFn:      func(context.Context) (map[string]any, error) { return mockLinuxEnv(), nil },
			diskFreeFn: func(string) (int64, error) { return 20 << 30, nil },
			extCPUFn:   func() (float64, bool, error) { return 3.5, true, nil },
			sensors:    noopSensors{},
		}
		os.Exit(runGuardWorker(context.Background(), workerArgs, os.Stdin, os.Stdout, os.Stderr, deps))
	case "mock_unsafe":
		deps := guardWorkerDeps{
			envFn:      func(context.Context) (map[string]any, error) { return mockLinuxEnv(), nil },
			diskFreeFn: func(string) (int64, error) { return 20 << 30, nil },
			extCPUFn:   func() (float64, bool, error) { return 95.0, true, nil },
			sensors:    noopSensors{},
		}
		os.Exit(runGuardWorker(context.Background(), workerArgs, os.Stdin, os.Stdout, os.Stderr, deps))
	case "mock_hang":
		ignoreTerminateSignals()
		_ = emitGuardEvent(os.Stdout, "ready", nil)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "mock_exit_nonzero":
		_ = emitGuardEvent(os.Stdout, "ready", nil)
		time.Sleep(20 * time.Millisecond)
		os.Exit(7)
	default:
		os.Exit(2)
	}
}

func testGuardCommandFactory(mode string) GuardCommandFactory {
	return func(ctx context.Context, outputPath string) (*exec.Cmd, error) {
		cmd := exec.CommandContext(
			ctx,
			os.Args[0],
			"-test.run=^TestExtensionGuardHelperProcess$",
			"--",
			"--out", outputPath,
		)
		cmd.Env = append(
			os.Environ(),
			"INFERYARD_TEST_EXTENSION_GUARD=1",
			"INFERYARD_TEST_GUARD_MODE="+mode,
		)
		return cmd, nil
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := goruntime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func runPython(t *testing.T, script string, args ...string) []byte {
	t.Helper()
	root := repoRoot(t)
	cliDir := filepath.Join(root, "cli")
	var pyExe string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyExe = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyExe != "" {
		cmdArgs := append([]string{"-B", "-c", script}, args...)
		cmd = exec.Command(pyExe, cmdArgs...)
	} else {
		cmdArgs := append([]string{"run", "--frozen", "--project", cliDir, "python", "-B", "-c", script}, args...)
		cmd = exec.Command("uv", cmdArgs...)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
}

const pyExtensionCLIScript = `
import io, json, sys
from contextlib import redirect_stdout
import inferyard.cli as cli
from inferyard.contracts.validation import json_bytes

buf = io.StringIO()
with redirect_stdout(buf):
    code = cli.main(sys.argv[1:])
payload = json.loads(buf.getvalue().strip())
sys.stdout.buffer.write(json_bytes({"exit_code": code, "payload": payload}))
`

func runPyExtCLI(t *testing.T, args ...string) (int, map[string]any) {
	t.Helper()
	raw := runPython(t, pyExtensionCLIScript, args...)
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("parse python cli output: %v\n%s", err, string(raw))
	}
	obj := asMap(parsed)
	code, _ := strictInt64(obj["exit_code"])
	return int(code), asMap(obj["payload"])
}

func assertJSONParity(t *testing.T, label string, goVal any, pyBytes []byte) {
	t.Helper()
	goBytes, err := canonicaljson.MarshalCompact(goVal)
	if err != nil {
		t.Fatalf("%s: marshal go: %v", label, err)
	}
	if bytes.Equal(goBytes, pyBytes) {
		return
	}
	t.Fatalf("%s: canonical JSON mismatch\n--- GO ---\n%s\n--- PY ---\n%s",
		label, strings.TrimSpace(string(goBytes)), strings.TrimSpace(string(pyBytes)))
}

func assertNoSecretInDir(t *testing.T, root, secret string) {
	t.Helper()
	if secret == "" {
		return
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || d.IsDir() {
			return wErr
		}
		data, rErr := os.ReadFile(p)
		if rErr != nil {
			return rErr
		}
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("secret leaked in persisted file %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s for secret check: %v", root, err)
	}
}
