package extensions

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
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
